// Package provider defines the read-only interface the operator uses to ask a
// credential provider whether a credential is still in use (docs/adr/004).
//
// Nothing in this package can change anything at a provider.
package provider

import (
	"context"
	"errors"
	"time"
)

// CredentialRef identifies a credential without any secret material.
type CredentialRef struct {
	Provider   string // provider name
	Identifier string // non-secret identifier, for example a database role
	Scope      string // optional account, project or tenant
}

// EvidenceKind is the question being asked.
type EvidenceKind string

const (
	KindLastUsed      EvidenceKind = "LastUsed"
	KindUsageInWindow EvidenceKind = "UsageInWindow"
)

// Observation is what the provider's records show.
type Observation string

const (
	ObsUsed    Observation = "Used"
	ObsNotUsed Observation = "NotUsed"
	ObsUnknown Observation = "Unknown"
)

// Coverage says how complete the provider's records are for the window.
type Coverage string

const (
	CoverageFull    Coverage = "Full"
	CoveragePartial Coverage = "Partial"
	CoverageUnknown Coverage = "Unknown"
)

// Capabilities describes what a provider can answer.
type Capabilities struct {
	Kinds     []EvidenceKind
	Retention time.Duration // longest lookback the provider can answer; zero if unknown
	MaxLag    time.Duration // typical delay before usage appears in its records
}

// ObservationRequest is one question. Now is injected so tests are deterministic.
type ObservationRequest struct {
	Credential CredentialRef
	Kind       EvidenceKind
	Window     time.Duration
	Now        time.Time
}

// Validate reports a malformed request. The messages are fixed text.
func (r ObservationRequest) Validate() error {
	switch {
	case r.Credential.Identifier == "":
		return errors.New("the credential identifier is empty")
	case r.Kind == "":
		return errors.New("the evidence kind is empty")
	case r.Window <= 0:
		return errors.New("the window must be longer than zero")
	case r.Now.IsZero():
		return errors.New("the request has no time")
	}
	return nil
}

// Evidence deliberately has no free-form fields, so no secret or provider text can ride along.
type Evidence struct {
	Source      string
	Credential  CredentialRef
	Kind        EvidenceKind
	Observation Observation
	LastUsedAt  *time.Time // nil when no use is recorded
	WindowStart time.Time
	WindowEnd   time.Time
	ObservedAt  time.Time
	MaxLag      time.Duration
	Coverage    Coverage
}

// IsZero reports whether e is the empty value that errors must come with.
func (e Evidence) IsZero() bool {
	return e.Source == "" && e.Credential == (CredentialRef{}) && e.Kind == "" &&
		e.Observation == "" && e.LastUsedAt == nil && e.WindowStart.IsZero() &&
		e.WindowEnd.IsZero() && e.ObservedAt.IsZero() && e.MaxLag == 0 && e.Coverage == ""
}

// IsConfidentNotUsed is true only when the provider saw no use AND its records
// are complete for the window. Partial or unknown coverage proves nothing.
func (e Evidence) IsConfidentNotUsed() bool {
	return e.Observation == ObsNotUsed && e.Coverage == CoverageFull
}

// Valid checks that the evidence is internally consistent. The messages are fixed text.
func (e Evidence) Valid() error {
	switch {
	case e.Source == "":
		return errors.New("evidence has no source")
	case e.Credential.Identifier == "":
		return errors.New("evidence has no credential identifier")
	case e.Kind != KindLastUsed && e.Kind != KindUsageInWindow:
		return errors.New("evidence has an unknown kind")
	case e.Observation != ObsUsed && e.Observation != ObsNotUsed && e.Observation != ObsUnknown:
		return errors.New("evidence has an unknown observation")
	case e.Coverage != CoverageFull && e.Coverage != CoveragePartial && e.Coverage != CoverageUnknown:
		return errors.New("evidence has an unknown coverage")
	case e.ObservedAt.IsZero():
		return errors.New("evidence has no ObservedAt time")
	case !e.WindowEnd.After(e.WindowStart):
		return errors.New("the evidence window must end after it starts")
	case e.MaxLag < 0:
		return errors.New("evidence has a negative MaxLag")
	}
	switch e.Observation {
	case ObsUsed:
		if e.LastUsedAt == nil || e.LastUsedAt.Before(e.WindowStart) || e.LastUsedAt.After(e.WindowEnd) {
			return errors.New("a Used observation needs LastUsedAt inside the window")
		}
	case ObsNotUsed:
		if e.LastUsedAt != nil && !e.LastUsedAt.Before(e.WindowStart) {
			return errors.New("a NotUsed observation cannot have a use inside the window")
		}
	case ObsUnknown:
		if e.Coverage == CoverageFull {
			return errors.New("an Unknown observation cannot have Full coverage")
		}
	}
	return nil
}

// EvidenceProvider is read-only. Observe must not change anything at the provider.
//
// On any error it returns zero Evidence. A context that is cancelled or expired
// is reported as an ErrTransient error that wraps the context's error.
type EvidenceProvider interface {
	Name() string
	Capabilities() Capabilities
	Observe(ctx context.Context, req ObservationRequest) (Evidence, error)
}
