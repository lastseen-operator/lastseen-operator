// Package postgres is a strictly read-only PostgreSQL evidence adapter
// (docs/adr/004, 005, 007, 008).
//
// It reads pg_stat_activity through a tiny pool and nothing else. It never
// sends a statement that changes state, never reads SQL text, host names,
// ports or application labels, and never returns driver or network error text.
//
// Limit worth knowing: pg_stat_activity is a point-in-time view. A session that
// started and ended inside the window is invisible to it. Observe reports Full
// coverage only when the privilege check passes and no row was hidden. Sampling
// repeatedly over time, and the gap logic that needs, belongs to the caller.
package postgres

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
	"github.com/lastseen-operator/lastseen-operator/internal/discovery"
	"github.com/lastseen-operator/lastseen-operator/internal/provider"
	"github.com/lastseen-operator/lastseen-operator/internal/redact"
)

// Name is the provider name this adapter reports.
const Name = "postgresql"

const (
	maxConns       = 2
	connectTimeout = 5 * time.Second
	retention      = 24 * time.Hour
	transientRetry = 5 * time.Second
	rateLimitRetry = 30 * time.Second
)

// Fixed statements. Every one is a plain SELECT.
const (
	preflightSQL  = `SELECT pg_has_role(current_user, 'pg_read_all_stats', 'MEMBER')`
	roleExistsSQL = `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`
	sessionsSQL   = `SELECT usename, state, backend_start, GREATEST(xact_start, state_change), COALESCE(host(client_addr), '') FROM pg_stat_activity WHERE backend_type = 'client backend' AND pid <> pg_backend_pid() AND usename = $1`
)

// SessionStats mirrors controller.SessionEvidence field for field. It is
// declared here so this package never imports internal/controller.
type SessionStats struct {
	PreflightOK          bool
	CoverageComplete     bool
	GapDetected          bool
	UnsupportedMode      bool
	ActiveOldSessions    int
	UnattributedSessions int
	AmbiguousSessions    int
	PooledSessions       int
}

// querier is the small slice of *pgxpool.Pool the adapter uses. Tests inject a fake.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Close()
}

var _ querier = (*pgxpool.Pool)(nil)

// Adapter implements provider.EvidenceProvider and SampleSessions.
type Adapter struct {
	q           querier
	replicas    []querier
	poolerCIDRs []netip.Prefix
	reg         *redact.Registry
	sem         chan struct{}
}

var _ provider.EvidenceProvider = (*Adapter)(nil)

func newAdapter(q querier, reg *redact.Registry) *Adapter {
	return &Adapter{q: q, reg: reg, sem: make(chan struct{}, 1)}
}

func newAdapterWithReplicas(q querier, replicas []querier, poolerCIDRs []netip.Prefix, reg *redact.Registry) *Adapter {
	return &Adapter{q: q, replicas: replicas, poolerCIDRs: poolerCIDRs, reg: reg, sem: make(chan struct{}, 1)}
}

func parsePoolerCIDRs(raw []string) ([]netip.Prefix, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]netip.Prefix, 0, len(raw))
	for _, entry := range raw {
		pfx, err := netip.ParsePrefix(entry)
		if err != nil {
			return nil, provider.NewError(provider.ErrInvalidRequest, Name, "connect", nil)
		}
		out = append(out, pfx.Masked())
	}
	return out, nil
}

func New(ctx context.Context, cfg securityv1alpha1.PostgresqlConfig, username, password []byte) (*Adapter, error) {
	defer clear(username)
	defer clear(password)

	cidrs, err := parsePoolerCIDRs(cfg.TrustedPoolerCIDRs)
	if err != nil {
		return nil, err
	}
	pc, err := buildPoolConfig(cfg, username, password)
	if err != nil {
		return nil, err
	}
	reg := redact.NewRegistry()
	if err := reg.Register(string(password)); err != nil {
		return nil, provider.NewError(provider.ErrUnauthorized, Name, "connect", nil)
	}
	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return nil, newAdapter(nil, reg).fail(ctx, "connect", err)
	}
	var replicas []querier
	for _, ep := range cfg.ReadReplicas {
		repCfg := cfg
		repCfg.Host = ep.Host
		repCfg.Port = ep.Port
		rpc, err := buildPoolConfig(repCfg, username, password)
		if err != nil {
			pool.Close()
			for _, r := range replicas {
				r.Close()
			}
			return nil, err
		}
		rpool, err := pgxpool.NewWithConfig(ctx, rpc)
		if err != nil {
			pool.Close()
			for _, r := range replicas {
				r.Close()
			}
			return nil, newAdapter(nil, reg).fail(ctx, "connect", err)
		}
		replicas = append(replicas, rpool)
	}
	return newAdapterWithReplicas(pool, replicas, cidrs, reg), nil
}

func (a *Adapter) Close() {
	if a.q != nil {
		a.q.Close()
	}
	for _, r := range a.replicas {
		if r != nil {
			r.Close()
		}
	}
}

// buildPoolConfig builds the pool from structured fields only. The connection
// text holds no credential; the user and password are set on the config after parsing.
// An empty SSLMode defaults to "verify-full".
func buildPoolConfig(cfg securityv1alpha1.PostgresqlConfig, username, password []byte) (*pgxpool.Config, error) {
	invalid := provider.NewError(provider.ErrInvalidRequest, Name, "connect", nil)
	sslMode := cfg.SSLMode
	if sslMode == "" {
		sslMode = "verify-full"
	}
	switch sslMode {
	case "require", "verify-ca", "verify-full":
	default:
		return nil, invalid
	}
	if cfg.Host == "" || cfg.Database == "" || cfg.Port < 1 || cfg.Port > 65535 {
		return nil, invalid
	}
	if len(username) == 0 {
		return nil, provider.NewError(provider.ErrUnauthorized, Name, "connect", nil)
	}
	dsn := "host=" + dsnQuote(cfg.Host) +
		" port=" + strconv.Itoa(int(cfg.Port)) +
		" dbname=" + dsnQuote(cfg.Database) +
		" sslmode=" + dsnQuote(sslMode)
	pc, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, invalid
	}
	pc.MaxConns = maxConns
	pc.MinConns = 0
	cc := pc.ConnConfig
	cc.User = string(username)
	cc.Password = string(password)
	cc.ConnectTimeout = connectTimeout
	if cc.RuntimeParams == nil {
		cc.RuntimeParams = map[string]string{}
	}
	cc.RuntimeParams["default_transaction_read_only"] = "on"
	cc.RuntimeParams["statement_timeout"] = "3000"
	return pc, nil
}

func dsnQuote(v string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'"
}

// ---- provider.EvidenceProvider ----------------------------------------------

// Name returns the provider name.
func (a *Adapter) Name() string { return Name }

// Capabilities describes what this adapter can answer. Only usage inside a
// window is offered, because a live view has no last-use history.
func (a *Adapter) Capabilities() provider.Capabilities {
	return provider.Capabilities{
		Kinds:     []provider.EvidenceKind{provider.KindUsageInWindow},
		Retention: retention,
		MaxLag:    0,
	}
}

// Observe answers one usage-in-window question. On any error it returns zero Evidence.
func (a *Adapter) Observe(ctx context.Context, req provider.ObservationRequest) (provider.Evidence, error) {
	if err := ctx.Err(); err != nil {
		return provider.Evidence{}, a.wrap(provider.ErrTransient, "observe", err, 0)
	}
	if err := req.Validate(); err != nil {
		return provider.Evidence{}, a.wrap(provider.ErrInvalidRequest, "observe", err, 0)
	}
	caps := a.Capabilities()
	if !slices.Contains(caps.Kinds, req.Kind) {
		return provider.Evidence{}, a.wrap(provider.ErrUnsupported, "observe", nil, 0)
	}
	if req.Window > caps.Retention {
		return provider.Evidence{}, a.wrap(provider.ErrRetentionExceeded, "observe", nil, 0)
	}

	snap, err := a.collect(ctx, "observe", req.Credential.Identifier, req.Window, req.Now, nil, nil, true)
	if err != nil {
		return provider.Evidence{}, err
	}
	switch {
	case snap.stats.UnsupportedMode:
		return provider.Evidence{}, a.wrap(provider.ErrUnsupported, "observe", nil, 0)
	case !snap.stats.PreflightOK:
		// Fail closed: without pg_read_all_stats, other roles' rows may be hidden.
		return provider.Evidence{}, a.wrap(provider.ErrUnauthorized, "observe", nil, 0)
	case snap.unknownRole:
		return provider.Evidence{}, a.wrap(provider.ErrNotFound, "observe", nil, 0)
	}

	end := req.Now.Add(-caps.MaxLag)
	ev := provider.Evidence{
		Source:      Name,
		Credential:  req.Credential,
		Kind:        req.Kind,
		WindowStart: end.Add(-req.Window),
		WindowEnd:   end,
		ObservedAt:  req.Now,
		MaxLag:      caps.MaxLag,
		Coverage:    provider.CoverageFull,
	}
	if snap.stats.GapDetected {
		ev.Coverage = provider.CoveragePartial
	}
	switch {
	case snap.stats.ActiveOldSessions > 0:
		ev.Observation = provider.ObsUsed
		ev.LastUsedAt = snap.lastUsed
	case snap.stats.GapDetected:
		ev.Observation = provider.ObsUnknown
	default:
		ev.Observation = provider.ObsNotUsed
	}
	return ev, nil
}

// SampleSessions counts live sessions for identity and attributes them to pods
// by client address. Addresses are used in memory only.
func (a *Adapter) SampleSessions(
	ctx context.Context, identity string, window time.Duration, now time.Time, podIPs discovery.PodIPIndex,
) (SessionStats, error) {
	return a.SampleSessionsWithAmbiguous(ctx, identity, window, now, podIPs, nil)
}

// SampleSessionsWithAmbiguous counts live sessions for identity and attributes
// them to pods by client address. Sessions over a Unix domain socket (empty
// client_addr) or from an IP in ambiguousIPs (HostNetwork or collided IP)
// increment AmbiguousSessions; other non-empty IPs absent from podIPs increment
// UnattributedSessions. Addresses are used in memory only.
func (a *Adapter) SampleSessionsWithAmbiguous(
	ctx context.Context, identity string, window time.Duration, now time.Time,
	podIPs discovery.PodIPIndex, ambiguousIPs map[string]struct{},
) (SessionStats, error) {
	snap, err := a.collect(ctx, "sample", identity, window, now, podIPs, ambiguousIPs, true)
	if err != nil {
		return SessionStats{}, err
	}
	if snap.unknownRole {
		return SessionStats{}, a.wrap(provider.ErrNotFound, "sample", nil, 0)
	}
	return snap.stats, nil
}

// ---- collection -------------------------------------------------------------

type snapshot struct {
	stats       SessionStats
	lastUsed    *time.Time
	unknownRole bool
}

type attributionKind int

const (
	attrAttributed attributionKind = iota
	attrPooled
	attrUnattributed
	attrAmbiguous
)

func (a *Adapter) collect(
	ctx context.Context, op, identity string, window time.Duration, now time.Time,
	podIPs discovery.PodIPIndex, ambiguousIPs map[string]struct{}, checkRole bool,
) (snapshot, error) {
	if err := ctx.Err(); err != nil {
		return snapshot{}, a.wrap(provider.ErrTransient, op, err, 0)
	}
	if identity == "" || window <= 0 || now.IsZero() {
		return snapshot{}, a.wrap(provider.ErrInvalidRequest, op, errors.New("invalid sampling request"), 0)
	}
	select {
	case a.sem <- struct{}{}:
		defer func() { <-a.sem }()
	case <-ctx.Done():
		return snapshot{}, a.wrap(provider.ErrTransient, op, ctx.Err(), 0)
	}

	out := snapshot{stats: SessionStats{PreflightOK: true, CoverageComplete: true}}
	endpoints := make([]querier, 0, 1+len(a.replicas))
	endpoints = append(endpoints, a.q)
	endpoints = append(endpoints, a.replicas...)

	for _, q := range endpoints {
		epSnap, err := a.collectEndpoint(ctx, q, op, identity, window, now, podIPs, ambiguousIPs, checkRole)
		if err != nil {
			return snapshot{}, err
		}
		if epSnap.stats.UnsupportedMode {
			return snapshot{stats: SessionStats{UnsupportedMode: true}}, nil
		}
		if !epSnap.stats.PreflightOK {
			return snapshot{}, nil
		}
		if epSnap.unknownRole {
			return snapshot{stats: SessionStats{PreflightOK: true}, unknownRole: true}, nil
		}
		if epSnap.stats.GapDetected {
			out.stats.GapDetected = true
			out.stats.CoverageComplete = false
		}
		out.stats.ActiveOldSessions += epSnap.stats.ActiveOldSessions
		out.stats.UnattributedSessions += epSnap.stats.UnattributedSessions
		out.stats.AmbiguousSessions += epSnap.stats.AmbiguousSessions
		out.stats.PooledSessions += epSnap.stats.PooledSessions
		if epSnap.lastUsed != nil && (out.lastUsed == nil || epSnap.lastUsed.After(*out.lastUsed)) {
			c := *epSnap.lastUsed
			out.lastUsed = &c
		}
	}
	return out, nil
}

func (a *Adapter) collectEndpoint(
	ctx context.Context, q querier, op, identity string, window time.Duration, now time.Time,
	podIPs discovery.PodIPIndex, ambiguousIPs map[string]struct{}, checkRole bool,
) (snapshot, error) {
	var member *bool
	if err := q.QueryRow(ctx, preflightSQL).Scan(&member); err != nil {
		wrapped := a.fail(ctx, op, err)
		if errors.Is(wrapped, provider.ErrUnsupported) {
			return snapshot{stats: SessionStats{UnsupportedMode: true}}, nil
		}
		return snapshot{}, wrapped
	}
	if member == nil || !*member {
		return snapshot{}, nil
	}
	snap := snapshot{stats: SessionStats{PreflightOK: true}}
	if checkRole {
		var exists bool
		if err := q.QueryRow(ctx, roleExistsSQL, identity).Scan(&exists); err != nil {
			return snapshot{}, a.fail(ctx, op, err)
		}
		if !exists {
			snap.unknownRole = true
			return snap, nil
		}
	}
	rows, err := q.Query(ctx, sessionsSQL, identity)
	if err != nil {
		return snapshot{}, a.fail(ctx, op, err)
	}
	defer rows.Close()
	for rows.Next() {
		var user, state *string
		var started, xact *time.Time
		var addr string
		if err := rows.Scan(&user, &state, &started, &xact, &addr); err != nil {
			return snapshot{}, a.fail(ctx, op, err)
		}
		if user == nil || *user != identity {
			continue
		}
		if state == nil || started == nil {
			snap.stats.GapDetected = true
			continue
		}
		recent := latestWithin(now, window, started, xact)
		idle := *state == "idle"
		snap.stats.ActiveOldSessions++
		cand := now
		if idle {
			if recent != nil {
				cand = *recent
			} else if !started.After(now) {
				cand = *started
			}
		}
		if snap.lastUsed == nil || cand.After(*snap.lastUsed) {
			c := cand
			snap.lastUsed = &c
		}
		switch classifyAttribution(addr, podIPs, ambiguousIPs, a.poolerCIDRs) {
		case attrAmbiguous:
			snap.stats.AmbiguousSessions++
		case attrPooled:
			snap.stats.PooledSessions++
		case attrUnattributed:
			snap.stats.UnattributedSessions++
		case attrAttributed:
		}
	}
	if err := rows.Err(); err != nil {
		return snapshot{}, a.fail(ctx, op, err)
	}
	snap.stats.CoverageComplete = !snap.stats.GapDetected
	return snap, nil
}

func latestWithin(now time.Time, window time.Duration, ts ...*time.Time) *time.Time {
	var best *time.Time
	for _, t := range ts {
		if t == nil || t.Before(now.Add(-window)) || t.After(now) {
			continue
		}
		if best == nil || t.After(*best) {
			c := *t
			best = &c
		}
	}
	return best
}

// classifyAttribution classifies a session's client address in memory only.
// Empty addresses (Unix domain sockets) and addresses in ambiguousIPs
// (HostNetwork / collided IPs) are ambiguous; non-empty addresses absent from
// podIPs are unattributed; addresses matching podIPs are attributed.
func classifyAttribution(addr string, idx discovery.PodIPIndex, ambiguousIPs map[string]struct{}, poolerCIDRs []netip.Prefix) attributionKind {
	if addr == "" {
		return attrAmbiguous
	}
	normalized := addr
	parsedIP, parseErr := netip.ParseAddr(addr)
	if parseErr == nil {
		parsedIP = parsedIP.Unmap()
		normalized = parsedIP.String()
	}
	if len(ambiguousIPs) > 0 {
		if _, ok := ambiguousIPs[addr]; ok {
			return attrAmbiguous
		}
		if _, ok := ambiguousIPs[normalized]; ok {
			return attrAmbiguous
		}
	}
	if len(idx) > 0 {
		if _, ok := idx[addr]; ok {
			return attrAttributed
		}
		if _, ok := idx[normalized]; ok {
			return attrAttributed
		}
	}
	if parseErr == nil && len(poolerCIDRs) > 0 {
		for _, pfx := range poolerCIDRs {
			if pfx.Contains(parsedIP) {
				return attrPooled
			}
		}
	}
	return attrUnattributed
}

// ---- errors -----------------------------------------------------------------

func (a *Adapter) wrap(kind error, op string, cause error, retry time.Duration) error {
	e := provider.NewError(kind, Name, op, a.reg.SanitizeError(cause))
	e.RetryAfter = retry
	return e
}

// fail maps any driver or network error to a provider kind. Raw error text is
// dropped: the only cause kept is a context error or a five-character SQLSTATE.
func (a *Adapter) fail(ctx context.Context, op string, err error) error {
	if cerr := ctx.Err(); cerr != nil {
		return a.wrap(provider.ErrTransient, op, cerr, 0)
	}
	switch {
	case errors.Is(err, context.Canceled):
		return a.wrap(provider.ErrTransient, op, context.Canceled, 0)
	case errors.Is(err, context.DeadlineExceeded):
		return a.wrap(provider.ErrTransient, op, context.DeadlineExceeded, 0)
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		var cause error
		if validSQLState(pe.Code) {
			cause = errors.New("sqlstate " + pe.Code)
		}
		switch pe.Code {
		case "28P01", "28000", "42501":
			return a.wrap(provider.ErrUnauthorized, op, cause, 0)
		case "53300":
			return a.wrap(provider.ErrRateLimited, op, cause, rateLimitRetry)
		case "42704", "42883":
			return a.wrap(provider.ErrUnsupported, op, cause, 0)
		}
		return a.wrap(provider.ErrTransient, op, cause, transientRetry)
	}
	return a.wrap(provider.ErrTransient, op, nil, transientRetry)
}

func validSQLState(c string) bool {
	if len(c) != 5 {
		return false
	}
	for _, r := range c {
		if (r < '0' || r > '9') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}
