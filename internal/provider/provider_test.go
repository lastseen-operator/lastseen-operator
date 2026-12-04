package provider

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func validEvidence() Evidence {
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	return Evidence{
		Source:      "test",
		Credential:  CredentialRef{Provider: "test", Identifier: "app_user"},
		Kind:        KindUsageInWindow,
		Observation: ObsNotUsed,
		WindowStart: start,
		WindowEnd:   end,
		ObservedAt:  end.Add(15 * time.Minute),
		MaxLag:      15 * time.Minute,
		Coverage:    CoverageFull,
	}
}

func TestValidAcceptsGoodEvidence(t *testing.T) {
	if err := validEvidence().Valid(); err != nil {
		t.Fatalf("the baseline must be valid: %v", err)
	}
	used := validEvidence()
	inside := used.WindowStart.Add(time.Minute)
	used.Observation, used.LastUsedAt = ObsUsed, &inside
	if err := used.Valid(); err != nil {
		t.Errorf("Used with a use inside the window: %v", err)
	}
	old := validEvidence()
	before := old.WindowStart.Add(-time.Hour)
	old.LastUsedAt = &before
	if err := old.Valid(); err != nil {
		t.Errorf("NotUsed with an older use: %v", err)
	}
	unknown := validEvidence()
	unknown.Observation, unknown.Coverage = ObsUnknown, CoveragePartial
	if err := unknown.Valid(); err != nil {
		t.Errorf("Unknown with Partial coverage: %v", err)
	}
}

func TestValidRejectsSingleFaults(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Evidence)
	}{
		{"no source", func(e *Evidence) { e.Source = "" }},
		{"no identifier", func(e *Evidence) { e.Credential.Identifier = "" }},
		{"unknown kind", func(e *Evidence) { e.Kind = "Other" }},
		{"unknown observation", func(e *Evidence) { e.Observation = "Maybe" }},
		{"unknown coverage", func(e *Evidence) { e.Coverage = "Most" }},
		{"no ObservedAt", func(e *Evidence) { e.ObservedAt = time.Time{} }},
		{"reversed window", func(e *Evidence) { e.WindowStart, e.WindowEnd = e.WindowEnd, e.WindowStart }},
		{"negative lag", func(e *Evidence) { e.MaxLag = -time.Second }},
		{"Used without LastUsedAt", func(e *Evidence) { e.Observation = ObsUsed }},
		{"Used before the window", func(e *Evidence) {
			t := e.WindowStart.Add(-time.Minute)
			e.Observation, e.LastUsedAt = ObsUsed, &t
		}},
		{"NotUsed with a use inside the window", func(e *Evidence) {
			t := e.WindowStart.Add(time.Minute)
			e.LastUsedAt = &t
		}},
		{"Unknown with Full coverage", func(e *Evidence) { e.Observation = ObsUnknown }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := validEvidence()
			tc.mutate(&e)
			if e.Valid() == nil {
				t.Fatal("expected the evidence to be invalid")
			}
		})
	}
}

func TestIsConfidentNotUsed(t *testing.T) {
	cases := []struct {
		observation Observation
		coverage    Coverage
		want        bool
	}{
		{ObsNotUsed, CoverageFull, true},
		{ObsNotUsed, CoveragePartial, false},
		{ObsNotUsed, CoverageUnknown, false},
		{ObsUsed, CoverageFull, false},
		{ObsUnknown, CoveragePartial, false},
	}
	for _, tc := range cases {
		e := Evidence{Observation: tc.observation, Coverage: tc.coverage}
		if got := e.IsConfidentNotUsed(); got != tc.want {
			t.Errorf("%s/%s: got %v, want %v", tc.observation, tc.coverage, got, tc.want)
		}
	}
	if !(Evidence{}).IsZero() || validEvidence().IsZero() {
		t.Error("IsZero is wrong")
	}
}

func TestRequestValidate(t *testing.T) {
	good := ObservationRequest{
		Credential: CredentialRef{Identifier: "app_user"}, Kind: KindLastUsed,
		Window: time.Hour, Now: time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
	}
	if err := good.Validate(); err != nil {
		t.Fatalf("the baseline must be valid: %v", err)
	}
	faults := map[string]func(*ObservationRequest){
		"identifier": func(r *ObservationRequest) { r.Credential.Identifier = "" },
		"kind":       func(r *ObservationRequest) { r.Kind = "" },
		"window":     func(r *ObservationRequest) { r.Window = 0 },
		"time":       func(r *ObservationRequest) { r.Now = time.Time{} },
	}
	for name, mutate := range faults {
		r := good
		mutate(&r)
		if r.Validate() == nil {
			t.Errorf("a request with a bad %s must be rejected", name)
		}
	}
}

func TestErrorKindsCauseAndText(t *testing.T) {
	cause := errors.New("backend detail that must not be printed")
	e := NewError(ErrNotFound, "demo", "observe", cause)
	if !errors.Is(e, ErrNotFound) || !errors.Is(e, cause) {
		t.Error("errors.Is must find both the kind and the cause")
	}
	if errors.Is(e, ErrTransient) {
		t.Error("the error must not match an unrelated kind")
	}
	if strings.Contains(e.Error(), "backend detail") {
		t.Error("Error() must never print the cause")
	}
	if NewError(ErrTransient, "demo", "observe", nil).Unwrap()[0] != ErrTransient {
		t.Error("Unwrap must return the kind first")
	}
	limited := NewError(ErrRateLimited, "demo", "observe", nil)
	limited.RetryAfter = 30 * time.Second
	if d, ok := RetryAfter(limited); !ok || d != 30*time.Second {
		t.Error("RetryAfter must return the delay")
	}
	if _, ok := RetryAfter(errors.New("plain")); ok {
		t.Error("RetryAfter must report false for other errors")
	}
}
