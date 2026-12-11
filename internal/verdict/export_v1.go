package verdict

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

// ExportNoKnownBlockers is how the export names an unblocked verdict. The
// export is CLI output, so it must not contain the forbidden word (C9).
const ExportNoKnownBlockers = "NoKnownBlockers"

const unknownReasonText = "A reason recorded in status was not recognized."

// ExportRotation identifies one CredentialRotation.
type ExportRotation struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// ExportConsumer is one workload. It never holds addresses.
type ExportConsumer struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Edge   string `json:"edge"`
	Rolled bool   `json:"rolled"`
}

// ExportInput is what ExportV1 reads. It has no field for a Secret name,
// database identity or provider text.
type ExportInput struct {
	Rotation        ExportRotation
	Phase           string
	Decision        Decision
	Confidence      Confidence
	FirstEligibleAt *time.Time
	EvaluatedAt     *time.Time
	Reasons         []Reason
	Consumers       []ExportConsumer
}

// ExportDocument is one lastseen.verdict/v1 rotation document.
type ExportDocument struct {
	SchemaVersion   string           `json:"schemaVersion"`
	Rotation        ExportRotation   `json:"rotation"`
	Phase           string           `json:"phase"`
	Decision        string           `json:"decision"`
	Confidence      Confidence       `json:"confidence"`
	FirstEligibleAt *string          `json:"firstEligibleAt"`
	EvaluatedAt     *string          `json:"evaluatedAt"`
	Reasons         []Reason         `json:"reasons"`
	Consumers       []ExportConsumer `json:"consumers"`
	AdvisoryOnly    bool             `json:"advisoryOnly"`
}

// NewExportDocument builds a sanitized document. Any doubt reports Blocked.
func NewExportDocument(in ExportInput) ExportDocument {
	d := ExportDocument{
		SchemaVersion: JSONSchemaVersion,
		Rotation:      ExportRotation{Name: sanitizeText(in.Rotation.Name), Namespace: sanitizeText(in.Rotation.Namespace)},
		Phase:         exportPhase(in.Phase),
		Decision:      string(DecisionBlocked),
		Confidence:    in.Confidence,
		EvaluatedAt:   exportTime(in.EvaluatedAt),
		Reasons:       []Reason{},
		Consumers:     []ExportConsumer{},
		AdvisoryOnly:  true,
	}
	if d.Confidence.Rank() == 0 {
		d.Confidence = ConfidenceLow
	}
	for _, r := range in.Reasons {
		if lookup(r.Code).Summary == "" {
			r = Reason{Code: CodeEvidenceUnavailable, Evidence: unknownReasonText}
		}
		d.Reasons = append(d.Reasons, Reason{Code: r.Code, Evidence: sanitizeText(r.Evidence)})
	}
	for _, c := range in.Consumers {
		edge := EdgeInferred
		if c.Edge == EdgeObserved {
			edge = EdgeObserved
		}
		d.Consumers = append(d.Consumers, ExportConsumer{
			Kind: sanitizeText(c.Kind), Name: sanitizeText(c.Name), Edge: edge, Rolled: c.Rolled,
		})
	}
	if in.Decision == DecisionSafeToRevoke && len(d.Reasons) == 0 && d.EvaluatedAt != nil {
		d.Decision = ExportNoKnownBlockers
		d.FirstEligibleAt = exportTime(in.FirstEligibleAt)
	}
	return d
}

// ExportV1 renders one document as deterministic, indented JSON.
func ExportV1(in ExportInput) ([]byte, error) {
	return json.MarshalIndent(NewExportDocument(in), "", "  ")
}

func exportTime(t *time.Time) *string {
	if t == nil || t.IsZero() {
		return nil
	}
	s := formatTime(*t)
	return &s
}

func exportPhase(p string) string {
	switch p {
	case "Staged", "Distributed", "Rolled", "Observing", "RolledBack", "Failed":
		return p
	default:
		// Revocable and Revoked are unreachable in v0.x (R10).
		return "Unknown"
	}
}

// addressPattern matches IPv4, full IPv6 and "::" compressed IPv6 forms.
// RFC3339 timestamps match none of them.
var addressPattern = regexp.MustCompile(`(?:\b(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?\b)` +
	`|(?:\b(?:[0-9A-Fa-f]{1,4}:){7}[0-9A-Fa-f]{1,4}\b)` +
	`|(?:(?:[0-9A-Fa-f]{1,4}(?::[0-9A-Fa-f]{1,4})*)?::(?:[0-9A-Fa-f]{1,4}(?::[0-9A-Fa-f]{1,4})*)?)`)

// sanitizeText removes control characters, IP addresses and the forbidden word.
func sanitizeText(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			return -1
		}
		return r
	}, s)
	return scrubSafe(addressPattern.ReplaceAllString(s, "[address]"))
}
