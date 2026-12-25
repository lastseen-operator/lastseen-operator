package bench

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
	"github.com/lastseen-operator/lastseen-operator/internal/controller"
	"github.com/lastseen-operator/lastseen-operator/internal/provider/postgres"
)

const identity = "payments_app_v1"

var errOutage = errors.New("simulated provider outage")

// simDB is a simulated pg_stat_activity at the current simulated time.
type simDB struct {
	scn *Scenario
	t0  time.Time
	now time.Time
}

type activityRow struct {
	state     string
	start     time.Time
	xact      *time.Time
	lastState time.Time
	addr      string
}

func (d *simDB) rows() []activityRow {
	at := d.now.Sub(d.t0)
	var out []activityRow
	for _, s := range d.scn.Sessions {
		if at < s.Open.From || at >= s.Open.To {
			continue
		}
		row := activityRow{state: "idle", start: d.t0.Add(s.Open.From), addr: s.Addr}
		row.lastState = row.start
		for _, b := range s.Busy {
			switch {
			case at >= b.From && at < b.To:
				x := d.t0.Add(b.From)
				row.state, row.xact, row.lastState = "active", &x, x
			case b.To <= at && d.t0.Add(b.To).After(row.lastState):
				row.lastState = d.t0.Add(b.To)
			}
		}
		out = append(out, row)
	}
	return out
}

// QueryRow answers the privilege preflight.
func (d *simDB) QueryRow(context.Context, string, ...any) pgx.Row { return boolRow{} }

// Query answers the session statement. The simulator honours the columns the
// adapter really asks for: state_change is only visible if the SQL reads it.
func (d *simDB) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	return &simRows{rows: d.rows(), readsStateChange: strings.Contains(sql, "state_change"), i: -1}, nil
}

// Close implements postgres.Querier.
func (d *simDB) Close() {}

type boolRow struct{}

func (boolRow) Scan(dest ...any) error {
	switch p := dest[0].(type) {
	case *bool:
		*p = true
		return nil
	case **bool:
		v := true
		*p = &v
		return nil
	default:
		return errors.New("bench: unexpected query row destination")
	}
}

type simRows struct {
	rows             []activityRow
	readsStateChange bool
	i                int
}

func (r *simRows) Next() bool                                   { r.i++; return r.i < len(r.rows) }
func (r *simRows) Close()                                       {}
func (r *simRows) Err() error                                   { return nil }
func (r *simRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *simRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *simRows) Values() ([]any, error)                       { return nil, errors.New("bench: not implemented") }
func (r *simRows) RawValues() [][]byte                          { return nil }
func (r *simRows) TypeMap() *pgtype.Map                         { return nil }
func (r *simRows) Conn() *pgx.Conn                              { return nil }

func (r *simRows) Scan(dest ...any) error {
	if len(dest) != 5 {
		return errors.New("bench: the session statement changed shape")
	}
	row := r.rows[r.i]
	user, userOK := dest[0].(**string)
	state, stateOK := dest[1].(**string)
	start, startOK := dest[2].(**time.Time)
	xact, xactOK := dest[3].(**time.Time)
	addr, addrOK := dest[4].(*string)
	if !userOK || !stateOK || !startOK || !xactOK || !addrOK {
		return errors.New("bench: unexpected session destination types")
	}
	name := identity
	*user, *state, *start, *addr = &name, &row.state, &row.start, row.addr
	*xact = row.xact
	if r.readsStateChange && (row.xact == nil || row.lastState.After(*row.xact)) {
		*xact = &row.lastState
	}
	return nil
}

// simRegistry hands the reconciler a sampler backed by the real adapter.
type simRegistry struct{ db *simDB }

func (r simRegistry) SamplerFor(context.Context, *securityv1alpha1.ProviderConfig) (controller.SessionSampler, error) {
	return r, nil
}

func (r simRegistry) Sample(ctx context.Context, req controller.SampleRequest) (controller.SessionEvidence, error) {
	at := r.db.now.Sub(r.db.t0)
	for _, o := range r.db.scn.Outage {
		if at >= o.From && at < o.To {
			return controller.SessionEvidence{}, errOutage
		}
	}
	stats, err := postgres.NewWithQuerier(r.db).SampleSessions(ctx, req.Identity, req.Window, req.Now, req.PodIPs)
	if err != nil {
		return controller.SessionEvidence{}, err
	}
	return controller.SessionEvidence(stats), nil
}
