package verdict

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// JSONSchemaVersion is the version of the JSON envelope written by RenderJSON.
const JSONSchemaVersion = "lastseen.verdict/v1"

// safeWord matches the forbidden CLI word in any case (C9).
var safeWord = regexp.MustCompile(`(?i)safe`)

// scrubSafe is the last line of defence for CLI output. Workload names come
// from the cluster and could contain the forbidden word.
func scrubSafe(s string) string { return safeWord.ReplaceAllString(s, "s_fe") }

// isUnblocked is deliberately strict: both the decision and the absence of
// reasons must agree, otherwise the verdict is treated as blocked.
func isUnblocked(v Verdict) bool {
	return v.Decision == DecisionSafeToRevoke && len(v.Reasons) == 0
}

func blindSpotsOf(v Verdict) []string {
	if len(v.BlindSpots) > 0 {
		return v.BlindSpots
	}
	return DefaultBlindSpots
}

func reasonSummary(c Code) string {
	if s := lookup(c).Summary; s != "" {
		return s
	}
	return "No description is available for this code. See docs/REASON_CODES.md."
}

func reasonNext(c Code) string {
	if s := lookup(c).NextStep; s != "" {
		return s
	}
	return "See docs/REASON_CODES.md for this code."
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// RenderText answers three questions: what was found, what evidence is
// missing, and what to do next. Blind spots are always printed. When cliMode
// is true the output never contains the substring "safe" in any case (C9).
func RenderText(v Verdict, cliMode bool) string {
	var b strings.Builder
	unblocked := isUnblocked(v)

	label := string(DecisionBlocked)
	if unblocked {
		if cliMode {
			label = "NoKnownConsumers"
		} else {
			label = string(DecisionSafeToRevoke)
		}
	}
	fmt.Fprintf(&b, "Verdict: %s\n", label)
	fmt.Fprintf(&b, "Confidence: %s (an ordinal tier, not a probability)\n", v.Confidence)
	if !v.EvaluatedAt.IsZero() {
		fmt.Fprintf(&b, "Evaluated at: %s\n", formatTime(v.EvaluatedAt))
	}
	if v.EligibleAt != nil {
		fmt.Fprintf(&b, "Observation window ends at: %s\n", formatTime(*v.EligibleAt))
	}
	if v.VerdictHash != "" {
		fmt.Fprintf(&b, "Verdict hash: %s\n", v.VerdictHash)
	}
	b.WriteString("\n")

	if unblocked {
		if cliMode {
			b.WriteString("No known consumers found. This is not a claim that revoking will cause no harm.\n\n")
		} else {
			b.WriteString("No blocking reason was found. This result is advisory only; this operator never revokes anything.\n\n")
		}
	}

	b.WriteString("What was found\n")
	switch {
	case len(v.Reasons) > 0:
		for i, r := range v.Reasons {
			fmt.Fprintf(&b, "  %d. %s: %s\n", i+1, r.Code, reasonSummary(r.Code))
			if r.Evidence != "" {
				fmt.Fprintf(&b, "     Evidence: %s\n", r.Evidence)
			}
		}
	case unblocked:
		b.WriteString("  No known consumers and no blocking reasons were found.\n")
	default:
		b.WriteString("  No reason code was recorded, so this result is treated as blocked.\n")
	}
	b.WriteString("\n")

	b.WriteString("What evidence is missing\n")
	if len(v.MissingEvidence) == 0 {
		b.WriteString("  None reported.\n")
	}
	for _, m := range v.MissingEvidence {
		fmt.Fprintf(&b, "  - %s: %s\n", m, missingSummary(m))
	}
	b.WriteString("\n")

	b.WriteString("What to do next\n")
	switch {
	case len(v.Reasons) > 0:
		for i, r := range v.Reasons {
			fmt.Fprintf(&b, "  %d. %s: %s\n", i+1, r.Code, reasonNext(r.Code))
		}
	case unblocked:
		b.WriteString("  Revoking is a separate step that this operator does not perform. Read the blind spots below before you decide.\n")
	default:
		b.WriteString("  Run the check again. If the result is the same, see docs/REASON_CODES.md.\n")
	}
	b.WriteString("\n")

	b.WriteString("Blind spots (limits of this check)\n")
	for _, s := range blindSpotsOf(v) {
		fmt.Fprintf(&b, "  - %s\n", s)
	}

	out := b.String()
	if cliMode {
		out = scrubSafe(out)
	}
	return out
}

// RenderMarkdown returns a deterministic report for shadow reports and PR
// comments. It contains only counts, workload names and fixed text (R4).
func RenderMarkdown(v Verdict) string {
	var b strings.Builder
	b.WriteString("# Lastseen verdict\n\n")
	fmt.Fprintf(&b, "- **Decision:** %s\n", v.Decision)
	fmt.Fprintf(&b, "- **Confidence:** %s (an ordinal tier, not a probability)\n", v.Confidence)
	if !v.EvaluatedAt.IsZero() {
		fmt.Fprintf(&b, "- **Evaluated at:** %s\n", formatTime(v.EvaluatedAt))
	}
	if v.EligibleAt != nil {
		fmt.Fprintf(&b, "- **Observation window ends at:** %s\n", formatTime(*v.EligibleAt))
	}
	if v.VerdictHash != "" {
		fmt.Fprintf(&b, "- **Verdict hash:** `%s`\n", v.VerdictHash)
	}
	b.WriteString("\n## What was found\n\n")
	if len(v.Reasons) == 0 {
		if isUnblocked(v) {
			b.WriteString("No blocking reason was found. This result is advisory only.\n")
		} else {
			b.WriteString("No reason code was recorded, so this result is treated as blocked.\n")
		}
	}
	for i, r := range v.Reasons {
		fmt.Fprintf(&b, "%d. **%s**: %s\n", i+1, r.Code, reasonSummary(r.Code))
		if r.Evidence != "" {
			fmt.Fprintf(&b, "   - Evidence: %s\n", r.Evidence)
		}
	}
	b.WriteString("\n## What evidence is missing\n\n")
	if len(v.MissingEvidence) == 0 {
		b.WriteString("None reported.\n")
	}
	for _, m := range v.MissingEvidence {
		fmt.Fprintf(&b, "- `%s`: %s\n", m, missingSummary(m))
	}
	b.WriteString("\n## What to do next\n\n")
	switch {
	case len(v.Reasons) > 0:
		for i, r := range v.Reasons {
			fmt.Fprintf(&b, "%d. **%s**: %s\n", i+1, r.Code, reasonNext(r.Code))
		}
	case isUnblocked(v):
		b.WriteString("Revoking is a separate step that this operator does not perform. Read the blind spots below first.\n")
	default:
		b.WriteString("Run the check again. If the result is the same, see docs/REASON_CODES.md.\n")
	}
	b.WriteString("\n## Blind spots\n\n")
	for _, s := range blindSpotsOf(v) {
		fmt.Fprintf(&b, "- %s\n", s)
	}
	return b.String()
}

type jsonEnvelope struct {
	SchemaVersion string  `json:"schemaVersion"`
	Verdict       Verdict `json:"verdict"`
}

// RenderJSON returns deterministic, indented JSON in a versioned envelope.
// Empty lists are written as [] and never as null.
func RenderJSON(v Verdict) ([]byte, error) {
	if v.Reasons == nil {
		v.Reasons = []Reason{}
	}
	if v.MissingEvidence == nil {
		v.MissingEvidence = []MissingEvidence{}
	}
	if v.BlindSpots == nil {
		v.BlindSpots = []string{}
	}
	return json.MarshalIndent(jsonEnvelope{SchemaVersion: JSONSchemaVersion, Verdict: v}, "", "  ")
}
