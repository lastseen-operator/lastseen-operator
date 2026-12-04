package conformance_test

import (
	"context"
	"errors"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lastseen-operator/lastseen-operator/internal/provider"
	"github.com/lastseen-operator/lastseen-operator/internal/provider/conformance"
	"github.com/lastseen-operator/lastseen-operator/internal/provider/fake"
)

// canary is a fake value used only by tests.
const canary = "canary-5f3a9c1e-AUDIT-secret"

type observeFunc func(ctx context.Context, inner provider.EvidenceProvider, req provider.ObservationRequest) (provider.Evidence, error)

// wrapper lets a test replace Observe on top of the working fake.
type wrapper struct {
	provider.EvidenceProvider
	observe observeFunc
}

func (w wrapper) Observe(ctx context.Context, req provider.ObservationRequest) (provider.Evidence, error) {
	return w.observe(ctx, w.EvidenceProvider, req)
}

func baseFixture() conformance.Fixture {
	return conformance.Fixture{
		Canary:     canary,
		Credential: provider.CredentialRef{Provider: fake.Name, Identifier: "app_user", Scope: "test"},
		Now:        time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
		Patience:   200 * time.Millisecond,
	}
}

func fixtureWith(observe observeFunc) conformance.Fixture {
	f := baseFixture()
	f.New = func(s conformance.Scenario) (provider.EvidenceProvider, conformance.Backend) {
		base, err := fake.ForScenario(string(s), canary)
		if err != nil {
			panic(err)
		}
		if observe == nil {
			return base, base
		}
		return wrapper{EvidenceProvider: base, observe: observe}, base
	}
	return f
}

func confident(req provider.ObservationRequest, source string) provider.Evidence {
	return provider.Evidence{
		Source: source, Credential: req.Credential, Kind: req.Kind,
		Observation: provider.ObsNotUsed, Coverage: provider.CoverageFull,
		WindowStart: req.Now.Add(-req.Window), WindowEnd: req.Now, ObservedAt: req.Now,
	}
}

func names(v map[string][]string) []string {
	out := make([]string, 0, len(v))
	for k := range v {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestTheSuitePassesAGoodProvider(t *testing.T) {
	if v := conformance.Violations(fixtureWith(nil)); len(v) != 0 {
		t.Fatalf("the reference provider must pass every check, but these failed: %v", names(v))
	}
}

func TestTheSuiteCatchesBrokenProviders(t *testing.T) {
	cases := []struct {
		name    string
		check   string
		observe observeFunc
	}{
		{"confident NotUsed together with an error", conformance.CheckErrorsNeverConfident,
			func(ctx context.Context, inner provider.EvidenceProvider, req provider.ObservationRequest) (provider.Evidence, error) {
				ev, err := inner.Observe(ctx, req)
				if err != nil {
					ev = confident(req, inner.Name())
				}
				return ev, err
			}},
		{"leaks the canary in an error", conformance.CheckNoSecrets,
			func(ctx context.Context, inner provider.EvidenceProvider, req provider.ObservationRequest) (provider.Evidence, error) {
				ev, err := inner.Observe(ctx, req)
				if err != nil {
					err = provider.NewError(provider.ErrUnauthorized, inner.Name(), "observe", errors.New("backend said "+canary))
				}
				return ev, err
			}},
		{"ignores its context", conformance.CheckContext,
			func(ctx context.Context, inner provider.EvidenceProvider, req provider.ObservationRequest) (provider.Evidence, error) {
				if _, has := ctx.Deadline(); has || ctx.Err() != nil {
					time.Sleep(400 * time.Millisecond)
					return inner.Observe(context.Background(), req)
				}
				return inner.Observe(ctx, req)
			}},
		{"uses the wall clock", conformance.CheckDeterministic,
			func(ctx context.Context, inner provider.EvidenceProvider, req provider.ObservationRequest) (provider.Evidence, error) {
				ev, err := inner.Observe(ctx, req)
				if err == nil {
					ev.ObservedAt = time.Now()
				}
				return ev, err
			}},
		{"ignores the retention limit", conformance.CheckRetentionAndLag,
			func(ctx context.Context, inner provider.EvidenceProvider, req provider.ObservationRequest) (provider.Evidence, error) {
				if req.Window > 30*24*time.Hour {
					short := req
					short.Window = time.Hour
					ev, err := inner.Observe(ctx, short)
					ev.WindowStart = ev.WindowEnd.Add(-req.Window)
					return ev, err
				}
				return inner.Observe(ctx, req)
			}},
		{"mixes up NotFound and Unsupported", conformance.CheckErrorsNeverConfident,
			func(ctx context.Context, inner provider.EvidenceProvider, req provider.ObservationRequest) (provider.Evidence, error) {
				ev, err := inner.Observe(ctx, req)
				if errors.Is(err, provider.ErrNotFound) {
					err = provider.NewError(provider.ErrUnsupported, inner.Name(), "observe", nil)
				}
				return ev, err
			}},
		{"accepts an invalid request", conformance.CheckInvalidRequests,
			func(ctx context.Context, inner provider.EvidenceProvider, req provider.ObservationRequest) (provider.Evidence, error) {
				if req.Validate() != nil {
					return confident(req, inner.Name()), nil
				}
				return inner.Observe(ctx, req)
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := conformance.Violations(fixtureWith(tc.observe))
			if len(v[tc.check]) == 0 {
				t.Fatalf("the suite did not catch this fault in check %q; checks that failed: %v", tc.check, names(v))
			}
		})
	}
}

type countingBackend struct {
	*fake.Provider
	calls *atomic.Int32
}

func (c countingBackend) Mutations() int { return int(c.calls.Load()) }

func TestTheSuiteCatchesAProviderThatChangesState(t *testing.T) {
	f := baseFixture()
	f.New = func(s conformance.Scenario) (provider.EvidenceProvider, conformance.Backend) {
		base, err := fake.ForScenario(string(s), canary)
		if err != nil {
			panic(err)
		}
		var calls atomic.Int32
		w := wrapper{EvidenceProvider: base, observe: func(ctx context.Context, inner provider.EvidenceProvider, req provider.ObservationRequest) (provider.Evidence, error) {
			calls.Add(1) // pretends every observation also writes something
			return inner.Observe(ctx, req)
		}}
		return w, countingBackend{Provider: base, calls: &calls}
	}
	if v := conformance.Violations(f); len(v[conformance.CheckReadOnly]) == 0 {
		t.Fatalf("the suite did not catch a provider that changes state; checks that failed: %v", names(v))
	}
}
