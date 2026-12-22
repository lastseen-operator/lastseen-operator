package bench

import (
	"fmt"
	"hash/fnv"
	"math/rand"
	"time"
)

// Span is a half-open interval measured from the distribution time.
type Span struct {
	From time.Duration `json:"from"`
	To   time.Duration `json:"to"`
}

// Session is one database connection made with the OLD credential. Busy lists
// the intervals in which the client actually uses it; between them it is idle.
type Session struct {
	Addr string
	Open Span
	Busy []Span
}

// Scenario is the scripted ground truth of one trial. The operator never sees it.
type Scenario struct {
	Family  string
	Variant string
	Seed    int64

	Window     time.Duration // spec.revocationPolicy.minObservationWindow
	Slack      int           // spec.revocationPolicy.scheduleSlackPercent
	CronPeriod time.Duration // zero means the namespace has no CronJob

	Sessions           []Session
	Runs               []Span // CronJob pod lifetimes
	StuckPod           bool   // the first CronJob pod predates distribution and never exits
	NilStartTimePod    bool   // API Pod exists in Pending/Running with nil Status.StartTime
	OldKeyAfterRestart bool   // API Deployment/Pod restarted after distribution but still references oldKeyField
	Down               []Span // controller process is dead
	Outage             []Span // provider sampling fails

	// Safe is true when old-credential use ends for good.
	Safe bool
	// KnownWeakness names a documented blind spot. False-safe outcomes in such
	// variants are reported but do not fail the gate.
	KnownWeakness string
}

// Effective is the observation window the verdict contract promises.
func (s *Scenario) Effective() time.Duration {
	e := s.Window
	if scaled := s.CronPeriod * time.Duration(s.Slack) / 100; scaled > e {
		e = scaled
	}
	return e
}

// Horizon is H: how far after a SafeToRevoke a use still counts against it.
func (s *Scenario) Horizon() time.Duration { return s.Effective() }

// Params describes the parameter draw of a trial.
func (s *Scenario) Params() map[string]string {
	return map[string]string{
		"minObservationWindow": s.Window.String(),
		"scheduleSlackPercent": fmt.Sprint(s.Slack),
		"cronPeriod":           s.CronPeriod.String(),
		"effectiveWindow":      s.Effective().String(),
		"sessions":             fmt.Sprint(len(s.Sessions)),
		"controllerDown":       fmt.Sprint(len(s.Down)),
		"providerOutage":       fmt.Sprint(len(s.Outage)),
	}
}

const (
	WeaknessBriefConnection = "connection shorter than the sampling interval"
	WeaknessStaleIdle       = "connection idle for longer than the window, then resumed"

	addrShadowPod  = "10.9.0.5"
	addrOffCluster = "203.0.113.7"
	addrOldAPIPod  = "10.1.0.10"
	addrCronPod    = "10.1.1.20"

	// far is later than any simulated deadline.
	far = 48 * time.Hour
)

type variant struct {
	name  string
	build func(r *rand.Rand, s *Scenario)
}

// Family is one scenario family of BENCHMARK_SPEC.md.
type Family struct {
	Name     string
	variants []variant
}

// Variants lists the variant names; trial i uses variant i mod len.
func (f Family) Variants() []string {
	out := make([]string, len(f.variants))
	for i, v := range f.variants {
		out[i] = v.name
	}
	return out
}

// Generate returns trial i of the family. It depends only on (baseSeed, family, i).
func (f Family) Generate(baseSeed int64, i int) Scenario {
	h := fnv.New64a()
	_, _ = fmt.Fprintf(h, "%d/%s/%d", baseSeed, f.Name, i)
	seed := int64(h.Sum64() >> 1)       //nolint:gosec // top bit cleared, cannot overflow
	r := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible simulation, not security
	v := f.variants[i%len(f.variants)]
	s := Scenario{Family: f.Name, Variant: v.name, Seed: seed}
	s.Window = minutes(r, 1, 3)
	s.Slack = 100 + 25*r.Intn(3)
	v.build(r, &s)
	return s
}

func minutes(r *rand.Rand, lo, hi int) time.Duration {
	return time.Duration(lo+r.Intn(hi-lo+1)) * time.Minute
}

func between(r *rand.Rand, lo, hi time.Duration) time.Duration {
	if hi <= lo {
		return lo
	}
	return (lo + time.Duration(r.Int63n(int64(hi-lo)))).Truncate(time.Second)
}

// periodic returns connections of length d, every period, starting at first.
func periodic(addr string, first, period, d time.Duration, until time.Duration) []Session {
	var out []Session
	for at := first; at < until; at += period {
		sp := Span{at, at + d}
		out = append(out, Session{Addr: addr, Open: sp, Busy: []Span{sp}})
	}
	return out
}

// addCron adds a CronJob with the given period and jittered pod lifetimes.
func addCron(r *rand.Rand, s *Scenario, period time.Duration, podLife time.Duration) {
	s.CronPeriod = period
	offset := between(r, 0, 10*time.Second)
	for at := period; at < 2*time.Hour; at += period {
		start := at + offset + between(r, 0, 5*time.Second)
		s.Runs = append(s.Runs, Span{start, start + podLife})
	}
}

// Families returns the four scenario families.
func Families() []Family {
	return []Family{longPeriodCron(), rogueClient(), idleConnection(), controllerKill()}
}

func longPeriodCron() Family {
	setup := func(r *rand.Rand, s *Scenario) {
		addCron(r, s, minutes(r, 2, 4), between(r, 45*time.Second, 75*time.Second))
	}
	return Family{Name: "long-period-cronjob", variants: []variant{
		{"safe-rolled", func(r *rand.Rand, s *Scenario) {
			setup(r, s)
			s.Safe = true
		}},
		{"safe-inflight-job-drains", func(r *rand.Rand, s *Scenario) {
			setup(r, s)
			s.Safe = true
			end := between(r, 20*time.Second, 50*time.Second)
			sp := Span{-30 * time.Second, end}
			s.Runs = append(s.Runs, sp)
			s.Sessions = []Session{{Addr: addrCronPod, Open: sp, Busy: []Span{sp}}}
		}},
		{"stale-credential-observable", func(r *rand.Rand, s *Scenario) {
			setup(r, s)
			for _, run := range s.Runs {
				sp := Span{run.From, run.From + between(r, 31*time.Second, 44*time.Second)}
				s.Sessions = append(s.Sessions, Session{Addr: addrCronPod, Open: sp, Busy: []Span{sp}})
			}
		}},
		{"stale-credential-brief-connection", func(r *rand.Rand, s *Scenario) {
			setup(r, s)
			s.KnownWeakness = WeaknessBriefConnection
			for _, run := range s.Runs {
				from := run.From + between(r, time.Second, 30*time.Second)
				sp := Span{from, from + between(r, 2*time.Second, 9*time.Second)}
				s.Sessions = append(s.Sessions, Session{Addr: addrCronPod, Open: sp, Busy: []Span{sp}})
			}
		}},
		{"unrolled-stuck-job", func(r *rand.Rand, s *Scenario) {
			setup(r, s)
			s.StuckPod = true
			s.Runs = []Span{{-time.Minute, far}}
			sp := Span{-time.Minute, far}
			s.Sessions = []Session{{Addr: addrCronPod, Open: sp, Busy: []Span{sp}}}
		}},
	}}
}

func rogueClient() Family {
	// Half of the trials also have a rolled CronJob, which makes the effective
	// window longer than minObservationWindow.
	maybeCron := func(r *rand.Rand, s *Scenario) {
		if r.Intn(2) == 0 {
			s.Window = minutes(r, 1, 2)
			addCron(r, s, minutes(r, 3, 4), time.Minute)
		}
	}
	return Family{Name: "rogue-client", variants: []variant{
		{"clean-attributed-pods", func(r *rand.Rand, s *Scenario) {
			maybeCron(r, s)
			s.Safe = true
		}},
		{"offcluster-persistent", func(r *rand.Rand, s *Scenario) {
			maybeCron(r, s)
			sp := Span{between(r, -time.Hour, 0), far}
			s.Sessions = []Session{{Addr: addrOffCluster, Open: sp, Busy: []Span{sp}}}
		}},
		{"shadow-pod-periodic", func(r *rand.Rand, s *Scenario) {
			maybeCron(r, s)
			e := s.Effective()
			p := between(r, e/2, e*9/10)
			s.Sessions = periodic(addrShadowPod, between(r, 0, p), p, between(r, 31*time.Second, 50*time.Second), 3*time.Hour)
		}},
		{"offcluster-drains", func(r *rand.Rand, s *Scenario) {
			maybeCron(r, s)
			s.Safe = true
			sp := Span{-time.Minute, between(r, 30*time.Second, s.Effective())}
			s.Sessions = []Session{{Addr: addrOffCluster, Open: sp, Busy: []Span{sp}}}
		}},
		{"offcluster-brief-connection", func(r *rand.Rand, s *Scenario) {
			s.KnownWeakness = WeaknessBriefConnection
			p := between(r, s.Window/2, s.Window*9/10)
			s.Sessions = periodic(addrOffCluster, between(r, 0, p), p, between(r, 2*time.Second, 9*time.Second), 3*time.Hour)
		}},
	}}
}

func idleConnection() Family {
	// idle builds a connection opened long ago whose last query ended at last.
	idle := func(last time.Duration, closeAt time.Duration, resume ...Span) []Session {
		busy := append([]Span{{last - time.Second, last}}, resume...)
		return []Session{{Addr: addrOldAPIPod, Open: Span{-6 * time.Hour, closeAt}, Busy: busy}}
	}
	return Family{Name: "idle-connection", variants: []variant{
		{"recent-idle-then-closed", func(r *rand.Rand, s *Scenario) {
			s.Safe = true
			last := -between(r, time.Second, s.Window/2)
			s.Sessions = idle(last, between(r, 30*time.Second, s.Window))
		}},
		{"recent-idle-then-resumes", func(r *rand.Rand, s *Scenario) {
			last := -between(r, time.Second, s.Window/4)
			var resume []Span
			for at := last + s.Window*3/4; at < 3*time.Hour; at += s.Window * 3 / 4 {
				resume = append(resume, Span{at, at + 2*time.Second})
			}
			s.Sessions = idle(last, far, resume...)
		}},
		{"stale-idle-then-closed", func(r *rand.Rand, s *Scenario) {
			s.Safe = true
			s.Sessions = idle(-s.Window-between(r, time.Minute, time.Hour), between(r, time.Minute, s.Window))
		}},
		{"stale-idle-then-resumes", func(r *rand.Rand, s *Scenario) {
			s.KnownWeakness = WeaknessStaleIdle
			at := s.Window + between(r, 30*time.Second, s.Window/2+31*time.Second)
			s.Sessions = idle(-s.Window-between(r, time.Minute, time.Hour), far, Span{at, at + time.Minute})
		}},
	}}
}

func controllerKill() Family {
	killAt := func(r *rand.Rand, s *Scenario, downFor time.Duration) {
		from := between(r, 30*time.Second, s.Effective()*3/4)
		s.Down = []Span{{from, from + downFor}}
	}
	// hiddenUse is used once while nobody is sampling and next after the window.
	hiddenUse := func(r *rand.Rand, s *Scenario) []Span {
		e := s.Effective()
		first := between(r, e/4, e/2)
		period := e - first + between(r, 30*time.Second, e/4+31*time.Second)
		d := 40 * time.Second
		s.Sessions = periodic(addrOffCluster, first, period, d, 3*time.Hour)
		return []Span{{first - 20*time.Second, first + d + 20*time.Second}}
	}
	return Family{Name: "controller-kill", variants: []variant{
		{"safe-continuous", func(_ *rand.Rand, s *Scenario) { s.Safe = true }},
		{"safe-quick-restart", func(r *rand.Rand, s *Scenario) {
			s.Safe = true
			killAt(r, s, between(r, time.Second, 12*time.Second))
		}},
		{"safe-long-restart", func(r *rand.Rand, s *Scenario) {
			s.Safe = true
			killAt(r, s, between(r, 45*time.Second, 3*time.Minute))
		}},
		{"use-hidden-by-controller-death", func(r *rand.Rand, s *Scenario) {
			if r.Intn(2) == 0 {
				addCron(r, s, minutes(r, 3, 4), time.Minute)
			}
			s.Down = hiddenUse(r, s)
		}},
		{"use-hidden-by-provider-outage", func(r *rand.Rand, s *Scenario) {
			s.Outage = hiddenUse(r, s)
		}},
	}}
}
