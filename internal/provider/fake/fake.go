// Package fake is an in-memory provider used as the worked example in
// docs/WRITING_A_PROVIDER.md and as the reference the conformance suite is tested
// against. It talks to no real service.
package fake

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lastseen-operator/lastseen-operator/internal/provider"
	"github.com/lastseen-operator/lastseen-operator/internal/redact"
)

// Name is the provider name the fake reports.
const Name = "fake"

// Mode selects how the fake behaves.
type Mode int

const (
	ModeHealthy Mode = iota
	ModeUsed
	ModeUnauthorized
	ModeTransient
	ModeRateLimited
	ModeUnknownCredential
	ModeEndpointMissing
	ModeHangs
	ModeEchoesCredential
	ModeDelayedRecords
)

var scenarios = map[string]Mode{
	"healthy":            ModeHealthy,
	"used":               ModeUsed,
	"unauthorized":       ModeUnauthorized,
	"transient":          ModeTransient,
	"rate-limited":       ModeRateLimited,
	"unknown-credential": ModeUnknownCredential,
	"endpoint-missing":   ModeEndpointMissing,
	"hangs":              ModeHangs,
	"echoes-credential":  ModeEchoesCredential,
	"delayed-records":    ModeDelayedRecords,
}

// Provider is the fake adapter.
type Provider struct {
	mode   Mode
	secret string // the credential the provider was configured with
	reg    *redact.Registry

	mu  sync.Mutex
	out strings.Builder
}

var _ provider.EvidenceProvider = (*Provider)(nil)

// New returns a fake in the given mode. secret stands for the audit credential the
// real adapter would hold. It is registered for redaction, and an error from
// Register (too short, too repetitive) is returned as is.
func New(mode Mode, secret string) (*Provider, error) {
	reg := redact.NewRegistry()
	if err := reg.Register(secret); err != nil {
		return nil, err
	}
	return &Provider{mode: mode, secret: secret, reg: reg}, nil
}

// ForScenario is New with the mode chosen by name (see the scenarios map).
func ForScenario(name, secret string) (*Provider, error) {
	mode, ok := scenarios[name]
	if !ok {
		return nil, fmt.Errorf("fake: unknown scenario %q", name)
	}
	return New(mode, secret)
}

func (p *Provider) Name() string { return Name }

func (p *Provider) Capabilities() provider.Capabilities {
	return provider.Capabilities{
		Kinds:     []provider.EvidenceKind{provider.KindLastUsed, provider.KindUsageInWindow},
		Retention: 720 * time.Hour,
		MaxLag:    15 * time.Minute,
	}
}

// Mutations is always zero: the fake has no code path that changes anything.
func (p *Provider) Mutations() int { return 0 }

// Output is everything the fake logged. It is already redacted.
func (p *Provider) Output() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.out.String()
}

func (p *Provider) logf(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fmt.Fprintln(&p.out, p.reg.Sanitize(fmt.Sprintf(format, args...)))
}

// fail builds a provider error whose cause is sanitised, and logs it.
func (p *Provider) fail(operation string, kind, cause error, retry time.Duration) error {
	e := provider.NewError(kind, Name, operation, p.reg.SanitizeError(cause))
	e.RetryAfter = retry
	p.logf("%s failed: %v", operation, e)
	return e
}

func (p *Provider) Observe(ctx context.Context, req provider.ObservationRequest) (provider.Evidence, error) {
	if err := ctx.Err(); err != nil {
		return provider.Evidence{}, p.fail("observe", provider.ErrTransient, err, 0)
	}
	if err := req.Validate(); err != nil {
		return provider.Evidence{}, p.fail("observe", provider.ErrInvalidRequest, err, 0)
	}
	caps := p.Capabilities()
	if !slices.Contains(caps.Kinds, req.Kind) {
		return provider.Evidence{}, p.fail("observe", provider.ErrUnsupported, nil, 0)
	}

	switch p.mode {
	case ModeUnauthorized:
		return provider.Evidence{}, p.fail("observe", provider.ErrUnauthorized, nil, 0)
	case ModeTransient:
		return provider.Evidence{}, p.fail("observe", provider.ErrTransient, nil, 5*time.Second)
	case ModeRateLimited:
		return provider.Evidence{}, p.fail("observe", provider.ErrRateLimited, nil, 30*time.Second)
	case ModeUnknownCredential:
		return provider.Evidence{}, p.fail("observe", provider.ErrNotFound, nil, 0)
	case ModeEndpointMissing:
		return provider.Evidence{}, p.fail("observe", provider.ErrUnsupported, nil, 0)
	case ModeHangs:
		<-ctx.Done()
		return provider.Evidence{}, p.fail("observe", provider.ErrTransient, ctx.Err(), 0)
	case ModeEchoesCredential:
		// A real backend sometimes repeats the credential in its error text.
		backend := errors.New("backend rejected the request for credential " + p.secret)
		return provider.Evidence{}, p.fail("observe", provider.ErrUnauthorized, backend, 0)
	}

	if req.Window > caps.Retention {
		return provider.Evidence{}, p.fail("observe", provider.ErrRetentionExceeded, nil, 0)
	}

	end := req.Now.Add(-caps.MaxLag)
	start := end.Add(-req.Window)
	ev := provider.Evidence{
		Source:      Name,
		Credential:  req.Credential,
		Kind:        req.Kind,
		WindowStart: start,
		WindowEnd:   end,
		ObservedAt:  req.Now,
		MaxLag:      caps.MaxLag,
		Coverage:    provider.CoverageFull,
	}
	switch p.mode {
	case ModeUsed:
		used := end.Add(-req.Window / 2)
		ev.Observation = provider.ObsUsed
		ev.LastUsedAt = &used
	case ModeDelayedRecords:
		ev.Observation = provider.ObsNotUsed
		ev.Coverage = provider.CoveragePartial
	default:
		ev.Observation = provider.ObsNotUsed
		if req.Kind == provider.KindLastUsed {
			last := start.Add(-48 * time.Hour)
			ev.LastUsedAt = &last
		}
	}
	p.logf("observed %s over %s: %s", req.Credential.Identifier, req.Window, ev.Observation)
	return ev, nil
}
