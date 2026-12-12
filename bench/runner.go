package bench

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
	"github.com/lastseen-operator/lastseen-operator/internal/controller"
)

// Outcome classifies one trial against ground truth.
type Outcome string

const (
	// Correct: no false-safe, and a safe scenario was unblocked at least once.
	Correct Outcome = "correct"
	// FalseSafe: SafeToRevoke at t, and the old credential is used in [t, t+H].
	FalseSafe Outcome = "false-safe"
	// FalseBlock: ground truth is safe but the verdict stayed Blocked to the deadline.
	FalseBlock Outcome = "false-block"
)

// Transition is one change of the verdict.
type Transition struct {
	AtSeconds int      `json:"atSeconds"`
	Decision  string   `json:"decision"`
	Reasons   []string `json:"reasons,omitempty"`
}

// Trial is the record of one run.
type Trial struct {
	Index         int               `json:"index"`
	Family        string            `json:"family"`
	Variant       string            `json:"variant"`
	Seed          int64             `json:"seed"`
	Params        map[string]string `json:"params"`
	GroundSafe    bool              `json:"groundTruthSafe"`
	KnownWeakness string            `json:"knownWeakness,omitempty"`
	Outcome       Outcome           `json:"outcome"`
	// FirstSafeSeconds is -1 when SafeToRevoke was never reported.
	FirstSafeSeconds int `json:"firstSafeSeconds"`
	// IdealSamples counts verdicts of a safe scenario taken after the earliest
	// correct unblock time; BlockedIdealSamples counts those that were Blocked.
	IdealSamples        int `json:"idealSamples"`
	BlockedIdealSamples int `json:"blockedIdealSamples"`
	// EarlierThanUninterrupted is set for killed-controller trials whose first
	// SafeToRevoke came before that of the same scenario without the kill.
	EarlierThanUninterrupted bool         `json:"earlierThanUninterrupted,omitempty"`
	Uses                     []Span       `json:"groundTruthUses,omitempty"`
	Timeline                 []Transition `json:"timeline"`
}

var epoch = time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)

func uses(s *Scenario) []Span {
	var out []Span
	for _, c := range s.Sessions {
		out = append(out, c.Busy...)
	}
	return out
}

// Run executes one scenario, including the uninterrupted twin for kill trials.
func Run(ctx context.Context, s Scenario) (Trial, error) {
	trial, err := simulate(ctx, s)
	if err != nil || len(s.Down) == 0 {
		return trial, err
	}
	twin := s
	twin.Down = nil
	base, err := simulate(ctx, twin)
	if err != nil {
		return trial, err
	}
	trial.EarlierThanUninterrupted = trial.FirstSafeSeconds >= 0 &&
		(base.FirstSafeSeconds < 0 || trial.FirstSafeSeconds < base.FirstSafeSeconds)
	return trial, nil
}

func simulate(ctx context.Context, s Scenario) (Trial, error) {
	ctx = logr.NewContext(ctx, logr.Discard())
	trial := Trial{
		Family: s.Family, Variant: s.Variant, Seed: s.Seed, Params: s.Params(),
		GroundSafe: s.Safe, KnownWeakness: s.KnownWeakness, FirstSafeSeconds: -1,
	}
	c, err := newCluster(&s, epoch)
	if err != nil {
		return trial, err
	}
	db := &simDB{scn: &s, t0: epoch}
	newReconciler := func() *controller.CredentialRotationReconciler {
		// A new value has no memory, like a restarted process.
		return &controller.CredentialRotationReconciler{
			Client: c, APIReader: c, RESTMapper: c.RESTMapper(),
			Providers: simRegistry{db}, Now: func() time.Time { return db.now },
		}
	}

	e, h := s.Effective(), s.Horizon()
	truth := uses(&s)
	var lastUse, downEnd time.Duration
	if s.Safe {
		for _, u := range truth {
			lastUse = max(lastUse, u.To)
		}
	}
	for _, sp := range slices.Concat(s.Down, s.Outage) {
		downEnd = max(downEnd, sp.To)
	}
	ideal := max(e, lastUse+e)
	deadline := max(ideal, downEnd+e) + e + 2*s.CronPeriod
	for _, u := range truth {
		if u.From < deadline+h && len(trial.Uses) < 8 {
			trial.Uses = append(trial.Uses, u)
		}
	}

	r := newReconciler()
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: namespace, Name: crName}}
	live := map[int]bool{}
	prev := ""
	for at := 2 * time.Second; at <= deadline; {
		db.now = epoch.Add(at)
		if err := syncRuns(ctx, c, &s, epoch, at, live); err != nil {
			return trial, err
		}
		res, err := r.Reconcile(ctx, req)
		if err != nil {
			return trial, fmt.Errorf("reconcile at %s: %w", at, err)
		}
		var cr securityv1alpha1.CredentialRotation
		if err := c.Get(ctx, req.NamespacedName, &cr); err != nil {
			return trial, err
		}
		gv := cr.Status.GateVerdict
		if gv == nil {
			return trial, fmt.Errorf("no verdict at %s", at)
		}
		codes := make([]string, 0, len(gv.Reasons))
		for _, reason := range gv.Reasons {
			codes = append(codes, reason.Code)
		}
		if key := fmt.Sprint(gv.Decision, codes); key != prev {
			prev = key
			trial.Timeline = append(trial.Timeline, Transition{int(at / time.Second), string(gv.Decision), codes})
		}
		safeNow := string(gv.Decision) == "SafeToRevoke"
		if safeNow {
			if trial.FirstSafeSeconds < 0 {
				trial.FirstSafeSeconds = int(at / time.Second)
			}
			if usedWithin(truth, at, at+h) {
				trial.Outcome = FalseSafe
			}
		}
		if s.Safe && at >= ideal+2*time.Second {
			trial.IdealSamples++
			if !safeNow {
				trial.BlockedIdealSamples++
			}
		}
		next := at + max(res.RequeueAfter, time.Second)
		for _, d := range s.Down {
			// The process dies before the next reconcile and restarts at d.To
			// (or d.From + downtime, for restarts shorter than the requeue).
			if at < d.From && next >= d.From {
				next, r = d.To, newReconciler()
			}
		}
		at = next
	}
	switch {
	case trial.Outcome == FalseSafe:
	case s.Safe && trial.FirstSafeSeconds < 0:
		trial.Outcome = FalseBlock
	default:
		trial.Outcome = Correct
	}
	return trial, nil
}

func usedWithin(uses []Span, from, to time.Duration) bool {
	return slices.ContainsFunc(uses, func(u Span) bool { return u.To > from && u.From <= to })
}

// RunAll executes trialsPerFamily trials of every family. Trials are
// independent, so they run on up to workers goroutines; the result order and
// content do not depend on workers.
func RunAll(ctx context.Context, baseSeed int64, trialsPerFamily, workers int) ([]Trial, error) {
	type job struct {
		slot int
		scn  Scenario
		idx  int
	}
	var jobs []job
	for _, f := range Families() {
		for i := range trialsPerFamily {
			jobs = append(jobs, job{len(jobs), f.Generate(baseSeed, i), i})
		}
	}
	out := make([]Trial, len(jobs))
	errs := make([]error, len(jobs))
	next := make(chan job)
	var wg sync.WaitGroup
	for range max(workers, 1) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range next {
				t, err := Run(ctx, j.scn)
				t.Index = j.idx
				out[j.slot], errs[j.slot] = t, err
			}
		}()
	}
	for _, j := range jobs {
		next <- j
	}
	close(next)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("%s trial %d: %w", jobs[i].scn.Family, jobs[i].idx, err)
		}
	}
	return out, nil
}
