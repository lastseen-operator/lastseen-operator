package postgres

import "github.com/lastseen-operator/lastseen-operator/internal/redact"

// Querier is the read-only query surface the Adapter needs. It is exported so
// bench/ can drive the real session classification rules against a simulated
// pg_stat_activity.
type Querier = querier

// NewWithQuerier builds an Adapter over q. Production code uses New.
func NewWithQuerier(q Querier) *Adapter { return newAdapter(q, redact.NewRegistry()) }
