package verdict

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// Decision is the gate outcome. In v0.x the operator is advisory only (R10).
type Decision string

const (
	DecisionBlocked      Decision = "Blocked"
	DecisionSafeToRevoke Decision = "SafeToRevoke"
)

// Confidence is an ordinal tier, not a probability (ADR-006).
type Confidence string

const (
	ConfidenceHigh   Confidence = "High"
	ConfidenceMedium Confidence = "Medium"
	ConfidenceLow    Confidence = "Low"
)

// Rank orders tiers: Low=0, Medium=1, High=2. Unknown values rank as Low.
func (c Confidence) Rank() int {
	switch c {
	case ConfidenceHigh:
		return 2
	case ConfidenceMedium:
		return 1
	default:
		return 0
	}
}

// Edge values describing how a consumer was linked to the credential.
const (
	EdgeObserved = "observed"
	EdgeInferred = "inferred"
)

// Schedule slack bounds (percent of the CronJob period).
const (
	DefaultScheduleSlackPercent = 150
	MinScheduleSlackPercent     = 100
	MaxScheduleSlackPercent     = 500
	maxListed                   = 5
)

// Consumer is one discovered consumer of the credential. No secret values.
type Consumer struct {
	Kind      string
	Namespace string
	Name      string
	Edge      string // EdgeObserved or EdgeInferred; anything else counts as inferred
	Rolled    bool
	Schedule  string // CronJob schedule, empty for other kinds

	ReferencesOldKey     bool
	ReferencesNewKey     bool
	UnobservableKeyUsage bool
}

// Input is everything Evaluate may look at. Errors are deliberately plain
// booleans so raw driver or API error text can never reach a verdict (R4).
type Input struct {
	Now                  time.Time
	RolledAt             *time.Time // status.rolledAt; the window starts here
	MinObservationWindow time.Duration
	ScheduleSlackPercent int // 0 means DefaultScheduleSlackPercent

	ProviderConfigured     bool
	ProviderPreflightOK    bool
	ProviderErr            bool
	UnsupportedMode        bool
	SampleCoverageComplete bool
	SamplingGapDetected    bool

	ActiveOldSessions    int
	UnattributedSessions int
	AmbiguousSessions    int
	PooledSessions       int

	ScanErr              bool
	ConsumersTruncated   bool
	ExternallyManaged    bool
	KeyMappingConfigured bool
	Consumers            []Consumer
}

// Reason is one active blocking code with evidence text built from counts and
// workload names only.
type Reason struct {
	Code     Code   `json:"code"`
	Evidence string `json:"evidence"`
}

// Verdict is the result of Evaluate.
type Verdict struct {
	SchemaVersion   string            `json:"schemaVersion"`
	Decision        Decision          `json:"decision"`
	Confidence      Confidence        `json:"confidence"`
	Reasons         []Reason          `json:"reasons"`         // precedence order
	MissingEvidence []MissingEvidence `json:"missingEvidence"` // sorted
	BlindSpots      []string          `json:"blindSpots"`
	EligibleAt      *time.Time        `json:"eligibleAt,omitempty"`
	EvaluatedAt     time.Time         `json:"evaluatedAt"`
	VerdictHash     string            `json:"verdictHash"`
}

// Evaluate is pure and deterministic: no network, Kubernetes, or database
// access, and the only clock is in.Now. Any doubt fails closed.
func Evaluate(in Input) Verdict {
	evidence := make(map[Code]string)
	missing := make(map[MissingEvidence]struct{})
	var details []string
	low, medium := false, false

	note := func(detail string, lowTier bool) {
		seen := false
		for _, d := range details {
			if d == detail {
				seen = true
				break
			}
		}
		if !seen {
			details = append(details, detail)
		}
		if lowTier {
			low = true
		} else {
			medium = true
		}
	}
	addMissing := func(m MissingEvidence, lowTier bool) {
		missing[m] = struct{}{}
		note(missingSummary(m), lowTier)
	}

	windowOK := true
	if in.Now.IsZero() {
		note(causeNoClock, true)
		windowOK = false
	}
	if in.ActiveOldSessions < 0 || in.UnattributedSessions < 0 || in.AmbiguousSessions < 0 || in.PooledSessions < 0 {
		note(causeNegativeCount, true)
	}
	slack := in.ScheduleSlackPercent
	if slack == 0 {
		slack = DefaultScheduleSlackPercent
	} else if slack < MinScheduleSlackPercent || slack > MaxScheduleSlackPercent {
		note(causeBadSlack, true)
		windowOK = false
	}
	if in.MinObservationWindow <= 0 {
		note(causeBadWindow, true)
		windowOK = false
	}

	// Provider evidence. Without it, confidence is capped at Low.
	if !in.ProviderConfigured {
		note(causeNoProvider, true)
	} else {
		if !in.ProviderPreflightOK {
			addMissing(SamplerPrivilegeMissing, true)
		}
		if !in.SampleCoverageComplete {
			addMissing(InsufficientSamples, false)
		}
	}
	if in.ProviderErr {
		addMissing(ProviderUnreachable, true)
	}
	if in.UnsupportedMode {
		addMissing(UnsupportedRotationMode, true)
	}
	if in.SamplingGapDetected {
		addMissing(SamplingGap, false)
	}
	if in.ScanErr {
		addMissing(ConsumerScanFailed, true)
	}
	if in.ConsumersTruncated {
		addMissing(ConsumerScanTruncated, false)
	}

	// Sessions.
	if in.ActiveOldSessions > 0 {
		evidence[CodeOldCredentialActive] = ev(CodeOldCredentialActive, "<count>", strconv.Itoa(in.ActiveOldSessions))
		low = true
	}
	if in.PooledSessions > 0 {
		evidence[CodePooledSessionActive] = ev(CodePooledSessionActive, "<count>", strconv.Itoa(in.PooledSessions))
		low = true
	}
	if in.UnattributedSessions > 0 {
		evidence[CodeUnattributedClient] = ev(CodeUnattributedClient, "<count>", strconv.Itoa(in.UnattributedSessions))
		low = true
	}
	if in.AmbiguousSessions > 0 {
		evidence[CodeAmbiguousAttribution] = ev(CodeAmbiguousAttribution, "<count>", strconv.Itoa(in.AmbiguousSessions))
		low = true
	}

	// Consumers and CronJob period.
	var unrolled, inferred, oldKey, dualKey, unobservable []string
	var maxPeriod time.Duration
	for _, c := range in.Consumers {
		ref := consumerRef(c)
		if !c.Rolled {
			unrolled = append(unrolled, ref)
		}
		if c.Edge != EdgeObserved {
			inferred = append(inferred, ref)
		}
		if c.ReferencesOldKey {
			oldKey = append(oldKey, ref)
			if c.ReferencesNewKey {
				dualKey = append(dualKey, ref)
			}
		}
		if in.KeyMappingConfigured && c.UnobservableKeyUsage {
			unobservable = append(unobservable, ref)
		}
		if c.Schedule == "" || in.Now.IsZero() {
			continue
		}
		period, ok := cronPeriod(c.Schedule, in.Now)
		if !ok {
			note(causeBadSchedule, true)
			windowOK = false
			continue
		}
		if period > maxPeriod {
			maxPeriod = period
		}
	}
	addConsumers := func(code Code, refs []string) bool {
		if len(refs) == 0 {
			return false
		}
		evidence[code] = ev(code, "<count>", strconv.Itoa(len(refs)), "<consumers>", listRefs(refs))
		return true
	}
	if addConsumers(CodeConsumerUnrolled, unrolled) {
		low = true
	}
	if addConsumers(CodeOldKeyReferenced, oldKey) {
		low = true
	}
	if addConsumers(CodeDualKeyReference, dualKey) {
		low = true
	}
	if addConsumers(CodeConsumerInferredUnverified, inferred) {
		medium = true
	}
	if addConsumers(CodeKeyUsageUnobservable, unobservable) {
		medium = true
	}
	if in.ExternallyManaged {
		evidence[CodeExternallyManaged] = ev(CodeExternallyManaged)
		medium = true
	}

	// Observation window.
	var eligibleAt *time.Time
	if windowOK {
		effective := in.MinObservationWindow
		if maxPeriod > 0 {
			if scaled := scaleDuration(maxPeriod, slack); scaled > effective {
				effective = scaled
			}
		}
		if in.RolledAt != nil {
			t := in.RolledAt.UTC().Add(effective)
			eligibleAt = &t
			if in.Now.Before(t) {
				evidence[CodeWindowNotElapsed] = ev(CodeWindowNotElapsed, "<detail>",
					fmt.Sprintf("it ends at %s (window length %s).", t.Format(time.RFC3339), effective))
				medium = true
			}
		} else {
			evidence[CodeWindowNotElapsed] = ev(CodeWindowNotElapsed, "<detail>",
				"the rollout time is not recorded, so the window has not started.")
			medium = true
		}
	}

	if len(details) > 0 {
		evidence[CodeEvidenceUnavailable] = ev(CodeEvidenceUnavailable, "<detail>", strings.Join(details, " "))
	}

	reasons := make([]Reason, 0, len(evidence))
	for _, info := range reasonCodes {
		if e, ok := evidence[info.Code]; ok {
			reasons = append(reasons, Reason{Code: info.Code, Evidence: e})
		}
	}
	me := make([]MissingEvidence, 0, len(missing))
	for m := range missing {
		me = append(me, m)
	}
	sort.Slice(me, func(i, j int) bool { return me[i] < me[j] })

	conf := ConfidenceHigh
	switch {
	case low:
		conf = ConfidenceLow
	case medium:
		conf = ConfidenceMedium
	}
	if len(reasons) > 0 && conf == ConfidenceHigh {
		conf = ConfidenceMedium // defensive: High never carries a reason
	}

	decision := DecisionBlocked
	if len(reasons) == 0 && conf == ConfidenceHigh && provenHigh(in, eligibleAt) {
		decision = DecisionSafeToRevoke
	}

	v := Verdict{
		SchemaVersion:   SchemaVersion,
		Decision:        decision,
		Confidence:      conf,
		Reasons:         reasons,
		MissingEvidence: me,
		BlindSpots:      append([]string(nil), DefaultBlindSpots...),
		EligibleAt:      eligibleAt,
	}
	if !in.Now.IsZero() {
		v.EvaluatedAt = in.Now.UTC()
	}
	v.VerdictHash = hashVerdict(v)
	return v
}

// EffectiveWindow returns the observation window Evaluate enforces: the longer
// of minWindow and the longest CronJob period times the slack. Callers use it to
// decide how long a sighting must be remembered. An invalid slack is treated as
// the maximum so the answer is never too short.
func EffectiveWindow(now time.Time, minWindow time.Duration, slackPercent int, consumers []Consumer) time.Duration {
	slack := slackPercent
	if slack == 0 {
		slack = DefaultScheduleSlackPercent
	} else if slack < MinScheduleSlackPercent || slack > MaxScheduleSlackPercent {
		slack = MaxScheduleSlackPercent
	}
	effective := minWindow
	for _, c := range consumers {
		if c.Schedule == "" || now.IsZero() {
			continue
		}
		if period, ok := cronPeriod(c.Schedule, now); ok {
			effective = max(effective, scaleDuration(period, slack))
		}
	}
	return effective
}

// provenHigh re-checks every High condition from the raw input, independent
// of the tier logic above, so a bug there cannot alone produce an unblocked verdict.
func provenHigh(in Input, eligibleAt *time.Time) bool {
	if in.Now.IsZero() || in.RolledAt == nil || eligibleAt == nil {
		return false
	}
	if !in.ProviderConfigured || !in.ProviderPreflightOK || in.ProviderErr || in.UnsupportedMode {
		return false
	}
	if !in.SampleCoverageComplete || in.SamplingGapDetected {
		return false
	}
	if in.ActiveOldSessions != 0 || in.UnattributedSessions != 0 || in.AmbiguousSessions != 0 {
		return false
	}
	if in.ScanErr || in.ConsumersTruncated || in.ExternallyManaged {
		return false
	}
	for _, c := range in.Consumers {
		if !c.Rolled || c.Edge != EdgeObserved {
			return false
		}
		if c.ReferencesOldKey {
			return false
		}
		if in.KeyMappingConfigured && c.UnobservableKeyUsage {
			return false
		}
	}
	return !in.Now.Before(*eligibleAt)
}

// cronPeriod returns next2-next1 for the schedule, measured from now (UTC).
func cronPeriod(spec string, now time.Time) (time.Duration, bool) {
	sched, err := cron.ParseStandard(spec)
	if err != nil {
		return 0, false
	}
	next1 := sched.Next(now.UTC())
	if next1.IsZero() {
		return 0, false
	}
	next2 := sched.Next(next1)
	if next2.IsZero() {
		return 0, false
	}
	p := next2.Sub(next1)
	if p <= 0 {
		return 0, false
	}
	return p, true
}

// scaleDuration returns d*pct/100 (floored) without overflowing int64 for
// long periods such as yearly schedules.
func scaleDuration(d time.Duration, pct int) time.Duration {
	p := time.Duration(pct)
	return d/100*p + (d%100)*p/100
}

func ev(c Code, kv ...string) string {
	return strings.NewReplacer(kv...).Replace(lookup(c).EvidenceTemplate)
}

func consumerRef(c Consumer) string {
	return c.Kind + " " + c.Namespace + "/" + c.Name
}

func listRefs(refs []string) string {
	s := append([]string(nil), refs...)
	sort.Strings(s)
	if len(s) > maxListed {
		return strings.Join(s[:maxListed], ", ") + fmt.Sprintf(" and %d more", len(s)-maxListed)
	}
	return strings.Join(s, ", ")
}

type hashPayload struct {
	SchemaVersion   string   `json:"schemaVersion"`
	Decision        string   `json:"decision"`
	Confidence      string   `json:"confidence"`
	ReasonCodes     []string `json:"reasonCodes"`
	MissingEvidence []string `json:"missingEvidence"`
	EligibleAt      string   `json:"eligibleAt"`
}

func hashVerdict(v Verdict) string {
	codes := make([]string, 0, len(v.Reasons))
	for _, r := range v.Reasons {
		codes = append(codes, string(r.Code))
	}
	sort.Strings(codes)
	me := make([]string, 0, len(v.MissingEvidence))
	for _, m := range v.MissingEvidence {
		me = append(me, string(m))
	}
	sort.Strings(me)
	ea := ""
	if v.EligibleAt != nil {
		ea = v.EligibleAt.UTC().Format(time.RFC3339)
	}
	b, err := json.Marshal(hashPayload{
		SchemaVersion:   v.SchemaVersion,
		Decision:        string(v.Decision),
		Confidence:      string(v.Confidence),
		ReasonCodes:     codes,
		MissingEvidence: me,
		EligibleAt:      ea,
	})
	if err != nil {
		return "" // unreachable: payload is plain strings
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
