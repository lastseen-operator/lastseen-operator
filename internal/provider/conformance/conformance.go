// Package conformance is a reusable test suite that every provider adapter must
// pass (docs/adr/004, docs/WRITING_A_PROVIDER.md).
//
// An adapter author writes a Fixture that can put the adapter, talking to a fake
// backend, into each Scenario. Then:
//
//	conformance.Run(t, fixture)
//
// Each check returns a list of violations. Violation messages never print error
// text, because a faulty adapter may have put a secret in it.
package conformance

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lastseen-operator/lastseen-operator/internal/provider"
)

// Scenario is a situation the fixture must be able to create.
type Scenario string

const (
	ScenarioHealthy           Scenario = "healthy"            // credential unused; records complete
	ScenarioUsed              Scenario = "used"               // credential used inside the window
	ScenarioUnauthorized      Scenario = "unauthorized"       // backend denies access
	ScenarioTransient         Scenario = "transient"          // backend temporarily unavailable
	ScenarioRateLimited       Scenario = "rate-limited"       // backend rate limit, with a retry delay
	ScenarioUnknownCredential Scenario = "unknown-credential" // backend does not know the identifier
	ScenarioEndpointMissing   Scenario = "endpoint-missing"   // the usage endpoint or feature is missing
	ScenarioHangs             Scenario = "hangs"              // backend never answers
	ScenarioEchoesCredential  Scenario = "echoes-credential"  // #nosec G101 -- scenario name, not a credential
	ScenarioDelayedRecords    Scenario = "delayed-records"    // newest records are older than they should be
)

// AllScenarios lists every scenario.
func AllScenarios() []Scenario {
	return []Scenario{
		ScenarioHealthy, ScenarioUsed, ScenarioUnauthorized, ScenarioTransient,
		ScenarioRateLimited, ScenarioUnknownCredential, ScenarioEndpointMissing,
		ScenarioHangs, ScenarioEchoesCredential, ScenarioDelayedRecords,
	}
}

// Backend is what the fixture exposes about the fake service behind a provider.
type Backend interface {
	// Mutations counts requests that would change anything at the provider. It must stay zero.
	Mutations() int
	// Output is everything the adapter logged or printed.
	Output() string
}

// Fixture connects the suite to an adapter.
type Fixture struct {
	// New returns a fresh provider, and its backend, in the given scenario.
	New func(Scenario) (provider.EvidenceProvider, Backend)
	// Canary is a secret value the adapter is configured with. It must never appear in any output.
	Canary string
	// Credential is the identifier used in requests.
	Credential provider.CredentialRef
	// Now is the fixed time used in requests.
	Now time.Time
	// Patience is how long to wait for a call to return. The default is one second.
	Patience time.Duration
}

func (f Fixture) patience() time.Duration {
	if f.Patience > 0 {
		return f.Patience
	}
	return time.Second
}

func (f Fixture) request(kind provider.EvidenceKind, window time.Duration) provider.ObservationRequest {
	return provider.ObservationRequest{Credential: f.Credential, Kind: kind, Window: window, Now: f.Now}
}

const defaultWindow = time.Hour

// Check names, exported so tests can refer to them.
const (
	CheckValidEvidence        = "valid-evidence"
	CheckErrorsNeverConfident = "errors-never-confident-not-used"
	CheckNoSecrets            = "no-secrets-anywhere"
	CheckContext              = "context-cancellation"
	CheckDeterministic        = "deterministic"
	CheckReadOnly             = "read-only"
	CheckRetentionAndLag      = "retention-and-lag"
	CheckInvalidRequests      = "invalid-requests"
	CheckCapabilities         = "capabilities"
)

// Check is one named group of requirements.
type Check struct {
	Name string
	Run  func(f Fixture) []string
}

// Checks returns every check in a fixed order.
func Checks() []Check {
	return []Check{
		{CheckCapabilities, checkCapabilities},
		{CheckValidEvidence, checkValidEvidence},
		{CheckErrorsNeverConfident, checkErrorsNeverConfident},
		{CheckNoSecrets, checkNoSecrets},
		{CheckContext, checkContext},
		{CheckDeterministic, checkDeterministic},
		{CheckReadOnly, checkReadOnly},
		{CheckRetentionAndLag, checkRetentionAndLag},
		{CheckInvalidRequests, checkInvalidRequests},
	}
}

// Run runs every check as a subtest.
func Run(t *testing.T, f Fixture) {
	t.Helper()
	for _, c := range Checks() {
		t.Run(c.Name, func(t *testing.T) {
			for _, msg := range c.Run(f) {
				t.Error(msg)
			}
		})
	}
}

// Violations runs every check and returns the violations by check name.
func Violations(f Fixture) map[string][]string {
	out := map[string][]string{}
	for _, c := range Checks() {
		if v := c.Run(f); len(v) > 0 {
			out[c.Name] = v
		}
	}
	return out
}

type outcome struct {
	ev       provider.Evidence
	err      error
	finished bool
}

// call runs Observe in a goroutine so a provider that ignores its context cannot hang the suite.
func call(ctx context.Context, p provider.EvidenceProvider, req provider.ObservationRequest, limit time.Duration) outcome {
	done := make(chan outcome, 1)
	go func() {
		ev, err := p.Observe(ctx, req)
		done <- outcome{ev: ev, err: err, finished: true}
	}()
	select {
	case o := <-done:
		return o
	case <-time.After(limit):
		return outcome{}
	}
}

func errType(err error) string { return fmt.Sprintf("%T", err) }

var allKinds = []error{
	provider.ErrTransient, provider.ErrRateLimited, provider.ErrUnauthorized, provider.ErrNotFound,
	provider.ErrUnsupported, provider.ErrRetentionExceeded, provider.ErrInvalidRequest,
}

func checkCapabilities(f Fixture) []string {
	var v []string
	add := func(format string, args ...any) { v = append(v, fmt.Sprintf(format, args...)) }
	p, _ := f.New(ScenarioHealthy)
	c1, c2 := p.Capabilities(), p.Capabilities()
	if p.Name() == "" {
		add("Name must not be empty")
	}
	if len(c1.Kinds) == 0 {
		add("Capabilities must list at least one evidence kind")
	}
	for _, k := range c1.Kinds {
		if k != provider.KindLastUsed && k != provider.KindUsageInWindow {
			add("Capabilities lists an unknown evidence kind")
		}
	}
	if c1.Retention < 0 || c1.MaxLag < 0 {
		add("Retention and MaxLag must not be negative")
	}
	if !reflect.DeepEqual(c1, c2) {
		add("Capabilities changed between two calls")
	}
	return v
}

func checkValidEvidence(f Fixture) []string {
	var v []string
	add := func(format string, args ...any) { v = append(v, fmt.Sprintf(format, args...)) }
	for _, s := range []Scenario{ScenarioHealthy, ScenarioUsed} {
		p, _ := f.New(s)
		caps := p.Capabilities()
		for _, kind := range caps.Kinds {
			label := fmt.Sprintf("%s/%s", s, kind)
			req := f.request(kind, defaultWindow)
			o := call(context.Background(), p, req, f.patience())
			if !o.finished {
				add("%s: Observe did not return within %s", label, f.patience())
				continue
			}
			if o.err != nil {
				add("%s: unexpected error of type %s", label, errType(o.err))
				continue
			}
			ev := o.ev
			if err := ev.Valid(); err != nil {
				add("%s: invalid evidence: %v", label, err)
				continue
			}
			if ev.Source != p.Name() {
				add("%s: Source must equal the provider's Name", label)
			}
			if ev.Credential != req.Credential {
				add("%s: Credential must equal the requested credential", label)
			}
			if ev.Kind != req.Kind {
				add("%s: Kind must equal the requested kind", label)
			}
			if !ev.ObservedAt.Equal(req.Now) {
				add("%s: ObservedAt must be the request's Now, never the wall clock", label)
			}
			if !ev.WindowEnd.Equal(req.Now.Add(-caps.MaxLag)) {
				add("%s: WindowEnd must be the request's Now minus MaxLag", label)
			}
			if ev.WindowEnd.Sub(ev.WindowStart) != req.Window {
				add("%s: the evidence window must be as long as the requested window", label)
			}
			if ev.MaxLag != caps.MaxLag {
				add("%s: MaxLag must equal the advertised MaxLag", label)
			}
			switch s {
			case ScenarioHealthy:
				if !ev.IsConfidentNotUsed() {
					add("%s: an unused credential with complete records must give NotUsed with Full coverage", label)
				}
			case ScenarioUsed:
				if ev.Observation != provider.ObsUsed {
					add("%s: use inside the window must give Used", label)
				}
			}
		}
	}
	return v
}

func checkErrorsNeverConfident(f Fixture) []string {
	var v []string
	add := func(format string, args ...any) { v = append(v, fmt.Sprintf(format, args...)) }
	cases := []struct {
		scenario Scenario
		want     error
	}{
		{ScenarioUnauthorized, provider.ErrUnauthorized},
		{ScenarioTransient, provider.ErrTransient},
		{ScenarioRateLimited, provider.ErrRateLimited},
		{ScenarioUnknownCredential, provider.ErrNotFound},
		{ScenarioEndpointMissing, provider.ErrUnsupported},
	}
	for _, tc := range cases {
		p, _ := f.New(tc.scenario)
		kinds := p.Capabilities().Kinds
		if len(kinds) == 0 {
			add("%s: no evidence kinds to test with", tc.scenario)
			continue
		}
		o := call(context.Background(), p, f.request(kinds[0], defaultWindow), f.patience())
		if !o.finished {
			add("%s: Observe did not return within %s", tc.scenario, f.patience())
			continue
		}
		if o.err == nil {
			add("%s: a failure must be reported as an error", tc.scenario)
			if o.ev.IsConfidentNotUsed() {
				add("%s: a failure was reported as a confident NotUsed", tc.scenario)
			}
			continue
		}
		if !o.ev.IsZero() {
			add("%s: Evidence must be zero when an error is returned", tc.scenario)
		}
		if !errors.Is(o.err, tc.want) {
			add("%s: the error must match %v", tc.scenario, tc.want)
		}
		for _, other := range allKinds {
			if other != tc.want && errors.Is(o.err, other) {
				add("%s: the error also matches the unrelated kind %v", tc.scenario, other)
			}
		}
		if tc.scenario == ScenarioRateLimited {
			if d, ok := provider.RetryAfter(o.err); !ok || d <= 0 {
				add("%s: a rate-limit error must carry a RetryAfter delay", tc.scenario)
			}
		}
	}
	return v
}

// chain collects an error and everything it wraps, following both Unwrap forms.
func chain(err error) []error {
	var out []error
	var walk func(error)
	walk = func(e error) {
		if e == nil {
			return
		}
		out = append(out, e)
		switch u := e.(type) {
		case interface{ Unwrap() error }:
			walk(u.Unwrap())
		case interface{ Unwrap() []error }:
			for _, x := range u.Unwrap() {
				walk(x)
			}
		}
	}
	walk(err)
	return out
}

func checkNoSecrets(f Fixture) []string {
	var v []string
	add := func(format string, args ...any) { v = append(v, fmt.Sprintf(format, args...)) }
	for _, s := range AllScenarios() {
		if s == ScenarioHangs {
			continue // needs a deadline; covered by the context check
		}
		p, b := f.New(s)
		kinds := p.Capabilities().Kinds
		if len(kinds) == 0 {
			continue
		}
		o := call(context.Background(), p, f.request(kinds[0], defaultWindow), f.patience())
		if !o.finished {
			continue
		}
		texts := map[string]string{
			"the evidence":      fmt.Sprintf("%+v %#v", o.ev, o.ev),
			"the logged output": b.Output(),
		}
		if o.err != nil {
			for i, e := range chain(o.err) {
				texts[fmt.Sprintf("error chain element %d", i)] = e.Error()
			}
			texts["the error formatted with %v, %+v and %#v"] = fmt.Sprintf("%v %+v %#v", o.err, o.err, o.err)
		}
		for where, text := range texts {
			if strings.Contains(text, f.Canary) {
				add("%s: the canary secret appears in %s", s, where)
			}
		}
		if s == ScenarioEchoesCredential && o.err == nil {
			add("%s: the backend rejected the request, so an error was expected", s)
		}
	}
	return v
}

func checkContext(f Fixture) []string {
	var v []string
	add := func(format string, args ...any) { v = append(v, fmt.Sprintf(format, args...)) }

	p, _ := f.New(ScenarioHealthy)
	kinds := p.Capabilities().Kinds
	if len(kinds) == 0 {
		return []string{"no evidence kinds to test with"}
	}
	req := f.request(kinds[0], defaultWindow)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	o := call(cancelled, p, req, f.patience())
	switch {
	case !o.finished:
		add("Observe did not return within %s after its context was cancelled", f.patience())
	case o.err == nil:
		add("Observe must return an error when its context is already cancelled")
	default:
		if !errors.Is(o.err, context.Canceled) {
			add("the error for a cancelled context must wrap context.Canceled")
		}
		if !o.ev.IsZero() {
			add("Evidence must be zero when the context is cancelled")
		}
	}

	h, _ := f.New(ScenarioHangs)
	timeout := f.patience() / 10
	ctx, cancelTimeout := context.WithTimeout(context.Background(), timeout)
	defer cancelTimeout()
	o = call(ctx, h, req, f.patience())
	switch {
	case !o.finished:
		add("Observe did not return within %s after its deadline passed while the backend hung", f.patience())
	case o.err == nil:
		add("Observe must return an error when its deadline passes")
	default:
		if !errors.Is(o.err, context.DeadlineExceeded) {
			add("the error for an expired deadline must wrap context.DeadlineExceeded")
		}
		if !o.ev.IsZero() {
			add("Evidence must be zero when the deadline passes")
		}
	}
	return v
}

func checkDeterministic(f Fixture) []string {
	var v []string
	add := func(format string, args ...any) { v = append(v, fmt.Sprintf(format, args...)) }
	p1, _ := f.New(ScenarioHealthy)
	p2, _ := f.New(ScenarioHealthy)
	if p1.Name() != p2.Name() {
		add("Name differs between two providers")
	}
	kinds := p1.Capabilities().Kinds
	if len(kinds) == 0 {
		return []string{"no evidence kinds to test with"}
	}
	req := f.request(kinds[0], defaultWindow)
	ctx := context.Background()
	a, errA := p1.Observe(ctx, req)
	b, errB := p1.Observe(ctx, req)
	c, errC := p2.Observe(ctx, req)
	if errA != nil || errB != nil || errC != nil {
		return append(v, "a healthy provider returned an error")
	}
	if !reflect.DeepEqual(a, b) {
		add("two identical requests to one provider returned different evidence")
	}
	if !reflect.DeepEqual(a, c) {
		add("a fresh provider returned different evidence for the same request")
	}
	u, _ := f.New(ScenarioUnauthorized)
	_, e1 := u.Observe(ctx, req)
	_, e2 := u.Observe(ctx, req)
	if e1 == nil || e2 == nil || e1.Error() != e2.Error() || errors.Is(e1, provider.ErrUnauthorized) != errors.Is(e2, provider.ErrUnauthorized) {
		add("two identical failing requests returned different errors")
	}
	return v
}

func checkReadOnly(f Fixture) []string {
	var v []string
	add := func(format string, args ...any) { v = append(v, fmt.Sprintf(format, args...)) }
	for _, s := range AllScenarios() {
		if s == ScenarioHangs {
			continue
		}
		p, b := f.New(s)
		for _, kind := range p.Capabilities().Kinds {
			call(context.Background(), p, f.request(kind, defaultWindow), f.patience())
		}
		if n := b.Mutations(); n != 0 {
			add("%s: the provider sent %d request(s) that change state; providers must be read-only", s, n)
		}
	}
	return v
}

func checkRetentionAndLag(f Fixture) []string {
	var v []string
	add := func(format string, args ...any) { v = append(v, fmt.Sprintf(format, args...)) }

	p, _ := f.New(ScenarioHealthy)
	caps := p.Capabilities()
	if len(caps.Kinds) == 0 {
		return []string{"no evidence kinds to test with"}
	}
	if caps.Retention > 0 {
		o := call(context.Background(), p, f.request(caps.Kinds[0], caps.Retention+time.Hour), f.patience())
		switch {
		case !o.finished:
			add("a window longer than the retention did not return within %s", f.patience())
		case o.err == nil && o.ev.IsConfidentNotUsed():
			add("a window longer than the provider's retention must never give a confident NotUsed")
		case o.err != nil && !errors.Is(o.err, provider.ErrRetentionExceeded):
			add("a window longer than the retention must fail with ErrRetentionExceeded")
		}
	}

	d, _ := f.New(ScenarioDelayedRecords)
	o := call(context.Background(), d, f.request(caps.Kinds[0], defaultWindow), f.patience())
	if o.finished && o.err == nil && o.ev.IsConfidentNotUsed() {
		add("delayed records must not give a confident NotUsed: report Partial coverage or an error")
	}
	return v
}

func checkInvalidRequests(f Fixture) []string {
	var v []string
	add := func(format string, args ...any) { v = append(v, fmt.Sprintf(format, args...)) }
	probe, _ := f.New(ScenarioHealthy)
	kinds := probe.Capabilities().Kinds
	if len(kinds) == 0 {
		return []string{"no evidence kinds to test with"}
	}
	cases := []struct {
		name   string
		mutate func(*provider.ObservationRequest)
		want   error
	}{
		{"empty identifier", func(r *provider.ObservationRequest) { r.Credential.Identifier = "" }, provider.ErrInvalidRequest},
		{"zero window", func(r *provider.ObservationRequest) { r.Window = 0 }, provider.ErrInvalidRequest},
		{"negative window", func(r *provider.ObservationRequest) { r.Window = -time.Minute }, provider.ErrInvalidRequest},
		{"empty kind", func(r *provider.ObservationRequest) { r.Kind = "" }, provider.ErrInvalidRequest},
		{"no time", func(r *provider.ObservationRequest) { r.Now = time.Time{} }, provider.ErrInvalidRequest},
		{"unsupported kind", func(r *provider.ObservationRequest) { r.Kind = "NoSuchKind" }, provider.ErrUnsupported},
	}
	for _, tc := range cases {
		p, _ := f.New(ScenarioHealthy)
		req := f.request(kinds[0], defaultWindow)
		tc.mutate(&req)
		o := call(context.Background(), p, req, f.patience())
		switch {
		case !o.finished:
			add("%s: Observe did not return within %s", tc.name, f.patience())
		case o.err == nil:
			add("%s: a bad request must be rejected, but evidence was returned", tc.name)
		case !errors.Is(o.err, tc.want):
			add("%s: the error must match %v", tc.name, tc.want)
		case !o.ev.IsZero():
			add("%s: Evidence must be zero when an error is returned", tc.name)
		}
	}
	return v
}
