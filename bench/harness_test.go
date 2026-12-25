package bench

import (
	"context"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

const testSeed = 20261211

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s = %.6f, want %.6f (±%g)", name, got, want, tol)
	}
}

func TestRuleOfThreeAndExactBound(t *testing.T) {
	near(t, "3/30", RuleOfThree(30), 0.10, 1e-12)
	near(t, "3/300", RuleOfThree(300), 0.01, 1e-12)
	// k = 0: the exact bound is 1 - 0.05^(1/n), always a little below 3/n.
	for _, n := range []int{5, 30, 120, 300} {
		exact := UpperBound95(0, n)
		near(t, "exact k=0", exact, 1-math.Pow(0.05, 1/float64(n)), 1e-12)
		if exact >= RuleOfThree(n) {
			t.Errorf("n=%d: exact bound %.4f should be below 3/n %.4f", n, exact, RuleOfThree(n))
		}
	}
	near(t, "n=30 k=0", UpperBound95(0, 30), 0.0950, 5e-4)
	// Clopper-Pearson one-sided 95% upper bounds for k > 0.
	near(t, "n=30 k=1", UpperBound95(1, 30), 0.1486, 1e-3)
	near(t, "n=20 k=2", UpperBound95(2, 20), 0.2826, 1e-3)
	near(t, "k=n", UpperBound95(5, 5), 1, 0)
	near(t, "n=0", UpperBound95(0, 0), 1, 0)
	// The bound grows with k and shrinks with n.
	if UpperBound95(2, 30) <= UpperBound95(1, 30) || UpperBound95(1, 300) >= UpperBound95(1, 30) {
		t.Error("upper bound is not monotone in k and n")
	}
}

func TestSummaryNeverClaimsZeroRisk(t *testing.T) {
	s := Summarize("x", make([]Trial, 30))
	if s.FalseSafeUpper95 <= 0.09 || s.RuleOfThree != 0.1 {
		t.Errorf("k=0, n=30: upper=%.4f rule=%.4f, want about 9.5%% and 10%%", s.FalseSafeUpper95, s.RuleOfThree)
	}
	s = Summarize("x", []Trial{{Outcome: FalseSafe}, {}, {}})
	if s.RuleOfThree != 0 {
		t.Error("the rule of three must not be reported when k > 0")
	}
}

func TestFalseBlockAccounting(t *testing.T) {
	trials := []Trial{
		{GroundSafe: true, Outcome: FalseBlock},
		{GroundSafe: true, Outcome: Correct, IdealSamples: 10, BlockedIdealSamples: 4},
		{GroundSafe: false, Outcome: Correct},
		{GroundSafe: false, Outcome: FalseSafe, KnownWeakness: "x"},
	}
	s := Summarize("g", trials)
	if s.SafeN != 2 || s.FalseBlock != 1 || s.FalseBlockRate != 0.5 {
		t.Errorf("false-block: safeN=%d k=%d rate=%.2f, want 2, 1, 0.5", s.SafeN, s.FalseBlock, s.FalseBlockRate)
	}
	if s.IdealSamples != 10 || s.BlockedIdealSamples != 4 {
		t.Errorf("samples = %d/%d, want 4/10", s.BlockedIdealSamples, s.IdealSamples)
	}
	if s.FalseSafe != 1 || s.UnexpectedFalseSafe != 0 {
		t.Errorf("false-safe = %d unexpected %d, want 1 and 0", s.FalseSafe, s.UnexpectedFalseSafe)
	}
}

func TestSeedReplayIsDeterministic(t *testing.T) {
	for _, f := range Families() {
		a, b := f.Generate(testSeed, 7), f.Generate(testSeed, 7)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("%s: the same seed produced different scenarios", f.Name)
		}
		if f.Generate(testSeed, 8).Seed == a.Seed || f.Generate(testSeed+1, 7).Seed == a.Seed {
			t.Errorf("%s: different indexes or base seeds must give different seeds", f.Name)
		}
		x, err := Run(context.Background(), a)
		if err != nil {
			t.Fatal(err)
		}
		y, err := Run(context.Background(), b)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(x, y) {
			t.Errorf("%s: replaying seed %d gave a different trial record", f.Name, a.Seed)
		}
	}
}

func TestEveryFamilyVariesItsParameters(t *testing.T) {
	for _, f := range Families() {
		seen := map[int64]bool{}
		for i := range 30 {
			seen[f.Generate(testSeed, i).Seed] = true
		}
		if len(seen) != 30 || len(f.Variants()) < 4 {
			t.Errorf("%s: %d distinct seeds, %d variants", f.Name, len(seen), len(f.Variants()))
		}
	}
}

func TestSmokeRunHasNoUnexpectedFalseSafe(t *testing.T) {
	trials, err := RunAll(context.Background(), testSeed, 5, 2)
	if err != nil {
		t.Fatal(err)
	}
	rep := NewReport(Metadata{}, trials)
	if v := rep.Violations(); len(v) != 0 {
		t.Fatalf("safety invariants broken: %v", v)
	}
	if rep.Overall.N != 20 || rep.InModel.UnexpectedFalseSafe != 0 {
		t.Errorf("n=%d unexpected=%d", rep.Overall.N, rep.InModel.UnexpectedFalseSafe)
	}
}

// The documented brief-connection weakness must stay reproducible, while
// stale-idle-then-resumes must now produce Correct (v0.3 invariant).
func TestKnownWeaknessStillReproduces(t *testing.T) {
	fBrief := Families()[1] // rogue-client
	briefIdx := -1
	for i, v := range fBrief.Variants() {
		if v == "offcluster-brief-connection" {
			briefIdx = i
		}
	}
	reproduced := false
	nVars := len(fBrief.Variants())
	for step := 0; step < 10; step++ {
		trial, err := Run(context.Background(), fBrief.Generate(testSeed, briefIdx+step*nVars))
		if err != nil {
			t.Fatal(err)
		}
		if trial.Outcome == FalseSafe && trial.KnownWeakness != "" {
			reproduced = true
			break
		}
	}
	if !reproduced {
		t.Errorf("expected offcluster-brief-connection to reproduce a labelled false-safe within 10 trials")
	}

	fIdle := Families()[2] // idle-connection
	idleIdx := -1
	for i, v := range fIdle.Variants() {
		if v == "stale-idle-then-resumes" {
			idleIdx = i
		}
	}
	idleTrial, err := Run(context.Background(), fIdle.Generate(testSeed, idleIdx))
	if err != nil {
		t.Fatal(err)
	}
	if idleTrial.Outcome != Correct {
		t.Errorf("stale-idle-then-resumes: got outcome %s, want Correct", idleTrial.Outcome)
	}
}

func TestRestartNeverShortensTheVerdict(t *testing.T) {
	f := Families()[3] // controller-kill
	for i := range 15 {
		trial, err := Run(context.Background(), f.Generate(testSeed, i))
		if err != nil {
			t.Fatal(err)
		}
		if trial.EarlierThanUninterrupted {
			t.Errorf("trial %d (%s) seed %d: restart gave an earlier SafeToRevoke", i, trial.Variant, trial.Seed)
		}
	}
}

func TestMarkdownIsDocsTestSafe(t *testing.T) {
	trials, err := RunAll(context.Background(), testSeed, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	md := NewReport(CollectMetadata(), trials).Markdown()
	for _, fence := range []string{"```yaml", "```yml", "```json"} {
		if strings.Contains(md, fence) {
			t.Errorf("RESULTS.md must not contain an untagged %s fence", fence)
		}
	}
}

// Each of these variants found a real false-safe hole before it was fixed
// (see bench/README.md). They must stay closed.
func TestFixedHolesStayClosed(t *testing.T) {
	holes := []struct{ family, variant string }{
		{"controller-kill", "use-hidden-by-provider-outage"},
		{"idle-connection", "recent-idle-then-resumes"},
		{"rogue-client", "shadow-pod-periodic"},
	}
	for _, h := range holes {
		for _, f := range Families() {
			if f.Name != h.family {
				continue
			}
			n := 0
			for i := 0; n < 10; i++ {
				s := f.Generate(testSeed, i)
				if s.Variant != h.variant {
					continue
				}
				n++
				trial, err := Run(context.Background(), s)
				if err != nil {
					t.Fatal(err)
				}
				if trial.Outcome == FalseSafe {
					t.Errorf("%s/%s seed %d is false-safe again", h.family, h.variant, s.Seed)
				}
			}
		}
	}
}

func TestP0RegressionInvariantsStayBlocked(t *testing.T) {
	cases := []struct {
		name string
		scen Scenario
	}{
		{
			name: "nil Pod StartTime fails closed",
			scen: Scenario{
				Family:          "p0-regression",
				Variant:         "nil-pod-starttime",
				Seed:            101,
				Window:          2 * time.Minute,
				Slack:           150,
				NilStartTimePod: true,
			},
		},
		{
			name: "restarted Pod still referencing OldKeyField stays blocked",
			scen: Scenario{
				Family:             "p0-regression",
				Variant:            "old-key-after-restart",
				Seed:               102,
				Window:             2 * time.Minute,
				Slack:              150,
				OldKeyAfterRestart: true,
			},
		},
		{
			name: "single initial DB snapshot before window elapses never says SafeToRevoke",
			scen: Scenario{
				Family:  "p0-regression",
				Variant: "single-snapshot-insufficient-window",
				Seed:    103,
				Window:  10 * time.Minute,
				Slack:   150,
				Down:    []Span{{From: 5 * time.Second, To: 24 * time.Hour}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			trial, err := Run(context.Background(), tc.scen)
			if err != nil {
				t.Fatal(err)
			}
			if trial.Outcome == FalseSafe || (trial.FirstSafeSeconds >= 0 && trial.FirstSafeSeconds < 87000) {
				t.Fatalf("expected Blocked before full continuous post-recovery window (87000s), got outcome=%s firstSafeSeconds=%d timeline=%+v",
					trial.Outcome, trial.FirstSafeSeconds, trial.Timeline)
			}
		})
	}
}
