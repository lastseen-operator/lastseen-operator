# 004. Provider adapter interface

- Status: Proposed
- Date: 2026-12-02
- Deciders: Varun Nair (sole maintainer)

## Context
lastseen-operator decides whether an old credential is safe to revoke. The strongest evidence is the credential provider's own record of whether that credential was used recently (see ADR 001). Each provider (a cloud IAM service, a secrets manager, a database) exposes this differently, so the operator needs a narrow adapter interface.

Three constraints shape it:
- Advisory-only (ADR 001): in versions 0.x no code path may revoke or alter a credential. Providers must be read-only by construction.
- Zero-secret (R4): no secret value may appear in custom resources, status, logs, events, errors or test output.
- Absence of records is weak evidence. A provider's records may lag, may be sampled, or may be retained for less time than the question asks about. "No use seen" is only meaningful when the records are complete for the window.

This ADR contains Go signatures as a design sketch. They are not compiled or tested yet and will be revised when implemented on Day 2.

## Decision

### 1. Read-only interface used in 0.x
```go
package provider

// CredentialRef identifies a credential without any secret material.
type CredentialRef struct {
	Provider   string // provider name
	Identifier string // non-secret identifier, for example an access key ID
	Scope      string // optional account, project or tenant
}

type EvidenceKind string

const (
	KindLastUsed      EvidenceKind = "LastUsed"
	KindUsageInWindow EvidenceKind = "UsageInWindow"
)

type Observation string

const (
	ObsUsed    Observation = "Used"
	ObsNotUsed Observation = "NotUsed"
	ObsUnknown Observation = "Unknown"
)

type Coverage string

const (
	CoverageFull    Coverage = "Full"
	CoveragePartial Coverage = "Partial"
	CoverageUnknown Coverage = "Unknown"
)

type Capabilities struct {
	Kinds     []EvidenceKind
	Retention time.Duration // longest lookback the provider can answer; zero if unknown
	MaxLag    time.Duration // typical delay before usage appears in its records
}

type ObservationRequest struct {
	Credential CredentialRef
	Kind       EvidenceKind
	Window     time.Duration // lookback
	Now        time.Time     // injected so tests are deterministic
}

// Evidence deliberately has no free-form fields.
type Evidence struct {
	Source      string
	Credential  CredentialRef
	Kind        EvidenceKind
	Observation Observation
	LastUsedAt  *time.Time // nil when no use is recorded
	WindowStart time.Time
	WindowEnd   time.Time
	ObservedAt  time.Time     // when the provider was queried
	MaxLag      time.Duration // known delay of the provider's records
	Coverage    Coverage
}

type EvidenceProvider interface {
	Name() string
	Capabilities() Capabilities
	// Observe is read-only. It must not change anything at the provider.
	Observe(ctx context.Context, req ObservationRequest) (Evidence, error)
}
```

Interpretation rules, enforced by the conformance suite:
- A NotUsed observation with any Coverage other than Full must not be treated as evidence of non-use.
- A provider returns Unknown or Partial coverage when the window exceeds its Retention, or when the window ends within MaxLag of Now.
- Evidence contains no secret values and no free-form text.

### 2. Optional Revoker (versions 0.3 and later, not present in 0.x)
```go
// Not compiled in 0.x. Added only after an ADR approves the revocation
// milestone (see ADR 001, section 6). Lives in a separate package so the
// advisory component cannot import it.
type Revoker interface {
	EvidenceProvider
	Revoke(ctx context.Context, req RevokeRequest) (RevokeResult, error)
}

type RevokeRequest struct {
	Credential     CredentialRef
	ApprovalID     string // reference to a valid, unexpired approval
	EvidenceDigest string // digest of the evidence the approval was granted on
	DryRun         bool
}
```
Revoke must be idempotent. In versions 0.x, no Go file defines this interface or any type implementing it, and a test asserts that.

### 3. Error taxonomy
```go
var (
	ErrTransient         = errors.New("transient provider error")
	ErrRateLimited       = errors.New("provider rate limit")
	ErrUnauthorized      = errors.New("provider denied access")
	ErrNotFound          = errors.New("credential not known to provider")
	ErrUnsupported       = errors.New("evidence kind not supported by provider")
	ErrRetentionExceeded = errors.New("window exceeds provider retention")
	ErrInvalidRequest    = errors.New("invalid observation request")
)

type Error struct {
	Kind       error         // one of the sentinels above
	Provider   string
	Operation  string
	RetryAfter time.Duration // used for ErrTransient and ErrRateLimited
	Cause      error         // sanitised; must not contain secret values
}
```
Callers test with errors.Is. How the reconciler maps kinds (no API change needed):

| Kind | Reconciler behavior |
|------|---------------------|
| ErrTransient, ErrRateLimited | requeue with backoff, honoring RetryAfter |
| ErrUnauthorized | set a provider-access condition, long backoff, no tight retry loop |
| ErrNotFound, ErrRetentionExceeded | evidence is Unknown, never NotUsed |
| ErrUnsupported, ErrInvalidRequest | permanent condition naming the cause; no retry until the resource changes |

Error messages are written for contributors and users (R12): they state what happened and what to do, and link to documentation for any term of art.

### 4. Conformance suite
A shared test package that every provider must pass, whether in-tree or external. Sketch:
```go
// package conformance
func RunConformance(t *testing.T, newProvider func(t *testing.T) provider.EvidenceProvider, fx Fixtures)
```
It checks that:
- the provider is read-only: the fake backend records any mutating call and the count must be zero
- a canary secret value placed in the fixture's credential material never appears in Evidence, error strings, or captured logs
- context cancellation and timeouts are honored
- each failure fixture maps to the right error kind
- results are deterministic with an injected clock
- retention and lag fixtures yield Unknown or Partial, never a confident NotUsed
- Evidence contains only the typed fields

A provider that fails the suite is not accepted.

### 5. Scope boundaries
- This interface covers provider evidence only. Cluster-side signals (workload rollout state, pod start times) are collected inside the controller and are not providers.
- How multiple evidence sources are combined into a recommendation is out of scope here and needs its own ADR.
- Providers run in-process as Go packages in 0.x.

## Consequences
- The interface is small, so providers are cheap to write and review.
- Unknown is a first-class outcome. The operator will often say "not enough evidence", which is correct behavior but may feel unhelpful to users.
- Typed fields mean new evidence kinds need an interface change and an ADR, which is deliberate friction.
- The canary test catches leaks the type system cannot, but only for secrets the fixtures know about.
- The Revoker's absence from 0.x code makes the advisory invariant structural, not just procedural.
- In-process providers share the operator's permissions and failure domain. A buggy provider can crash the manager.
- Provider credentials still live in Secrets in the operator's namespace (ADR 001), and the operator cannot verify their scope at the provider.

## Alternatives
- One interface with a Revoke method that returns "not supported": rejected. Advisory-only would depend on every provider behaving, not on structure.
- Free-form key-value details in Evidence: rejected. It invites secrets and unreviewable output.
- Boolean "in use" result: rejected. It hides completeness and lag, which decide whether the answer is trustworthy.
- Out-of-process providers over gRPC: deferred. Better isolation, but more deployment surface and more ways to fail. Revisit with the revocation milestone.
- Provider logic inside the reconciler with no interface: rejected. It blocks a conformance suite and makes each provider a core change.

## Open questions (resolve on Day 2)
- Which provider is implemented first, and what does it expose as evidence?
- Per-evidence-kind lag and retention values, and how a provider reports them.
- Whether Window belongs in the request or in provider configuration.

## Amendment (Day 2): meaning of ErrNotFound and the conformance package
- ErrNotFound means only that the credential identifier is unknown to the provider. Any other missing thing (a log endpoint, an API path, a disabled audit feature) is reported as ErrUnsupported or ErrInvalidRequest. No error of any kind may produce a confident NotUsed.
- The conformance package is internal/provider/conformance.
- A provider error carries a sentinel Kind, so errors.Is works after the error passes through the redaction package's SanitizeError. Code must map typed errors to these sentinels before wrapping, because SanitizeError deliberately supports errors.Is only.

## Amendment (Day 2): evidence window
- Evidence.WindowEnd is the request's Now minus the provider's MaxLag, and WindowStart is WindowEnd minus the requested Window. A window that ended at Now could never be fully covered when records arrive late, so a provider reports the window it can really answer for.
- Evidence.ObservedAt is the request's Now, never the wall clock, so results are deterministic.
- A NotUsed observation proves non-use only when Coverage is Full (Evidence.IsConfidentNotUsed).
- On an error a provider returns zero Evidence. A cancelled or expired context is reported as an ErrTransient provider error that wraps the context's error, so errors.Is(err, context.Canceled) still works.

## Amendment (Day 2): evidence window
- Evidence.WindowEnd is the request's Now minus the provider's MaxLag, and WindowStart is WindowEnd minus the requested Window. A window that ended at Now could never be fully covered when records arrive late, so a provider reports the window it can really answer for.
- Evidence.ObservedAt is the request's Now, never the wall clock, so results are deterministic.
- A NotUsed observation proves non-use only when Coverage is Full (Evidence.IsConfidentNotUsed).
- On an error a provider returns zero Evidence. A cancelled or expired context is reported as an ErrTransient provider error that wraps the context's error, so errors.Is(err, context.Canceled) still works.
