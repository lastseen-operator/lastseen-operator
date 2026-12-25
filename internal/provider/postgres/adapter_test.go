package postgres

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
	"github.com/lastseen-operator/lastseen-operator/internal/discovery"
	"github.com/lastseen-operator/lastseen-operator/internal/provider"
	"github.com/lastseen-operator/lastseen-operator/internal/provider/conformance"
	"github.com/lastseen-operator/lastseen-operator/internal/redact"
)

const (
	canary       = "canary-5f3a9c1e-AUDIT-secret" //nolint:gosec // test value, not a credential
	testPassword = "Zx9-correct-horse-battery"    //nolint:gosec // test value, not a credential
	testIdentity = "app_user"
	podIP        = "10.1.2.3"
	externalIP   = "203.0.113.9"
	hostNetIP    = "192.168.10.50"
)

var testNow = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

// ---- fake querier -----------------------------------------------------------

type fakeRow struct {
	user, state *string
	started     *time.Time
	xact        *time.Time
	addr        string
}

type fakeDB struct {
	mu         sync.Mutex
	hasRole    bool
	roleExists bool
	rows       []fakeRow
	failWith   error
	hang       bool

	preflightCalls int
	sessionCalls   int
	mutations      int
	out            strings.Builder
}

func (d *fakeDB) Mutations() int { d.mu.Lock(); defer d.mu.Unlock(); return d.mutations }
func (d *fakeDB) Output() string { d.mu.Lock(); defer d.mu.Unlock(); return d.out.String() }
func (d *fakeDB) Close()         {}

func (d *fakeDB) gate(ctx context.Context, sql string) error {
	d.mu.Lock()
	if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(sql)), "SELECT") {
		d.mutations++
	}
	switch sql {
	case preflightSQL:
		d.preflightCalls++
	case sessionsSQL:
		d.sessionCalls++
	}
	hang, fail := d.hang, d.failWith
	d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if hang {
		<-ctx.Done()
		return ctx.Err()
	}
	return fail
}

type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }

type boolRow struct{ v bool }

func (r boolRow) Scan(dest ...any) error {
	switch p := dest[0].(type) {
	case *bool:
		*p = r.v
	case **bool:
		b := r.v
		*p = &b
	default:
		return errors.New("unexpected scan target")
	}
	return nil
}

func (d *fakeDB) QueryRow(ctx context.Context, sql string, _ ...any) pgx.Row {
	if err := d.gate(ctx, sql); err != nil {
		return errRow{err}
	}
	switch sql {
	case preflightSQL:
		return boolRow{d.hasRole}
	case roleExistsSQL:
		return boolRow{d.roleExists}
	}
	return errRow{errors.New("unexpected statement")}
}

func (d *fakeDB) Query(ctx context.Context, sql string, _ ...any) (pgx.Rows, error) {
	if err := d.gate(ctx, sql); err != nil {
		return nil, err
	}
	if sql != sessionsSQL {
		return nil, errors.New("unexpected statement")
	}
	return &fakeRows{rows: d.rows, i: -1}, nil
}

type fakeRows struct {
	rows   []fakeRow
	i      int
	closed bool
}

func (r *fakeRows) Close()                                       { r.closed = true }
func (r *fakeRows) Err() error                                   { return nil }
func (r *fakeRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *fakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *fakeRows) Values() ([]any, error)                       { return nil, nil }
func (r *fakeRows) RawValues() [][]byte                          { return nil }
func (r *fakeRows) Conn() *pgx.Conn                              { return nil }
func (r *fakeRows) TypeMap() *pgtype.Map                         { return nil }
func (r *fakeRows) Next() bool {
	r.i++
	return r.i < len(r.rows)
}
func (r *fakeRows) Scan(dest ...any) error {
	if len(dest) != 5 {
		return errors.New("unexpected column count")
	}
	row := r.rows[r.i]
	*(dest[0].(**string)) = row.user
	*(dest[1].(**string)) = row.state
	*(dest[2].(**time.Time)) = row.started
	*(dest[3].(**time.Time)) = row.xact
	*(dest[4].(*string)) = row.addr
	return nil
}

func sp(s string) *string       { return &s }
func tp(t time.Time) *time.Time { return &t }

func activeRow(addr string) fakeRow {
	return fakeRow{user: sp(testIdentity), state: sp("active"), started: tp(testNow.Add(-10 * time.Minute)), addr: addr}
}

func newTestAdapter(t *testing.T, db *fakeDB) *Adapter {
	t.Helper()
	reg := redact.NewRegistry()
	if err := reg.Register(canary); err != nil {
		t.Fatalf("register canary: %v", err)
	}
	return newAdapter(db, reg)
}

func healthyDB() *fakeDB { return &fakeDB{hasRole: true, roleExists: true} }

func pgErr(code, msg string) error { return &pgconn.PgError{Code: code, Message: msg} }

// ---- conformance ------------------------------------------------------------

func scenarioDB(s conformance.Scenario) *fakeDB {
	db := healthyDB()
	switch s {
	case conformance.ScenarioUsed:
		db.rows = []fakeRow{activeRow(podIP)}
	case conformance.ScenarioUnauthorized:
		db.failWith = pgErr("28P01", "password authentication failed for user "+testIdentity)
	case conformance.ScenarioTransient:
		db.failWith = pgErr("57P03", "the database system is starting up")
	case conformance.ScenarioRateLimited:
		db.failWith = pgErr("53300", "too many connections for role")
	case conformance.ScenarioUnknownCredential:
		db.roleExists = false
	case conformance.ScenarioEndpointMissing:
		db.failWith = pgErr("42704", "role pg_read_all_stats does not exist")
	case conformance.ScenarioHangs:
		db.hang = true
	case conformance.ScenarioEchoesCredential:
		db.failWith = pgErr("28P01", "rejected credential "+canary)
	case conformance.ScenarioDelayedRecords:
		db.rows = []fakeRow{{user: sp(testIdentity), state: nil, started: nil}}
	}
	return db
}

func TestConformance(t *testing.T) {
	conformance.Run(t, conformance.Fixture{
		New: func(s conformance.Scenario) (provider.EvidenceProvider, conformance.Backend) {
			db := scenarioDB(s)
			return newTestAdapter(t, db), db
		},
		Canary:     canary,
		Credential: provider.CredentialRef{Provider: Name, Identifier: testIdentity},
		Now:        testNow,
		Patience:   2 * time.Second,
	})
}

// ---- SampleSessions ---------------------------------------------------------

func TestSampleSessionsMissingPgReadAllStatsFailsClosed(t *testing.T) {
	db := healthyDB()
	db.hasRole = false // pg_stat_activity would return zero rows here
	got, err := newTestAdapter(t, db).SampleSessions(context.Background(), testIdentity, time.Hour, testNow, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.PreflightOK || got.CoverageComplete {
		t.Fatalf("must fail closed, got %+v", got)
	}
	if db.sessionCalls != 0 {
		t.Fatalf("session rows must not be read when the check fails, got %d call(s)", db.sessionCalls)
	}
}

func TestSampleSessionsPreflightRunsFirstEveryTime(t *testing.T) {
	db := healthyDB()
	a := newTestAdapter(t, db)
	for i := 0; i < 3; i++ {
		if _, err := a.SampleSessions(context.Background(), testIdentity, time.Hour, testNow, nil); err != nil {
			t.Fatal(err)
		}
	}
	if db.preflightCalls != 3 {
		t.Fatalf("want 3 preflight calls, got %d", db.preflightCalls)
	}
}

func TestSampleSessionsPodIPIsAttributed(t *testing.T) {
	db := healthyDB()
	db.rows = []fakeRow{activeRow(podIP)}
	idx := discovery.PodIPIndex{podIP: {Namespace: "payments", Name: "api-1"}}
	got, err := newTestAdapter(t, db).SampleSessions(context.Background(), testIdentity, time.Hour, testNow, idx)
	if err != nil {
		t.Fatal(err)
	}
	want := SessionStats{PreflightOK: true, CoverageComplete: true, ActiveOldSessions: 1}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestSampleSessionsExternalIPIsUnattributed(t *testing.T) {
	db := healthyDB()
	db.rows = []fakeRow{activeRow(externalIP)}
	idx := discovery.PodIPIndex{podIP: {Namespace: "payments", Name: "api-1"}}
	got, err := newTestAdapter(t, db).SampleSessions(context.Background(), testIdentity, time.Hour, testNow, idx)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveOldSessions != 1 || got.UnattributedSessions != 1 || got.AmbiguousSessions != 0 {
		t.Fatalf("got %+v, want ActiveOldSessions=1 UnattributedSessions=1 AmbiguousSessions=0", got)
	}
}

func TestSampleSessionsLocalSocketIsAmbiguous(t *testing.T) {
	db := healthyDB()
	db.rows = []fakeRow{activeRow("")}
	idx := discovery.PodIPIndex{podIP: {Name: "api-1"}}
	got, err := newTestAdapter(t, db).SampleSessions(context.Background(), testIdentity, time.Hour, testNow, idx)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveOldSessions != 1 || got.AmbiguousSessions != 1 || got.UnattributedSessions != 0 {
		t.Fatalf("got %+v, want ActiveOldSessions=1 AmbiguousSessions=1 UnattributedSessions=0", got)
	}
}

func TestSampleSessionsHostNetworkOrCollidedIPIsAmbiguous(t *testing.T) {
	db := healthyDB()
	db.rows = []fakeRow{activeRow(hostNetIP)}
	// Even if present in PodIPIndex, a HostNetwork / collided IP must fail closed as ambiguous.
	idx := discovery.PodIPIndex{hostNetIP: {Namespace: "payments", Name: "hostnet-1"}}
	ambiguous := map[string]struct{}{hostNetIP: {}}
	got, err := newTestAdapter(t, db).SampleSessionsWithAmbiguous(
		context.Background(), testIdentity, time.Hour, testNow, idx, ambiguous,
	)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveOldSessions != 1 || got.AmbiguousSessions != 1 || got.UnattributedSessions != 0 {
		t.Fatalf("got %+v, want ActiveOldSessions=1 AmbiguousSessions=1 UnattributedSessions=0", got)
	}
}

func TestSampleSessionsOldIdleSessionBlocksRevocation(t *testing.T) {
	db := healthyDB()
	db.rows = []fakeRow{{user: sp(testIdentity), state: sp("idle"), started: tp(testNow.Add(-48 * time.Hour))}}
	got, err := newTestAdapter(t, db).SampleSessions(context.Background(), testIdentity, time.Hour, testNow, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveOldSessions != 1 || !got.CoverageComplete {
		t.Fatalf("stale idle session must block revocation, got %+v", got)
	}
}

func TestSampleSessionsHiddenColumnsAreAGap(t *testing.T) {
	db := healthyDB()
	db.rows = []fakeRow{{user: sp(testIdentity), state: nil, started: nil}}
	got, err := newTestAdapter(t, db).SampleSessions(context.Background(), testIdentity, time.Hour, testNow, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !got.GapDetected || got.CoverageComplete || got.ActiveOldSessions != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestSampleSessionsErrorsNeverLeakTheCanaryOrAddresses(t *testing.T) {
	cases := map[string]error{
		"plain":  fmt.Errorf("dial failed for password %s host=10.9.9.9:5432", canary),
		"pg":     pgErr("28P01", "bad credential "+canary),
		"pg-odd": pgErr("XX 123 "+canary, "bad "+canary),
	}
	for name, cause := range cases {
		t.Run(name, func(t *testing.T) {
			db := healthyDB()
			db.failWith = cause
			_, err := newTestAdapter(t, db).SampleSessions(context.Background(), testIdentity, time.Hour, testNow, nil)
			if err == nil {
				t.Fatal("expected an error")
			}
			texts := []string{err.Error(), fmt.Sprintf("%v %+v %#v", err, err, err)}
			for e := err; e != nil; {
				texts = append(texts, e.Error())
				e = errors.Unwrap(e)
			}
			var pe *provider.Error
			if errors.As(err, &pe) && pe.Cause != nil {
				texts = append(texts, pe.Cause.Error())
			}
			for _, s := range texts {
				if strings.Contains(s, canary) || strings.Contains(s, "10.9.9.9") {
					t.Fatalf("leaked secret or address in %q", name)
				}
			}
		})
	}
}

func TestSampleSessionsRejectsBadInput(t *testing.T) {
	a := newTestAdapter(t, healthyDB())
	for name, call := range map[string]func() error{
		"identity": func() error { _, e := a.SampleSessions(context.Background(), "", time.Hour, testNow, nil); return e },
		"window":   func() error { _, e := a.SampleSessions(context.Background(), testIdentity, 0, testNow, nil); return e },
		"now": func() error {
			_, e := a.SampleSessions(context.Background(), testIdentity, time.Hour, time.Time{}, nil)
			return e
		},
	} {
		if err := call(); !errors.Is(err, provider.ErrInvalidRequest) {
			t.Fatalf("%s: want ErrInvalidRequest, got %v", name, err)
		}
	}
}

// ---- Observe ----------------------------------------------------------------

func TestObserveFailsClosedWithoutPgReadAllStats(t *testing.T) {
	db := healthyDB()
	db.hasRole = false
	ev, err := newTestAdapter(t, db).Observe(context.Background(), provider.ObservationRequest{
		Credential: provider.CredentialRef{Provider: Name, Identifier: testIdentity},
		Kind:       provider.KindUsageInWindow, Window: time.Hour, Now: testNow,
	})
	if !errors.Is(err, provider.ErrUnauthorized) || !ev.IsZero() {
		t.Fatalf("want ErrUnauthorized and zero evidence, got %v / %+v", err, ev)
	}
}

func TestObserveUsedCarriesLastUsedAtInsideTheWindow(t *testing.T) {
	db := healthyDB()
	db.rows = []fakeRow{activeRow(podIP)}
	ev, err := newTestAdapter(t, db).Observe(context.Background(), provider.ObservationRequest{
		Credential: provider.CredentialRef{Provider: Name, Identifier: testIdentity},
		Kind:       provider.KindUsageInWindow, Window: time.Hour, Now: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	if verr := ev.Valid(); verr != nil || ev.Observation != provider.ObsUsed {
		t.Fatalf("got %+v (%v)", ev, verr)
	}
}

// ---- pool configuration -----------------------------------------------------

func TestBuildPoolConfigIsReadOnlyAndStructural(t *testing.T) {
	cfg := securityv1alpha1.PostgresqlConfig{Host: "db.internal", Port: 5432, Database: "app", SSLMode: "verify-full"}
	pc, err := buildPoolConfig(cfg, []byte("svc_audit"), []byte(testPassword))
	if err != nil {
		t.Fatal(err)
	}
	cc := pc.ConnConfig
	if pc.MaxConns != 2 || pc.MinConns != 0 {
		t.Fatalf("pool size %d/%d", pc.MinConns, pc.MaxConns)
	}
	if cc.RuntimeParams["default_transaction_read_only"] != "on" || cc.RuntimeParams["statement_timeout"] != "3000" {
		t.Fatalf("runtime params %v", cc.RuntimeParams)
	}
	if cc.Host != "db.internal" || cc.Port != 5432 || cc.Database != "app" || cc.User != "svc_audit" || cc.Password != testPassword {
		t.Fatal("connection fields were not set structurally")
	}
	if cc.TLSConfig == nil || cc.TLSConfig.InsecureSkipVerify || cc.TLSConfig.ServerName != "db.internal" {
		t.Fatalf("verify-full must enforce hostname verification, got TLSConfig=%+v", cc.TLSConfig)
	}
}

func TestBuildPoolConfigDefaultsSSLModeToVerifyFull(t *testing.T) {
	cfg := securityv1alpha1.PostgresqlConfig{Host: "db.internal", Port: 5432, Database: "app", SSLMode: ""}
	pc, err := buildPoolConfig(cfg, []byte("svc_audit"), []byte(testPassword))
	if err != nil {
		t.Fatalf("empty SSLMode should default to verify-full, got err: %v", err)
	}
	cc := pc.ConnConfig
	if cc.TLSConfig == nil || cc.TLSConfig.InsecureSkipVerify || cc.TLSConfig.ServerName != "db.internal" {
		t.Fatalf("empty SSLMode must default to verify-full TLS config, got %+v", cc.TLSConfig)
	}
}

func TestBuildPoolConfigRejectsWeakOrMissingSettings(t *testing.T) {
	base := securityv1alpha1.PostgresqlConfig{Host: "db", Port: 5432, Database: "app", SSLMode: "require"}
	for name, mutate := range map[string]func(*securityv1alpha1.PostgresqlConfig){
		"disable": func(c *securityv1alpha1.PostgresqlConfig) { c.SSLMode = "disable" },
		"allow":   func(c *securityv1alpha1.PostgresqlConfig) { c.SSLMode = "allow" },
		"prefer":  func(c *securityv1alpha1.PostgresqlConfig) { c.SSLMode = "prefer" },
		"host":    func(c *securityv1alpha1.PostgresqlConfig) { c.Host = "" },
		"port":    func(c *securityv1alpha1.PostgresqlConfig) { c.Port = 0 },
	} {
		c := base
		mutate(&c)
		if _, err := buildPoolConfig(c, []byte("u"), []byte(testPassword)); !errors.Is(err, provider.ErrInvalidRequest) {
			t.Fatalf("%s: want ErrInvalidRequest, got %v", name, err)
		}
	}
}

// This test assumes NewWithConfig does not dial the database when MinConns is 0.
func TestNewZeroesCredentialSlices(t *testing.T) {
	u, p := []byte("svc_audit"), []byte(testPassword)
	cfg := securityv1alpha1.PostgresqlConfig{Host: "127.0.0.1", Port: 1, Database: "app", SSLMode: "require"}
	a, err := New(context.Background(), cfg, u, p)
	if err == nil {
		defer a.Close()
	}
	for _, b := range [][]byte{u, p} {
		for _, c := range b {
			if c != 0 {
				t.Fatal("credential bytes were not wiped")
			}
		}
	}
	if err != nil {
		t.Fatalf("New: %v", err)
	}
}

// ---- static source guard ----------------------------------------------------

func TestSourceNeverWritesAndNeverReadsForbiddenColumns(t *testing.T) {
	const file = "adapter.go"
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(string(src))
	for _, name := range []string{"client_hostname", "client_port", "application_name"} {
		if strings.Contains(lower, name) {
			t.Errorf("%s mentions %s", file, name)
		}
	}

	f, err := parser.ParseFile(token.NewFileSet(), file, src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	forbiddenCalls := map[string]bool{
		"Exec": true, "ExecContext": true, "ExecParams": true, "CopyFrom": true,
		"SendBatch": true, "Begin": true, "BeginTx": true,
	}
	writeSQL := regexp.MustCompile(`(?i)\b(insert|update|delete|drop|alter|create|grant|revoke|truncate)\b`)
	queryColumn := regexp.MustCompile(`(?i)\bquery\b`)

	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			if forbiddenCalls[x.Sel.Name] {
				t.Errorf("forbidden call %s", x.Sel.Name)
			}
		case *ast.BasicLit:
			if x.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(x.Value)
			if err != nil {
				t.Errorf("unreadable literal %s", x.Value)
				return true
			}
			if m := writeSQL.FindString(s); m != "" {
				t.Errorf("write keyword %q in a string literal", m)
			}
			if queryColumn.MatchString(s) {
				t.Errorf("the query column is referenced in a string literal")
			}
		}
		return true
	})
}

func TestSessionsStatementProjectsOnlyAllowedColumns(t *testing.T) {
	for _, want := range []string{
		"usename, state, backend_start, GREATEST(xact_start, state_change), COALESCE(host(client_addr), '')",
		"backend_type = 'client backend'",
		"pid <> pg_backend_pid()",
	} {
		if !strings.Contains(sessionsSQL, want) {
			t.Errorf("sessions statement lacks %q", want)
		}
	}
	if !strings.Contains(preflightSQL, "pg_has_role(current_user, 'pg_read_all_stats', 'MEMBER')") {
		t.Error("preflight statement is not the pg_read_all_stats check")
	}
}

func TestSampleSessionsUnknownRoleFailsClosed(t *testing.T) {
	db := &fakeDB{hasRole: true, roleExists: false}
	got, err := newTestAdapter(t, db).SampleSessions(context.Background(), "app_olld", time.Hour, testNow, nil)
	if !errors.Is(err, provider.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unknown role, got stats=%+v err=%v", got, err)
	}
	if db.sessionCalls != 0 {
		t.Fatalf("must not query sessions when role does not exist, got %d call(s)", db.sessionCalls)
	}
}

func newTestReplicaAdapter(t *testing.T, primary *fakeDB, replicas []querier, rawCIDRs []string) *Adapter {
	t.Helper()
	reg := redact.NewRegistry()
	if err := reg.Register(canary); err != nil {
		t.Fatalf("register canary: %v", err)
	}
	cidrs, err := parsePoolerCIDRs(rawCIDRs)
	if err != nil {
		t.Fatalf("parsePoolerCIDRs: %v", err)
	}
	return newAdapterWithReplicas(primary, replicas, cidrs, reg)
}

func TestSampleSessionsReadReplicaFailureFailsClosed(t *testing.T) {
	primary := healthyDB()
	replica := &fakeDB{hasRole: false, roleExists: true}
	a := newTestReplicaAdapter(t, primary, []querier{replica}, nil)
	got, err := a.SampleSessions(context.Background(), testIdentity, time.Hour, testNow, nil)
	if err == nil && got.PreflightOK {
		t.Fatalf("expected degraded read replica to fail closed, got stats=%+v err=%v", got, err)
	}
}

func TestSampleSessionsReadReplicaSessionsAreCounted(t *testing.T) {
	primary := healthyDB()
	replica := healthyDB()
	replica.rows = []fakeRow{{user: sp(testIdentity), state: sp("idle"), started: tp(testNow.Add(-2 * time.Hour)), addr: podIP}}
	idx := discovery.PodIPIndex{podIP: {}}
	a := newTestReplicaAdapter(t, primary, []querier{replica}, nil)
	got, err := a.SampleSessions(context.Background(), testIdentity, time.Hour, testNow, idx)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveOldSessions != 1 || !got.CoverageComplete {
		t.Fatalf("expected read-replica session to count, got %+v", got)
	}
}

func TestSampleSessionsTrustedPoolerCIDRClassifiedAsPooled(t *testing.T) {
	db := healthyDB()
	db.rows = []fakeRow{{user: sp(testIdentity), state: sp("active"), started: tp(testNow), addr: "10.240.12.8"}}
	a := newTestReplicaAdapter(t, db, nil, []string{"10.240.0.0/16"})
	got, err := a.SampleSessions(context.Background(), testIdentity, time.Hour, testNow, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveOldSessions != 1 || got.PooledSessions != 1 || got.UnattributedSessions != 0 {
		t.Fatalf("expected PooledSessions=1 and UnattributedSessions=0, got %+v", got)
	}
}
