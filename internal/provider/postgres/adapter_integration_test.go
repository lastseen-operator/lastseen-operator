//go:build integration

package postgres

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
	"github.com/lastseen-operator/lastseen-operator/internal/provider"
)

// Run with a live database:
//
//	LASTSEEN_PG_HOST=... LASTSEEN_PG_PORT=5432 LASTSEEN_PG_DB=... LASTSEEN_PG_USER=... \
//	LASTSEEN_PG_PASSWORD=... LASTSEEN_PG_SSLMODE=require go test -tags integration ./internal/provider/postgres/...
func TestLivePostgres(t *testing.T) {
	host := os.Getenv("LASTSEEN_PG_HOST")
	if host == "" {
		t.Skip("LASTSEEN_PG_HOST is not set")
	}
	port := 5432
	if v := os.Getenv("LASTSEEN_PG_PORT"); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil {
			t.Fatalf("LASTSEEN_PG_PORT: %v", err)
		}
		port = p
	}
	sslmode := os.Getenv("LASTSEEN_PG_SSLMODE")
	if sslmode == "" {
		sslmode = "require"
	}
	user := os.Getenv("LASTSEEN_PG_USER")
	identity := os.Getenv("LASTSEEN_PG_IDENTITY")
	if identity == "" {
		identity = user
	}
	cfg := securityv1alpha1.PostgresqlConfig{
		Host: host, Port: int32(port), Database: os.Getenv("LASTSEEN_PG_DB"), SSLMode: sslmode, //nolint:gosec // bounded above
	}
	pass := os.Getenv("LASTSEEN_PG_PASSWORD")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Every connection the adapter makes must be read-only.
	pc, err := buildPoolConfig(cfg, []byte(user), []byte(pass))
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
		t.Fatalf("show read-only setting failed")
	}
	if ro != "on" {
		t.Fatalf("default_transaction_read_only is %q, want on", ro)
	}

	a, err := New(ctx, cfg, []byte(user), []byte(pass))
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer a.Close()

	ev, err := a.Observe(ctx, provider.ObservationRequest{
		Credential: provider.CredentialRef{Provider: Name, Identifier: identity},
		Kind:       provider.KindUsageInWindow, Window: time.Hour, Now: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("Observe failed (is the role a member of pg_read_all_stats?): %v", err)
	}
	if verr := ev.Valid(); verr != nil {
		t.Fatalf("invalid evidence: %v", verr)
	}
}
