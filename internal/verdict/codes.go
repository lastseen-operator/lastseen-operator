// Package verdict holds the pure, deterministic evaluation of whether an old
// credential has any known consumer left (ADR-006, ADR-008).
package verdict

// SchemaVersion is the version of the verdict contract (ADR-008).
const SchemaVersion = "v1"

// Code is a canonical blocking reason code (ADR-008).
type Code string

// The blocking reason codes, declared in precedence order.
const (
	CodeOldCredentialActive        Code = "LS-OLD-CREDENTIAL-ACTIVE" //nolint:gosec // reason code identifier, not a credential
	CodePooledSessionActive        Code = "LS-POOLED-SESSION-ACTIVE"
	CodeUnattributedClient         Code = "LS-UNATTRIBUTED-CLIENT"
	CodeAmbiguousAttribution       Code = "LS-AMBIGUOUS-ATTRIBUTION"
	CodeOldKeyReferenced           Code = "LS-OLD-KEY-REFERENCED"
	CodeDualKeyReference           Code = "LS-DUAL-KEY-REFERENCE"
	CodeConsumerUnrolled           Code = "LS-CONSUMER-UNROLLED"
	CodeConsumerInferredUnverified Code = "LS-CONSUMER-INFERRED-UNVERIFIED"
	CodeKeyUsageUnobservable       Code = "LS-KEY-USAGE-UNOBSERVABLE"
	CodeExternallyManaged          Code = "LS-EXTERNALLY-MANAGED"
	CodeEvidenceUnavailable        Code = "LS-EVIDENCE-UNAVAILABLE"
	CodeWindowNotElapsed           Code = "LS-WINDOW-NOT-ELAPSED"
)

// CodeInfo is the documented metadata for one reason code. Text is plain
// language (R12). EvidenceTemplate placeholders look like <count>.
type CodeInfo struct {
	Code             Code
	Precedence       int // 1 is the highest precedence
	Summary          string
	EvidenceTemplate string
	NextStep         string
}

var reasonCodes = []CodeInfo{
	{
		Code:             CodeOldCredentialActive,
		Precedence:       1,
		Summary:          "The old credential is still in use by an active database session.",
		EvidenceTemplate: "<count> active session(s) were still using the old credential.",
		NextStep:         "Wait for these sessions to end, or restart the workloads that hold them, then run the check again.",
	},
	{
		Code:             CodePooledSessionActive,
		Precedence:       2,
		Summary:          "Active or idle sessions routed through a configured connection pooler still use the old credential.",
		EvidenceTemplate: "<count> session(s) routed through a trusted connection pooler still hold the old credential.",
		NextStep:         "Migrate the client workloads to the new credential, then reload or drain the pooler (for example PAUSE/RESUME or RELOAD in PgBouncer, or cycle RDS Proxy connections) and check again.",
	},
	{
		Code:             CodeUnattributedClient,
		Precedence:       3,
		Summary:          "Some connections using the old credential could not be tied to a known workload.",
		EvidenceTemplate: "<count> session(s) using the old credential could not be matched to any known workload.",
		NextStep:         "Find what is making these connections (for example a job or tool outside the cluster) and move it to the new credential.",
	},
	{
		Code:             CodeAmbiguousAttribution,
		Precedence:       4,
		Summary:          "Some connections using the old credential could belong to more than one workload.",
		EvidenceTemplate: "<count> session(s) matched more than one possible workload.",
		NextStep:         "Work out which workload owns each connection, for example by giving each workload its own database user.",
	},
	{
		Code:             CodeOldKeyReferenced,
		Precedence:       5,
		Summary:          "At least one workload still references the old Secret key.",
		EvidenceTemplate: "<count> workload(s) still reference the old key: <consumers>.",
		NextStep:         "Change each listed workload to reference only the new key, redeploy it, then check again.",
	},
	{
		Code:             CodeDualKeyReference,
		Precedence:       6,
		Summary:          "At least one workload references both the old and the new Secret key.",
		EvidenceTemplate: "<count> workload(s) reference both keys: <consumers>.",
		NextStep:         "Remove the old key reference from each listed workload, redeploy it, then check again.",
	},
	{
		Code:             CodeConsumerUnrolled,
		Precedence:       7,
		Summary:          "At least one workload that reads this credential has not picked up the new one.",
		EvidenceTemplate: "<count> workload(s) have not rolled to the new credential: <consumers>.",
		NextStep:         "Restart or redeploy the listed workloads so they load the new credential, record the rollout, then check again.",
	},
	{
		Code:             CodeConsumerInferredUnverified,
		Precedence:       8,
		Summary:          "At least one workload is linked to this credential by inference, not by direct observation.",
		EvidenceTemplate: "<count> workload(s) are linked by inference only: <consumers>.",
		NextStep:         "Confirm each listed link by hand or add direct observation, then check again.",
	},
	{
		Code:             CodeKeyUsageUnobservable,
		Precedence:       9,
		Summary:          "Which Secret key some workloads use cannot be told, so old key use cannot be ruled out.",
		EvidenceTemplate: "<count> workload(s) do not show which key they use: <consumers>.",
		NextStep:         "Reference the new key by name (env secretKeyRef or volume items) instead of the whole Secret, then check again.",
	},
	{
		Code:             CodeExternallyManaged,
		Precedence:       10,
		Summary:          "Another system manages this credential, so not every consumer can be seen from this cluster.",
		EvidenceTemplate: "This credential is marked as managed outside this operator.",
		NextStep:         "Ask the owner of the managing system to confirm that nothing still uses the old credential.",
	},
	{
		Code:             CodeEvidenceUnavailable,
		Precedence:       11,
		Summary:          "Evidence needed to judge this credential is missing, failed, or incomplete.",
		EvidenceTemplate: "Missing or incomplete evidence: <detail>",
		NextStep:         "Fix the problem named in the evidence (for example restore database access or the sampler permission), then check again.",
	},
	{
		Code:             CodeWindowNotElapsed,
		Precedence:       12,
		Summary:          "The observation window that starts at the rollout has not finished.",
		EvidenceTemplate: "Observation window: <detail>",
		NextStep:         "Wait until the window ends, then check again. Do not shorten the window.",
	},
}

// AllReasonCodes returns a copy of the codes in precedence order.
func AllReasonCodes() []CodeInfo {
	out := make([]CodeInfo, len(reasonCodes))
	copy(out, reasonCodes)
	return out
}

func lookup(c Code) CodeInfo {
	for _, i := range reasonCodes {
		if i.Code == c {
			return i
		}
	}
	return CodeInfo{Code: c}
}

// MissingEvidence is the bounded vocabulary of missing-evidence tokens (ADR-008).
type MissingEvidence string

const (
	ProviderUnreachable     MissingEvidence = "PROVIDER_UNREACHABLE"
	SamplerPrivilegeMissing MissingEvidence = "SAMPLER_PRIVILEGE_MISSING"
	SamplingGap             MissingEvidence = "SAMPLING_GAP"
	InsufficientSamples     MissingEvidence = "INSUFFICIENT_SAMPLES"
	UnsupportedRotationMode MissingEvidence = "UNSUPPORTED_ROTATION_MODE"
	ConsumerScanTruncated   MissingEvidence = "CONSUMER_SCAN_TRUNCATED"
	ConsumerScanFailed      MissingEvidence = "CONSUMER_SCAN_FAILED"
)

// MissingEvidenceInfo documents one missing-evidence token.
type MissingEvidenceInfo struct {
	ID      MissingEvidence
	Summary string
}

var missingEvidenceInfos = []MissingEvidenceInfo{
	{ProviderUnreachable, "The database provider could not be reached."},
	{SamplerPrivilegeMissing, "The sampler lacks the permission it needs to see sessions (pg_read_all_stats)."},
	{SamplingGap, "Sampling paused or failed for longer than the allowed gap."},
	{InsufficientSamples, "Sampling did not cover the whole observation window."},
	{UnsupportedRotationMode, "This rotation mode is not supported by the provider check."},
	{ConsumerScanTruncated, "The list of consumers was cut short, so some may be missing."},
	{ConsumerScanFailed, "Scanning the cluster for consumers failed."},
}

// AllMissingEvidence returns a copy of the vocabulary in canonical order.
func AllMissingEvidence() []MissingEvidenceInfo {
	out := make([]MissingEvidenceInfo, len(missingEvidenceInfos))
	copy(out, missingEvidenceInfos)
	return out
}

func missingSummary(m MissingEvidence) string {
	for _, i := range missingEvidenceInfos {
		if i.ID == m {
			return i.Summary
		}
	}
	return string(m)
}

// Causes of LS-EVIDENCE-UNAVAILABLE that have no missing-evidence token.
const (
	causeNoClock       = "The evaluation time was not provided."
	causeNegativeCount = "A session count was negative."
	causeBadSlack      = "The CronJob schedule slack percent is outside the allowed range 100 to 500."
	causeBadWindow     = "The minimum observation window must be greater than zero."
	causeBadSchedule   = "A CronJob schedule could not be parsed or never runs."
	causeNoProvider    = "No database provider evidence is configured, so only Kubernetes data is available."
)

// DefaultBlindSpots are limits that apply to every verdict (R9).
var DefaultBlindSpots = []string{
	"Clients outside the cluster (laptops, scripts, other clusters) are seen only if they connect to the database while sampling is running.",
	"Sampling is periodic (every 15 seconds), so a connection shorter than the sampling interval can be missed.",
	"A workload that uses the credential less often than the observation window may not be seen.",
	"Consumers that read Secrets through the Kubernetes API at runtime, with no visible mount or reference, may not be discovered.",
	"Copies of the credential in other systems (CI, vaults, config files) are not visible to this operator.",
	"For irregular CronJob schedules (for example month-end), the period is measured from one pair of upcoming runs and may be shorter than the longest real gap.",
	"This result is advisory evidence. It does not prove that revoking the old credential will cause no outage.",
}
