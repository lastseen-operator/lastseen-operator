package verdict

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	t0     = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	hashRe = regexp.MustCompile(`^[a-f0-9]{64}$`)
	ipRe   = regexp.MustCompile(`\b\d{1,3}(\.\d{1,3}){3}\b`)
)

// highInput is the proven-valid baseline that yields SafeToRevoke at High.
func highInput() Input {
	rolled := t0.Add(-48 * time.Hour)
	return Input{
		Now:                    t0,
		RolledAt:               &rolled,
		MinObservationWindow:   24 * time.Hour,
		ProviderConfigured:     true,
		ProviderPreflightOK:    true,
		SampleCoverageComplete: true,
		Consumers: []Consumer{
			{Kind: "Deployment", Namespace: "app", Name: "api", Edge: EdgeObserved, Rolled: true},
		},
	}
}

func setRolledAgo(in *Input, d time.Duration) {
	t := in.Now.Add(-d)
	in.RolledAt = &t
}

func codesOf(v Verdict) []Code {
	out := make([]Code, 0, len(v.Reasons))
	for _, r := range v.Reasons {
		out = append(out, r.Code)
	}
	return out
}

func sameCodes(a, b []Code) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] { //nolint:gosec // len(a) == len(b) checked above
			return false
		}
	}
	return true
}

func sameMissing(a, b []MissingEvidence) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] { //nolint:gosec // len(a) == len(b) checked above
			return false
		}
	}
	return true
}

func evidenceContains(v Verdict, s string) bool {
	for _, r := range v.Reasons {
		if strings.Contains(r.Evidence, s) {
			return true
		}
	}
	return false
}

// checkInvariants holds for every verdict Evaluate returns.
func checkInvariants(t *testing.T, name string, v Verdict) {
	t.Helper()
	if v.SchemaVersion != SchemaVersion {
		t.Errorf("%s: schema version %q, want %q", name, v.SchemaVersion, SchemaVersion)
	}
	if v.Decision == DecisionSafeToRevoke {
		if v.Confidence != ConfidenceHigh || len(v.Reasons) != 0 || len(v.MissingEvidence) != 0 {
			t.Errorf("%s: SafeToRevoke requires High, no reasons, no missing evidence; got %s, %v, %v",
				name, v.Confidence, codesOf(v), v.MissingEvidence)
		}
	} else if v.Decision != DecisionBlocked {
		t.Errorf("%s: unknown decision %q", name, v.Decision)
	}
	if v.Confidence != ConfidenceHigh && v.Decision != DecisionBlocked {
		t.Errorf("%s: confidence %s must be Blocked", name, v.Confidence)
	}
	if len(v.Reasons) > 0 && (v.Decision != DecisionBlocked || v.Confidence == ConfidenceHigh) {
		t.Errorf("%s: a verdict with reasons must be Blocked and below High", name)
	}
	if !hashRe.MatchString(v.VerdictHash) {
		t.Errorf("%s: verdict hash %q is not 64 lowercase hex characters", name, v.VerdictHash)
	}
	prev := 0
	for _, r := range v.Reasons {
		p := lookup(r.Code).Precedence
		if p == 0 || p <= prev {
			t.Errorf("%s: reasons are not in strict precedence order: %v", name, codesOf(v))
		}
		prev = p
		if r.Evidence == "" || strings.Contains(r.Evidence, "<") || strings.Contains(r.Evidence, "{{") {
			t.Errorf("%s: reason %s has empty or unfilled evidence %q", name, r.Code, r.Evidence)
		}
	}
}

func TestReasonCodeCatalog(t *testing.T) {
	want := []Code{
		"LS-OLD-CREDENTIAL-ACTIVE", "LS-POOLED-SESSION-ACTIVE", "LS-UNATTRIBUTED-CLIENT", "LS-AMBIGUOUS-ATTRIBUTION",
		"LS-OLD-KEY-REFERENCED", "LS-DUAL-KEY-REFERENCE",
		"LS-CONSUMER-UNROLLED", "LS-CONSUMER-INFERRED-UNVERIFIED",
		"LS-KEY-USAGE-UNOBSERVABLE",
		"LS-EXTERNALLY-MANAGED", "LS-EVIDENCE-UNAVAILABLE", "LS-WINDOW-NOT-ELAPSED",
	}
	got := AllReasonCodes()
	if len(got) != len(want) {
		t.Fatalf("got %d reason codes, want %d", len(got), len(want))
	}
	for i, c := range got {
		if c.Code != want[i] || c.Precedence != i+1 {
			t.Errorf("position %d: got %s precedence %d, want %s precedence %d", i, c.Code, c.Precedence, want[i], i+1)
		}
		if c.Summary == "" || c.EvidenceTemplate == "" || c.NextStep == "" {
			t.Errorf("%s: Summary, EvidenceTemplate and NextStep must all be set", c.Code)
		}
	}
	wantME := []MissingEvidence{
		"PROVIDER_UNREACHABLE", "SAMPLER_PRIVILEGE_MISSING", "SAMPLING_GAP", "INSUFFICIENT_SAMPLES",
		"UNSUPPORTED_ROTATION_MODE", "CONSUMER_SCAN_TRUNCATED", "CONSUMER_SCAN_FAILED",
	}
	gotME := AllMissingEvidence()
	if len(gotME) != len(wantME) {
		t.Fatalf("got %d missing-evidence tokens, want %d", len(gotME), len(wantME))
	}
	for i, m := range gotME {
		if m.ID != wantME[i] || m.Summary == "" {
			t.Errorf("position %d: got %s, want %s with a summary", i, m.ID, wantME[i])
		}
	}
}

// Fixed text is printed by the CLI, so it must never contain the forbidden word (C9).
func TestFixedTextAvoidsForbiddenWord(t *testing.T) {
	var texts []string
	for _, c := range AllReasonCodes() {
		texts = append(texts, c.Summary, c.EvidenceTemplate, c.NextStep)
	}
	for _, m := range AllMissingEvidence() {
		texts = append(texts, m.Summary)
	}
	texts = append(texts, DefaultBlindSpots...)
	texts = append(texts, causeNoClock, causeNegativeCount, causeBadSlack, causeBadWindow, causeBadSchedule, causeNoProvider)
	for _, s := range texts {
		if strings.Contains(strings.ToLower(s), "safe") {
			t.Errorf("fixed text contains the forbidden word: %q", s)
		}
	}
}

func TestHighBaseline(t *testing.T) {
	in := highInput()
	v := Evaluate(in)
	checkInvariants(t, "baseline", v)
	if v.Decision != DecisionSafeToRevoke || v.Confidence != ConfidenceHigh || len(v.Reasons) != 0 {
		t.Fatalf("baseline: got %s/%s reasons=%v, want SafeToRevoke/High with none", v.Decision, v.Confidence, codesOf(v))
	}
	want := in.RolledAt.Add(24 * time.Hour)
	if v.EligibleAt == nil || !v.EligibleAt.Equal(want) {
		t.Errorf("EligibleAt = %v, want %v", v.EligibleAt, want)
	}
	if !v.EvaluatedAt.Equal(t0) {
		t.Errorf("EvaluatedAt = %v, want %v", v.EvaluatedAt, t0)
	}
}

type faultCase struct {
	name    string
	mutate  func(*Input)
	codes   []Code
	conf    Confidence
	missing []MissingEvidence
	has     string
}

var faultCases = []faultCase{
	{"active old session", func(in *Input) { in.ActiveOldSessions = 2 }, []Code{CodeOldCredentialActive}, ConfidenceLow, nil, "2 active"},
	{"unattributed client", func(in *Input) { in.UnattributedSessions = 1 }, []Code{CodeUnattributedClient}, ConfidenceLow, nil, "1 session"},
	{"ambiguous attribution", func(in *Input) { in.AmbiguousSessions = 1 }, []Code{CodeAmbiguousAttribution}, ConfidenceLow, nil, "1 session"},
	{"consumer unrolled", func(in *Input) { in.Consumers[0].Rolled = false }, []Code{CodeConsumerUnrolled}, ConfidenceLow, nil, "Deployment app/api"},
	{"consumer inferred", func(in *Input) { in.Consumers[0].Edge = EdgeInferred }, []Code{CodeConsumerInferredUnverified}, ConfidenceMedium, nil, "Deployment app/api"},
	{"unknown edge counts as inferred", func(in *Input) { in.Consumers[0].Edge = "guess" }, []Code{CodeConsumerInferredUnverified}, ConfidenceMedium, nil, "Deployment app/api"},
	{"externally managed", func(in *Input) { in.ExternallyManaged = true }, []Code{CodeExternallyManaged}, ConfidenceMedium, nil, "managed outside"},
	{"window not elapsed", func(in *Input) { setRolledAgo(in, time.Hour) }, []Code{CodeWindowNotElapsed}, ConfidenceMedium, nil, "it ends at"},
	{"rolledAt nil", func(in *Input) { in.RolledAt = nil }, []Code{CodeWindowNotElapsed}, ConfidenceMedium, nil, "not recorded"},
	{"now is zero", func(in *Input) { in.Now = time.Time{} }, []Code{CodeEvidenceUnavailable}, ConfidenceLow, nil, "evaluation time"},
	{"negative active sessions", func(in *Input) { in.ActiveOldSessions = -1 }, []Code{CodeEvidenceUnavailable}, ConfidenceLow, nil, "negative"},
	{"negative unattributed sessions", func(in *Input) { in.UnattributedSessions = -1 }, []Code{CodeEvidenceUnavailable}, ConfidenceLow, nil, "negative"},
	{"negative ambiguous sessions", func(in *Input) { in.AmbiguousSessions = -1 }, []Code{CodeEvidenceUnavailable}, ConfidenceLow, nil, "negative"},
	{"slack 50 is too low", func(in *Input) { in.ScheduleSlackPercent = 50 }, []Code{CodeEvidenceUnavailable}, ConfidenceLow, nil, "slack percent"},
	{"slack 501 is too high", func(in *Input) { in.ScheduleSlackPercent = 501 }, []Code{CodeEvidenceUnavailable}, ConfidenceLow, nil, "slack percent"},
	{"window zero", func(in *Input) { in.MinObservationWindow = 0 }, []Code{CodeEvidenceUnavailable}, ConfidenceLow, nil, "greater than zero"},
	{"window negative", func(in *Input) { in.MinObservationWindow = -time.Hour }, []Code{CodeEvidenceUnavailable}, ConfidenceLow, nil, "greater than zero"},
	{"scan error", func(in *Input) { in.ScanErr = true }, []Code{CodeEvidenceUnavailable}, ConfidenceLow, []MissingEvidence{ConsumerScanFailed}, "Scanning the cluster"},
	{"consumers truncated", func(in *Input) { in.ConsumersTruncated = true }, []Code{CodeEvidenceUnavailable}, ConfidenceMedium, []MissingEvidence{ConsumerScanTruncated}, "cut short"},
	{"provider error", func(in *Input) { in.ProviderErr = true }, []Code{CodeEvidenceUnavailable}, ConfidenceLow, []MissingEvidence{ProviderUnreachable}, "could not be reached"},
	{"preflight failed", func(in *Input) { in.ProviderPreflightOK = false }, []Code{CodeEvidenceUnavailable}, ConfidenceLow, []MissingEvidence{SamplerPrivilegeMissing}, "pg_read_all_stats"},
	{"unsupported mode", func(in *Input) { in.UnsupportedMode = true }, []Code{CodeEvidenceUnavailable}, ConfidenceLow, []MissingEvidence{UnsupportedRotationMode}, "not supported"},
	{"coverage incomplete", func(in *Input) { in.SampleCoverageComplete = false }, []Code{CodeEvidenceUnavailable}, ConfidenceMedium, []MissingEvidence{InsufficientSamples}, "did not cover"},
	{"sampling gap", func(in *Input) { in.SamplingGapDetected = true }, []Code{CodeEvidenceUnavailable}, ConfidenceMedium, []MissingEvidence{SamplingGap}, "allowed gap"},
	{"invalid cron schedule", func(in *Input) {
		in.Consumers[0].Kind = "CronJob"
		in.Consumers[0].Schedule = "not-a-cron"
	}, []Code{CodeEvidenceUnavailable}, ConfidenceLow, nil, "could not be parsed"},
	{"no provider configured", func(in *Input) { in.ProviderConfigured = false }, []Code{CodeEvidenceUnavailable}, ConfidenceLow, nil, "No database provider"},
}

func TestSingleFault(t *testing.T) {
	for _, tc := range faultCases {
		t.Run(tc.name, func(t *testing.T) {
			in := highInput()
			tc.mutate(&in)
			v := Evaluate(in)
			checkInvariants(t, tc.name, v)
			if v.Decision != DecisionBlocked {
				t.Errorf("decision = %s, want Blocked", v.Decision)
			}
			if v.Confidence != tc.conf {
				t.Errorf("confidence = %s, want %s", v.Confidence, tc.conf)
			}
			if !sameCodes(codesOf(v), tc.codes) {
				t.Errorf("codes = %v, want %v", codesOf(v), tc.codes)
			}
			if !sameMissing(v.MissingEvidence, tc.missing) {
				t.Errorf("missing evidence = %v, want %v", v.MissingEvidence, tc.missing)
			}
			if !evidenceContains(v, tc.has) {
				t.Errorf("no evidence text contains %q: %+v", tc.has, v.Reasons)
			}
		})
	}
}

func TestAllCodesInPrecedenceOrder(t *testing.T) {
	in := highInput()
	in.ActiveOldSessions = 1
	in.PooledSessions = 1
	in.UnattributedSessions = 1
	in.AmbiguousSessions = 1
	in.KeyMappingConfigured = true
	in.Consumers[0].ReferencesOldKey = true
	in.Consumers[0].ReferencesNewKey = true
	in.Consumers[0].UnobservableKeyUsage = true
	in.Consumers[0].Rolled = false
	in.Consumers[0].Edge = EdgeInferred
	in.ExternallyManaged = true
	in.ScanErr = true
	setRolledAgo(&in, time.Hour)
	v := Evaluate(in)
	checkInvariants(t, "all codes", v)
	var want []Code
	for _, c := range AllReasonCodes() {
		want = append(want, c.Code)
	}
	if !sameCodes(codesOf(v), want) {
		t.Fatalf("codes = %v, want all eight in order %v", codesOf(v), want)
	}
	if v.Decision != DecisionBlocked || v.Confidence != ConfidenceLow {
		t.Errorf("got %s/%s, want Blocked/Low", v.Decision, v.Confidence)
	}
}

func TestCronSlackWindow(t *testing.T) {
	const yearH = 365 * 24
	cases := []struct {
		name      string
		schedule  string
		slack     int
		window    time.Duration
		effective time.Duration
	}{
		{"weekly default slack 150", "0 0 * * 0", 0, 24 * time.Hour, 252 * time.Hour},
		{"weekly slack 100", "0 0 * * 0", 100, 24 * time.Hour, 168 * time.Hour},
		{"weekly slack 500", "0 0 * * 0", 500, 24 * time.Hour, 840 * time.Hour},
		{"weekly but long minimum window wins", "0 0 * * 0", 0, 1000 * time.Hour, 1000 * time.Hour},
		{"hourly, minimum window wins", "0 * * * *", 0, 24 * time.Hour, 24 * time.Hour},
		{"every minute at 500", "* * * * *", 500, 24 * time.Hour, 24 * time.Hour},
		{"yearly at 500 does not overflow", "0 0 1 1 *", 500, 24 * time.Hour, 5 * yearH * time.Hour},
		{"yearly default slack", "0 0 1 1 *", 0, 24 * time.Hour, yearH * 3 / 2 * time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mk := func(ago time.Duration) Input {
				in := highInput()
				in.MinObservationWindow = tc.window
				in.ScheduleSlackPercent = tc.slack
				in.Consumers[0].Kind = "CronJob"
				in.Consumers[0].Schedule = tc.schedule
				setRolledAgo(&in, ago)
				return in
			}
			// One hour short: blocked by the window, Medium.
			short := Evaluate(mk(tc.effective - time.Hour))
			checkInvariants(t, tc.name+" short", short)
			if short.Decision != DecisionBlocked || short.Confidence != ConfidenceMedium ||
				!sameCodes(codesOf(short), []Code{CodeWindowNotElapsed}) {
				t.Errorf("short: got %s/%s %v, want Blocked/Medium [WINDOW-NOT-ELAPSED]", short.Decision, short.Confidence, codesOf(short))
			}
			// Exactly at the boundary: eligible (the check is !Now.Before(eligibleAt)).
			in := mk(tc.effective)
			exact := Evaluate(in)
			checkInvariants(t, tc.name+" exact", exact)
			if exact.Decision != DecisionSafeToRevoke {
				t.Errorf("exact boundary: got %s %v, want SafeToRevoke", exact.Decision, codesOf(exact))
			}
			wantAt := in.RolledAt.Add(tc.effective)
			if exact.EligibleAt == nil || !exact.EligibleAt.Equal(wantAt) {
				t.Errorf("EligibleAt = %v, want %v", exact.EligibleAt, wantAt)
			}
		})
	}
}

func TestCronUsesLongestPeriodAcrossConsumers(t *testing.T) {
	in := highInput()
	in.Consumers = []Consumer{
		{Kind: "CronJob", Namespace: "app", Name: "hourly", Edge: EdgeObserved, Rolled: true, Schedule: "0 * * * *"},
		{Kind: "CronJob", Namespace: "app", Name: "weekly", Edge: EdgeObserved, Rolled: true, Schedule: "0 0 * * 0"},
	}
	v := Evaluate(in)
	want := in.RolledAt.Add(252 * time.Hour)
	if v.EligibleAt == nil || !v.EligibleAt.Equal(want) {
		t.Fatalf("EligibleAt = %v, want %v (weekly period x 150%%)", v.EligibleAt, want)
	}
}

func TestScaleDuration(t *testing.T) {
	year := 365 * 24 * time.Hour
	if got := scaleDuration(year, 500); got != 5*year || got <= 0 {
		t.Errorf("scaleDuration(year, 500) = %v, want %v", got, 5*year)
	}
	if got := scaleDuration(100*time.Hour, 150); got != 150*time.Hour {
		t.Errorf("scaleDuration(100h, 150) = %v, want 150h", got)
	}
	if got := scaleDuration(time.Hour, 100); got != time.Hour {
		t.Errorf("scaleDuration(1h, 100) = %v, want 1h", got)
	}
	if naive := year * 500; naive > 0 {
		t.Log("note: the naive multiplication did not overflow on this platform")
	}
}

func TestVerdictHash(t *testing.T) {
	t.Run("independent of consumer order", func(t *testing.T) {
		mk := func(names ...string) Input {
			in := highInput()
			in.Consumers = nil
			for _, n := range names {
				in.Consumers = append(in.Consumers, Consumer{Kind: "Deployment", Namespace: "app", Name: n, Edge: EdgeObserved})
			}
			return in
		}
		a := Evaluate(mk("a", "b", "c", "d"))
		b := Evaluate(mk("d", "c", "b", "a"))
		if a.VerdictHash != b.VerdictHash || !reflect.DeepEqual(a, b) {
			t.Errorf("verdict differs after reordering consumers:\n%+v\n%+v", a, b)
		}
	})

	in := highInput()
	in.ActiveOldSessions = 1
	base := Evaluate(in)
	if base.EligibleAt == nil {
		t.Fatal("test setup: base verdict needs EligibleAt")
	}

	t.Run("independent of clock and text", func(t *testing.T) {
		later := in
		later.Now = t0.Add(time.Minute)
		if got := Evaluate(later).VerdictHash; got != base.VerdictHash {
			t.Errorf("hash changed with Now only: %s vs %s", got, base.VerdictHash)
		}
		same := base
		same.Reasons = []Reason{{Code: CodeOldCredentialActive, Evidence: "different words"}}
		same.EvaluatedAt = t0.Add(time.Hour)
		same.BlindSpots = []string{"x"}
		if hashVerdict(same) != base.VerdictHash {
			t.Error("hash must not depend on evidence text, EvaluatedAt or blind spots")
		}
		zone := base
		z := base.EligibleAt.In(time.FixedZone("x", 5*3600+1800))
		zone.EligibleAt = &z
		if hashVerdict(zone) != base.VerdictHash {
			t.Error("hash must use UTC for EligibleAt")
		}
		rev := base
		rev.Reasons = []Reason{{Code: CodeUnattributedClient}, {Code: CodeOldCredentialActive}}
		rev2 := base
		rev2.Reasons = []Reason{{Code: CodeOldCredentialActive}, {Code: CodeUnattributedClient}}
		rev.MissingEvidence = []MissingEvidence{SamplingGap, ConsumerScanFailed}
		rev2.MissingEvidence = []MissingEvidence{ConsumerScanFailed, SamplingGap}
		if hashVerdict(rev) != hashVerdict(rev2) {
			t.Error("hash must sort reason codes and missing evidence")
		}
	})

	t.Run("sensitive to every hashed field", func(t *testing.T) {
		later := base.EligibleAt.Add(time.Second)
		variants := map[string]Verdict{}
		add := func(name string, mutate func(*Verdict)) {
			v := base
			v.Reasons = append([]Reason(nil), base.Reasons...)
			v.MissingEvidence = append([]MissingEvidence(nil), base.MissingEvidence...)
			mutate(&v)
			variants[name] = v
		}
		add("decision", func(v *Verdict) { v.Decision = DecisionSafeToRevoke })
		add("confidence", func(v *Verdict) { v.Confidence = ConfidenceMedium })
		add("extra code", func(v *Verdict) { v.Reasons = append(v.Reasons, Reason{Code: CodeWindowNotElapsed}) })
		add("other code", func(v *Verdict) { v.Reasons = []Reason{{Code: CodeUnattributedClient}} })
		add("missing evidence", func(v *Verdict) { v.MissingEvidence = []MissingEvidence{SamplingGap} })
		add("eligibleAt", func(v *Verdict) { v.EligibleAt = &later })
		add("eligibleAt nil", func(v *Verdict) { v.EligibleAt = nil })
		add("schema version", func(v *Verdict) { v.SchemaVersion = "v2" })
		seen := map[string]string{base.VerdictHash: "base"}
		for name, v := range variants {
			h := hashVerdict(v)
			if !hashRe.MatchString(h) {
				t.Errorf("%s: bad hash %q", name, h)
			}
			if other, dup := seen[h]; dup {
				t.Errorf("%s collides with %s", name, other)
			}
			seen[h] = name
		}
	})
}

func TestRenderTextCLIAvoidsForbiddenWord(t *testing.T) {
	var verdicts []Verdict
	verdicts = append(verdicts, Evaluate(highInput()))
	for _, tc := range faultCases {
		in := highInput()
		tc.mutate(&in)
		verdicts = append(verdicts, Evaluate(in))
	}
	// Workload names come from the cluster and may contain the word.
	hostile := highInput()
	hostile.Consumers = []Consumer{
		{Kind: "Deployment", Namespace: "safe-ns", Name: "UNSAFE-app", Edge: EdgeInferred, Rolled: false},
	}
	hv := Evaluate(hostile)
	verdicts = append(verdicts, hv, Verdict{Decision: DecisionBlocked}, Verdict{Decision: DecisionSafeToRevoke, Reasons: []Reason{{Code: CodeOldCredentialActive, Evidence: "x"}}})
	for i, v := range verdicts {
		out := RenderText(v, true)
		if strings.Contains(strings.ToLower(out), "safe") {
			t.Errorf("verdict %d: CLI output contains the forbidden word:\n%s", i, out)
		}
		if ipRe.MatchString(out) {
			t.Errorf("verdict %d: output contains an IP-like value", i)
		}
	}
	if out := RenderText(hv, false); !strings.Contains(out, "UNSAFE-app") {
		t.Error("non-CLI text should keep the workload name unchanged")
	}
}

func TestRenderTextUnblockedCLI(t *testing.T) {
	v := Evaluate(highInput())
	out := RenderText(v, true)
	for _, want := range []string{"Verdict: NoKnownConsumers", "No known consumers found.", "What was found", "What evidence is missing", "What to do next"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	for _, s := range DefaultBlindSpots {
		if !strings.Contains(out, s) {
			t.Errorf("missing blind spot %q", s)
		}
	}
	if strings.Contains(out, "Verdict: Blocked") {
		t.Error("unblocked output must not say Blocked")
	}
}

func TestRenderTextBlocked(t *testing.T) {
	in := highInput()
	in.ActiveOldSessions = 3
	in.ConsumersTruncated = true
	v := Evaluate(in)
	for _, cli := range []bool{true, false} {
		out := RenderText(v, cli)
		if !strings.Contains(out, "Verdict: Blocked") {
			t.Errorf("cli=%v: missing Verdict: Blocked", cli)
		}
		for _, r := range v.Reasons {
			info := lookup(r.Code)
			for _, want := range []string{string(r.Code), info.Summary, info.NextStep, r.Evidence} {
				if !strings.Contains(out, want) {
					t.Errorf("cli=%v: output is missing %q", cli, want)
				}
			}
		}
		for _, m := range v.MissingEvidence {
			if !strings.Contains(out, string(m)) {
				t.Errorf("cli=%v: output is missing evidence token %s", cli, m)
			}
		}
		for _, s := range DefaultBlindSpots {
			if !strings.Contains(out, s) {
				t.Errorf("cli=%v: missing blind spot %q", cli, s)
			}
		}
	}
	// A hand-built verdict whose decision and reasons disagree must read as blocked.
	odd := Verdict{Decision: DecisionSafeToRevoke, Reasons: []Reason{{Code: CodeOldCredentialActive, Evidence: "1 active session(s)"}}}
	if out := RenderText(odd, true); !strings.Contains(out, "Verdict: Blocked") {
		t.Error("inconsistent verdict must render as Blocked")
	}
}

func TestRenderTextNonCLIUnblocked(t *testing.T) {
	out := RenderText(Evaluate(highInput()), false)
	if !strings.Contains(out, "Verdict: SafeToRevoke") {
		t.Errorf("non-CLI unblocked text should name the decision:\n%s", out)
	}
}

func TestRenderMarkdown(t *testing.T) {
	in := highInput()
	in.UnattributedSessions = 2
	in.SamplingGapDetected = true
	v := Evaluate(in)
	a, b := RenderMarkdown(v), RenderMarkdown(v)
	if a != b {
		t.Error("RenderMarkdown is not deterministic")
	}
	for _, want := range []string{"# Lastseen verdict", "## What was found", "## What evidence is missing", "## What to do next", "## Blind spots",
		string(CodeUnattributedClient), string(SamplingGap), v.VerdictHash} {
		if !strings.Contains(a, want) {
			t.Errorf("markdown is missing %q", want)
		}
	}
	for _, s := range DefaultBlindSpots {
		if !strings.Contains(a, s) {
			t.Errorf("markdown is missing blind spot %q", s)
		}
	}
	if strings.Contains(a, "{{") || ipRe.MatchString(a) {
		t.Error("markdown contains a placeholder or an IP-like value")
	}
}

func TestRenderJSON(t *testing.T) {
	v := Evaluate(highInput())
	a, err := RenderJSON(v)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := RenderJSON(v)
	if string(a) != string(b) {
		t.Error("RenderJSON is not deterministic")
	}
	var env struct {
		SchemaVersion string `json:"schemaVersion"`
		Verdict       struct {
			Decision    string   `json:"decision"`
			Confidence  string   `json:"confidence"`
			Reasons     []any    `json:"reasons"`
			BlindSpots  []string `json:"blindSpots"`
			VerdictHash string   `json:"verdictHash"`
		} `json:"verdict"`
	}
	if err := json.Unmarshal(a, &env); err != nil {
		t.Fatalf("output is not valid JSON: %v", err)
	}
	if env.SchemaVersion != "lastseen.verdict/v1" {
		t.Errorf("schemaVersion = %q", env.SchemaVersion)
	}
	if env.Verdict.Decision != "SafeToRevoke" || env.Verdict.Confidence != "High" || env.Verdict.VerdictHash != v.VerdictHash {
		t.Errorf("unexpected verdict body: %+v", env.Verdict)
	}
	if !strings.Contains(string(a), `"reasons": []`) || !strings.Contains(string(a), `"missingEvidence": []`) {
		t.Errorf("empty lists must be [] and not null:\n%s", a)
	}
	if !strings.Contains(string(a), "\n  \"") {
		t.Error("output is not indented")
	}
	if ipRe.MatchString(string(a)) {
		t.Error("JSON contains an IP-like value")
	}
	// A zero-value verdict must still produce [] and not null.
	z, err := RenderJSON(Verdict{})
	if err != nil || strings.Contains(string(z), "null") {
		t.Errorf("zero verdict: err=%v output=%s", err, z)
	}
}

// ---- Monotonicity ----

func cloneInput(in Input) Input {
	out := in
	if in.RolledAt != nil {
		t := *in.RolledAt
		out.RolledAt = &t
	}
	out.Consumers = append([]Consumer(nil), in.Consumers...)
	return out
}

type degradation struct {
	name  string
	apply func(*Input) bool // false means not applicable to this input
}

var degradations = []degradation{
	{"ProviderConfigured=false", func(in *Input) bool { in.ProviderConfigured = false; return true }},
	{"ProviderPreflightOK=false", func(in *Input) bool { in.ProviderPreflightOK = false; return true }},
	{"ProviderErr=true", func(in *Input) bool { in.ProviderErr = true; return true }},
	{"UnsupportedMode=true", func(in *Input) bool { in.UnsupportedMode = true; return true }},
	{"SampleCoverageComplete=false", func(in *Input) bool { in.SampleCoverageComplete = false; return true }},
	{"SamplingGapDetected=true", func(in *Input) bool { in.SamplingGapDetected = true; return true }},
	{"ConsumersTruncated=true", func(in *Input) bool { in.ConsumersTruncated = true; return true }},
	{"ScanErr=true", func(in *Input) bool { in.ScanErr = true; return true }},
	{"ExternallyManaged=true", func(in *Input) bool { in.ExternallyManaged = true; return true }},
	{"RolledAt=nil", func(in *Input) bool { in.RolledAt = nil; return true }},
	{"Edge=inferred", func(in *Input) bool {
		if len(in.Consumers) == 0 {
			return false
		}
		in.Consumers[0].Edge = EdgeInferred
		return true
	}},
	{"Rolled=false", func(in *Input) bool {
		if len(in.Consumers) == 0 {
			return false
		}
		in.Consumers[0].Rolled = false
		return true
	}},
	// Increment from a non-negative value: a negative count is already a fail-closed error.
	{"ActiveOldSessions+1", func(in *Input) bool {
		if in.ActiveOldSessions < 0 {
			in.ActiveOldSessions = 0
		}
		in.ActiveOldSessions++
		return true
	}},
	{"UnattributedSessions+1", func(in *Input) bool {
		if in.UnattributedSessions < 0 {
			in.UnattributedSessions = 0
		}
		in.UnattributedSessions++
		return true
	}},
	{"AmbiguousSessions+1", func(in *Input) bool {
		if in.AmbiguousSessions < 0 {
			in.AmbiguousSessions = 0
		}
		in.AmbiguousSessions++
		return true
	}},
}

func pickDur(r *rand.Rand, xs []time.Duration) time.Duration { return xs[r.Intn(len(xs))] }
func pickInt(r *rand.Rand, xs []int) int                     { return xs[r.Intn(len(xs))] }
func pickStr(r *rand.Rand, xs []string) string               { return xs[r.Intn(len(xs))] }

// randomHigh returns a valid High baseline with varied windows, slack and CronJobs.
func randomHigh(r *rand.Rand) Input {
	in := highInput()
	in.MinObservationWindow = pickDur(r, []time.Duration{time.Hour, 24 * time.Hour, 72 * time.Hour})
	in.ScheduleSlackPercent = pickInt(r, []int{0, 100, 150, 500})
	// 5000h exceeds the longest window used here (monthly at 500% is about 3720h).
	setRolledAgo(&in, 5000*time.Hour)
	in.Consumers = nil
	for i, n := 0, 1+r.Intn(3); i < n; i++ {
		c := Consumer{Kind: "Deployment", Namespace: "app", Name: string(rune('a' + i)), Edge: EdgeObserved, Rolled: true}
		if r.Intn(2) == 0 {
			c.Kind = "CronJob"
			c.Schedule = pickStr(r, []string{"0 0 * * 0", "0 * * * *", "0 0 1 * *"})
		}
		in.Consumers = append(in.Consumers, c)
	}
	return in
}

// randomInput returns an arbitrary, usually blocked, input including invalid values.
func randomInput(r *rand.Rand) Input {
	good := func(pct int) bool { return r.Intn(100) < pct }
	in := Input{Now: t0}
	if r.Intn(10) == 0 {
		in.Now = time.Time{}
	}
	if good(80) {
		t := t0.Add(-time.Duration(r.Intn(200)) * time.Hour)
		in.RolledAt = &t
	}
	in.MinObservationWindow = pickDur(r, []time.Duration{-time.Hour, 0, time.Hour, 24 * time.Hour, 72 * time.Hour})
	in.ScheduleSlackPercent = pickInt(r, []int{0, 50, 100, 150, 500, 501})
	in.ProviderConfigured = good(75)
	in.ProviderPreflightOK = good(80)
	in.ProviderErr = !good(90)
	in.UnsupportedMode = !good(90)
	in.SampleCoverageComplete = good(80)
	in.SamplingGapDetected = !good(85)
	in.ActiveOldSessions = pickInt(r, []int{-1, 0, 0, 0, 0, 1, 2})
	in.UnattributedSessions = pickInt(r, []int{-1, 0, 0, 0, 0, 1})
	in.AmbiguousSessions = pickInt(r, []int{-1, 0, 0, 0, 0, 1})
	in.ScanErr = !good(90)
	in.ConsumersTruncated = !good(90)
	in.ExternallyManaged = !good(85)
	for i, n := 0, r.Intn(4); i < n; i++ {
		c := Consumer{Kind: "Deployment", Namespace: "app", Name: string(rune('a' + i)), Edge: EdgeObserved, Rolled: good(75)}
		if !good(75) {
			c.Edge = EdgeInferred
		}
		if r.Intn(3) == 0 {
			c.Kind = "CronJob"
			c.Schedule = pickStr(r, []string{"", "0 0 * * 0", "bad"})
		}
		in.Consumers = append(in.Consumers, c)
	}
	return in
}

func TestEvaluateMonotonicity(t *testing.T) {
	r := rand.New(rand.NewSource(42)) //nolint:gosec // deterministic seed for property test
	var highBaselines, blockedBaselines int
	for i := 0; i < 500; i++ {
		var in Input
		high := i%2 == 0
		if high {
			in = randomHigh(r)
		} else {
			in = randomInput(r)
		}
		base := Evaluate(cloneInput(in))
		checkInvariants(t, "base", base)
		if high {
			if base.Decision != DecisionSafeToRevoke || base.Confidence != ConfidenceHigh {
				t.Fatalf("state %d: generator produced a non-High baseline: %s/%s %v", i, base.Decision, base.Confidence, codesOf(base))
			}
			highBaselines++
		}
		if base.Decision == DecisionBlocked {
			blockedBaselines++
		}
		for _, d := range degradations {
			deg := cloneInput(in)
			if !d.apply(&deg) {
				continue
			}
			got := Evaluate(deg)
			checkInvariants(t, d.name, got)
			if base.Decision == DecisionBlocked && got.Decision == DecisionSafeToRevoke {
				t.Errorf("state %d, %s: Blocked became SafeToRevoke", i, d.name)
			}
			if got.Confidence.Rank() > base.Confidence.Rank() {
				t.Errorf("state %d, %s: confidence rose from %s to %s", i, d.name, base.Confidence, got.Confidence)
			}
			if high && got.Decision != DecisionBlocked {
				t.Errorf("state %d, %s: degrading a High baseline did not block it", i, d.name)
			}
		}
	}
	if highBaselines != 250 || blockedBaselines < 100 {
		t.Errorf("weak coverage: %d High baselines, %d blocked baselines", highBaselines, blockedBaselines)
	}
}

// ---- Purity (C1, R10) ----

func TestPackageIsPure(t *testing.T) {
	allowed := map[string]bool{
		"crypto/sha256": true, "encoding/hex": true, "encoding/json": true, "fmt": true,
		"regexp": true, "sort": true, "strconv": true, "strings": true, "time": true,
		"github.com/robfig/cron/v3": true,
	}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("cannot list package files: %v", err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for _, imp := range af.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if !allowed[p] {
				t.Errorf("%s imports %q, which is not allowed in the pure verdict package", f, p)
			}
		}
		src, err := os.ReadFile(f) //nolint:gosec // test reads own package source files
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), "time.Now(") {
			t.Errorf("%s reads the wall clock; only Input.Now may be used", f)
		}
	}
}

func TestEvaluate_KeyMappingEnforcement(t *testing.T) {
	t.Run("restarted consumer still referencing old key is blocked with Low confidence", func(t *testing.T) {
		in := highInput()
		in.KeyMappingConfigured = true
		in.Consumers[0].Rolled = true
		in.Consumers[0].ReferencesOldKey = true
		v := Evaluate(in)
		checkInvariants(t, "old key referenced", v)
		if v.Decision != DecisionBlocked || v.Confidence != ConfidenceLow {
			t.Fatalf("got %s/%s, want Blocked/Low", v.Decision, v.Confidence)
		}
		if !slices.Contains(codesOf(v), CodeOldKeyReferenced) {
			t.Fatalf("missing %s in %v", CodeOldKeyReferenced, codesOf(v))
		}
	})

	t.Run("dual key reference emits both LS-OLD-KEY-REFERENCED and LS-DUAL-KEY-REFERENCE", func(t *testing.T) {
		in := highInput()
		in.KeyMappingConfigured = true
		in.Consumers[0].ReferencesOldKey = true
		in.Consumers[0].ReferencesNewKey = true
		v := Evaluate(in)
		checkInvariants(t, "dual key", v)
		if v.Decision != DecisionBlocked || v.Confidence != ConfidenceLow {
			t.Fatalf("got %s/%s, want Blocked/Low", v.Decision, v.Confidence)
		}
		codes := codesOf(v)
		if !slices.Contains(codes, CodeOldKeyReferenced) || !slices.Contains(codes, CodeDualKeyReference) {
			t.Fatalf("got codes %v, want both old-key and dual-key codes", codes)
		}
	})

	t.Run("unobservable key usage caps confidence below High and blocks", func(t *testing.T) {
		in := highInput()
		in.KeyMappingConfigured = true
		in.Consumers[0].UnobservableKeyUsage = true
		v := Evaluate(in)
		checkInvariants(t, "unobservable key", v)
		if v.Decision != DecisionBlocked || v.Confidence != ConfidenceMedium {
			t.Fatalf("got %s/%s, want Blocked/Medium", v.Decision, v.Confidence)
		}
		if !slices.Contains(codesOf(v), CodeKeyUsageUnobservable) {
			t.Fatalf("missing %s in %v", CodeKeyUsageUnobservable, codesOf(v))
		}
	})

	t.Run("new key only with clean DB window produces High SafeToRevoke", func(t *testing.T) {
		in := highInput()
		in.KeyMappingConfigured = true
		in.Consumers[0].ReferencesNewKey = true
		v := Evaluate(in)
		checkInvariants(t, "new key only", v)
		if v.Decision != DecisionSafeToRevoke || v.Confidence != ConfidenceHigh {
			t.Fatalf("got %s/%s, want SafeToRevoke/High", v.Decision, v.Confidence)
		}
	})
}

func TestEvaluatePooledSessionBlocksWithActionableGuidance(t *testing.T) {
	in := highInput()
	in.ActiveOldSessions = 2
	in.PooledSessions = 2
	v := Evaluate(in)
	if v.Decision != DecisionBlocked {
		t.Fatalf("got %s, want Blocked", v.Decision)
	}
	codes := codesOf(v)
	if len(codes) < 2 || codes[0] != CodeOldCredentialActive || codes[1] != CodePooledSessionActive {
		t.Fatalf("got reasons %v, want [LS-OLD-CREDENTIAL-ACTIVE LS-POOLED-SESSION-ACTIVE]", codes)
	}
}
