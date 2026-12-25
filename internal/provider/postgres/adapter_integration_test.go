//go:build integration

package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
	"github.com/lastseen-operator/lastseen-operator/internal/discovery"
	"github.com/lastseen-operator/lastseen-operator/internal/provider"
)

type livePGEnv struct {
	cfg          securityv1alpha1.PostgresqlConfig
	user         string
	pass         string
	identity     string
	identityPass string
	unprivUser   string
	unprivPass   string
}

func loadLivePGEnv(t *testing.T) livePGEnv {
	t.Helper()

	host := os.Getenv("LASTSEEN_PG_HOST")
	if host == "" {
		t.Skip("LASTSEEN_PG_HOST is not set")
	}
	port := 5432
	if v := os.Getenv("LASTSEEN_PG_PORT"); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			t.Fatalf("LASTSEEN_PG_PORT invalid: %q (%v)", v, err)
		}
		port = p
	}
	sslmode := os.Getenv("LASTSEEN_PG_SSLMODE")
	if sslmode == "" {
		sslmode = "require"
	}
	user := os.Getenv("LASTSEEN_PG_USER")
	pass := os.Getenv("LASTSEEN_PG_PASSWORD")
	identity := os.Getenv("LASTSEEN_PG_IDENTITY")
	if identity == "" {
		identity = user
	}
	identityPass := os.Getenv("LASTSEEN_PG_IDENTITY_PASSWORD")
	if identityPass == "" && identity == user {
		identityPass = pass
	}

	return livePGEnv{
		cfg: securityv1alpha1.PostgresqlConfig{
			Host:     host,
			Port:     int32(port), //nolint:gosec // bounded to 1..65535 above
			Database: os.Getenv("LASTSEEN_PG_DB"),
			SSLMode:  sslmode,
		},
		user:         user,
		pass:         pass,
		identity:     identity,
		identityPass: identityPass,
		unprivUser:   os.Getenv("LASTSEEN_PG_UNPRIV_USER"),
		unprivPass:   os.Getenv("LASTSEEN_PG_UNPRIV_PASSWORD"),
	}
}

func openTargetConn(ctx context.Context, cfg securityv1alpha1.PostgresqlConfig, user, pass string) (*pgx.Conn, error) {
	dsn := fmt.Sprintf(
		"host=%s port=%d dbname=%s sslmode=%s",
		dsnQuote(cfg.Host), cfg.Port, dsnQuote(cfg.Database), dsnQuote(cfg.SSLMode),
	)
	cc, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cc.User = user
	cc.Password = pass
	cc.ConnectTimeout = 5 * time.Second
	return pgx.ConnectConfig(ctx, cc)
}

func closeConn(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = conn.Close(cctx)
}

func waitForZeroSessions(t *testing.T, ctx context.Context, a *Adapter, identity string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		stats, err := a.SampleSessions(ctx, identity, 5*time.Minute, time.Now().UTC(), nil)
		if err == nil && stats.PreflightOK && stats.ActiveOldSessions == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for zero sessions for %q (last stats=%+v, err=%v)", identity, stats, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// Run with a live database (or via `make test-integration-pg`):
//
//	LASTSEEN_PG_HOST=... LASTSEEN_PG_PORT=5432 LASTSEEN_PG_DB=... LASTSEEN_PG_USER=... \
//	LASTSEEN_PG_PASSWORD=... LASTSEEN_PG_SSLMODE=require go test -race -tags integration -v ./internal/provider/postgres/...
func TestLivePostgres(t *testing.T) {
	env := loadLivePGEnv(t)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// Every connection the adapter makes must be read-only.
	pc, err := buildPoolConfig(env.cfg, []byte(env.user), []byte(env.pass))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var ro string
	if err := pool.QueryRow(ctx, "SHOW default_transaction_read_only").Scan(&ro); err != nil {
		t.Fatalf("show read-only setting failed: %v", err)
	}
	if ro != "on" {
		t.Fatalf("default_transaction_read_only is %q, want on", ro)
	}

	a, err := New(ctx, env.cfg, []byte(env.user), []byte(env.pass))
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer a.Close()

	// Baseline Observe check (backward-compatible with single-role LASTSEEN_PG_* runs).
	ev, err := a.Observe(ctx, provider.ObservationRequest{
		Credential: provider.CredentialRef{Provider: Name, Identifier: env.identity},
		Kind:       provider.KindUsageInWindow,
		Window:     time.Hour,
		Now:        time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("Observe failed (is the role a member of pg_read_all_stats?): %v", err)
	}
	if verr := ev.Valid(); verr != nil {
		t.Fatalf("invalid evidence: %v", verr)
	}

	t.Run("1_RogueExternalProcessUnattributed", func(t *testing.T) {
		if env.identityPass == "" {
			t.Skip("LASTSEEN_PG_IDENTITY_PASSWORD is not set")
		}
		waitForZeroSessions(t, ctx, a, env.identity)

		conn, err := openTargetConn(ctx, env.cfg, env.identity, env.identityPass)
		if err != nil {
			t.Fatalf("open target connection failed: %v", err)
		}
		defer func() {
			closeConn(t, conn)
			waitForZeroSessions(t, ctx, a, env.identity)
		}()

		var one int
		if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
			t.Fatalf("target SELECT 1 failed: one=%d err=%v", one, err)
		}

		// Empty PodIPIndex represents a client outside Kubernetes (LS-UNATTRIBUTED-CLIENT).
		stats, err := a.SampleSessions(ctx, env.identity, 5*time.Minute, time.Now().UTC(), discovery.PodIPIndex{})
		if err != nil {
			t.Fatalf("SampleSessions failed: %v", err)
		}
		if !stats.PreflightOK || !stats.CoverageComplete {
			t.Fatalf("expected PreflightOK=true and CoverageComplete=true, got %+v", stats)
		}
		if stats.ActiveOldSessions < 1 {
			t.Fatalf("expected ActiveOldSessions >= 1, got %+v", stats)
		}
		if stats.UnattributedSessions < 1 {
			t.Fatalf("expected UnattributedSessions >= 1 (LS-UNATTRIBUTED-CLIENT), got %+v", stats)
		}
	})

	t.Run("2_IdlePooledConnectionInsideVsOutsideWindow", func(t *testing.T) {
		if env.identityPass == "" {
			t.Skip("LASTSEEN_PG_IDENTITY_PASSWORD is not set")
		}
		waitForZeroSessions(t, ctx, a, env.identity)

		conn, err := openTargetConn(ctx, env.cfg, env.identity, env.identityPass)
		if err != nil {
			t.Fatalf("open target connection failed: %v", err)
		}
		defer func() {
			closeConn(t, conn)
			waitForZeroSessions(t, ctx, a, env.identity)
		}()

		var one int
		if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil {
			t.Fatalf("target SELECT 1 failed: %v", err)
		}

		// Recent idle connection inside window must be counted.
		insideStats, err := a.SampleSessions(ctx, env.identity, 5*time.Minute, time.Now().UTC(), nil)
		if err != nil {
			t.Fatalf("SampleSessions (inside window) failed: %v", err)
		}
		if !insideStats.PreflightOK || insideStats.ActiveOldSessions < 1 {
			t.Fatalf("expected PreflightOK=true and ActiveOldSessions >= 1 inside window, got %+v", insideStats)
		}

		// After sleeping >50ms, a 1ms observation window excludes the older idle connection.
		time.Sleep(80 * time.Millisecond)
		outsideStats, err := a.SampleSessions(ctx, env.identity, 1*time.Millisecond, time.Now().UTC(), nil)
		if err != nil {
			t.Fatalf("SampleSessions (outside window) failed: %v", err)
		}
		if !outsideStats.PreflightOK || !outsideStats.CoverageComplete {
			t.Fatalf("expected PreflightOK=true and CoverageComplete=true outside window, got %+v", outsideStats)
		}
		if outsideStats.ActiveOldSessions < 1 {
			t.Fatalf("expected ActiveOldSessions >= 1 for open idle connection outside 1ms window, got %+v", outsideStats)
		}
	})

	t.Run("3_OldConnectionIdleAndActiveQueryBothCounted", func(t *testing.T) {
		if env.identityPass == "" {
			t.Skip("LASTSEEN_PG_IDENTITY_PASSWORD is not set")
		}
		waitForZeroSessions(t, ctx, a, env.identity)

		conn, err := openTargetConn(ctx, env.cfg, env.identity, env.identityPass)
		if err != nil {
			t.Fatalf("open target connection failed: %v", err)
		}
		defer func() {
			closeConn(t, conn)
			waitForZeroSessions(t, ctx, a, env.identity)
		}()

		var one int
		if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil {
			t.Fatalf("target SELECT 1 failed: %v", err)
		}

		// Age the connection so backend_start is strictly older than now - window.
		time.Sleep(80 * time.Millisecond)
		const shortWindow = 10 * time.Millisecond

		idleStats, err := a.SampleSessions(ctx, env.identity, shortWindow, time.Now().UTC(), nil)
		if err != nil {
			t.Fatalf("SampleSessions (old idle) failed: %v", err)
		}
		if idleStats.ActiveOldSessions < 1 {
			t.Fatalf("expected old idle connection to report ActiveOldSessions >= 1, got %+v", idleStats)
		}

		// Run an active query on the same old connection; active state must be counted.
		sleepCtx, cancelSleep := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = conn.Exec(sleepCtx, "SELECT pg_sleep(5)")
		}()
		defer func() {
			cancelSleep()
			<-done
		}()

		deadline := time.Now().Add(2 * time.Second)
		var activeStats SessionStats
		for {
			activeStats, err = a.SampleSessions(ctx, env.identity, shortWindow, time.Now().UTC(), nil)
			if err != nil {
				t.Fatalf("SampleSessions (old active) failed: %v", err)
			}
			if activeStats.ActiveOldSessions >= 1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("expected ActiveOldSessions >= 1 while pg_sleep is active, got %+v", activeStats)
			}
			time.Sleep(25 * time.Millisecond)
		}
		if !activeStats.PreflightOK || !activeStats.CoverageComplete {
			t.Fatalf("expected PreflightOK=true and CoverageComplete=true, got %+v", activeStats)
		}
	})

	t.Run("4_AdapterTimeoutFailsClosedAsErrTransient", func(t *testing.T) {
		req := provider.ObservationRequest{
			Credential: provider.CredentialRef{Provider: Name, Identifier: env.identity},
			Kind:       provider.KindUsageInWindow,
			Window:     time.Minute,
			Now:        time.Now().UTC(),
		}

		// Canceled context must fail closed with ErrTransient and zero evidence/stats.
		canceledCtx, cancelNow := context.WithCancel(ctx)
		cancelNow()

		stats, err := a.SampleSessions(canceledCtx, env.identity, time.Minute, time.Now().UTC(), nil)
		if !errors.Is(err, provider.ErrTransient) {
			t.Fatalf("SampleSessions(canceled): got err=%v, want errors.Is(_, provider.ErrTransient)", err)
		}
		if stats != (SessionStats{}) {
			t.Fatalf("SampleSessions(canceled): expected zero SessionStats, got %+v", stats)
		}

		ev, err := a.Observe(canceledCtx, req)
		if !errors.Is(err, provider.ErrTransient) {
			t.Fatalf("Observe(canceled): got err=%v, want errors.Is(_, provider.ErrTransient)", err)
		}
		if !ev.IsZero() {
			t.Fatalf("Observe(canceled): expected zero Evidence, got %+v", ev)
		}

		// Expired deadline must also fail closed with ErrTransient and zero evidence/stats.
		timeoutCtx, cancelTimeout := context.WithTimeout(ctx, time.Nanosecond)
		defer cancelTimeout()
		time.Sleep(2 * time.Millisecond)

		stats, err = a.SampleSessions(timeoutCtx, env.identity, time.Minute, time.Now().UTC(), nil)
		if !errors.Is(err, provider.ErrTransient) {
			t.Fatalf("SampleSessions(timeout): got err=%v, want errors.Is(_, provider.ErrTransient)", err)
		}
		if stats != (SessionStats{}) {
			t.Fatalf("SampleSessions(timeout): expected zero SessionStats, got %+v", stats)
		}

		ev, err = a.Observe(timeoutCtx, req)
		if !errors.Is(err, provider.ErrTransient) {
			t.Fatalf("Observe(timeout): got err=%v, want errors.Is(_, provider.ErrTransient)", err)
		}
		if !ev.IsZero() {
			t.Fatalf("Observe(timeout): expected zero Evidence, got %+v", ev)
		}
	})

	t.Run("5_MissingPgReadAllStatsFailsClosed", func(t *testing.T) {
		if env.unprivUser == "" || env.unprivPass == "" {
			t.Skip("LASTSEEN_PG_UNPRIV_USER / LASTSEEN_PG_UNPRIV_PASSWORD not set")
		}
		if env.identityPass == "" {
			t.Skip("LASTSEEN_PG_IDENTITY_PASSWORD is not set")
		}
		waitForZeroSessions(t, ctx, a, env.identity)

		// Hold an active session as the target role while querying with an unprivileged monitor role.
		conn, err := openTargetConn(ctx, env.cfg, env.identity, env.identityPass)
		if err != nil {
			t.Fatalf("open target connection failed: %v", err)
		}
		defer func() {
			closeConn(t, conn)
			waitForZeroSessions(t, ctx, a, env.identity)
		}()

		var one int
		if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil {
			t.Fatalf("target SELECT 1 failed: %v", err)
		}

		unpriv, err := New(ctx, env.cfg, []byte(env.unprivUser), []byte(env.unprivPass))
		if err != nil {
			t.Fatalf("New(unpriv) failed: %v", err)
		}
		defer unpriv.Close()

		stats, err := unpriv.SampleSessions(ctx, env.identity, 5*time.Minute, time.Now().UTC(), nil)
		if err != nil {
			t.Fatalf("SampleSessions(unpriv) returned unexpected error: %v", err)
		}
		if stats.PreflightOK || stats.CoverageComplete {
			t.Fatalf("expected PreflightOK=false and CoverageComplete=false without pg_read_all_stats, got %+v", stats)
		}

		ev, err := unpriv.Observe(ctx, provider.ObservationRequest{
			Credential: provider.CredentialRef{Provider: Name, Identifier: env.identity},
			Kind:       provider.KindUsageInWindow,
			Window:     time.Hour,
			Now:        time.Now().UTC(),
		})
		if !errors.Is(err, provider.ErrUnauthorized) {
			t.Fatalf("Observe(unpriv): got err=%v, want errors.Is(_, provider.ErrUnauthorized)", err)
		}
		if !ev.IsZero() {
			t.Fatalf("Observe(unpriv): expected zero Evidence on ErrUnauthorized, got %+v", ev)
		}
	})

	t.Run("7_UnknownIdentityRoleFailsClosed", func(t *testing.T) {
		stats, err := a.SampleSessions(ctx, "lastseen_nonexistent_typo_role", 5*time.Minute, time.Now().UTC(), nil)
		if !errors.Is(err, provider.ErrNotFound) {
			t.Fatalf("SampleSessions(unknown role): got stats=%+v err=%v, want errors.Is(_, provider.ErrNotFound)", stats, err)
		}
		if stats.ActiveOldSessions != 0 {
			t.Fatalf("SampleSessions(unknown role): expected zero stats, got %+v", stats)
		}
	})
}
