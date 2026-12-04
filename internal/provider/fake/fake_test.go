package fake_test

import (
	"testing"
	"time"

	"github.com/lastseen-operator/lastseen-operator/internal/provider"
	"github.com/lastseen-operator/lastseen-operator/internal/provider/conformance"
	"github.com/lastseen-operator/lastseen-operator/internal/provider/fake"
)

// canary is a fake value used only by tests.
const canary = "canary-5f3a9c1e-AUDIT-secret"

// fixture shows how an adapter author connects an adapter to the suite.
func fixture() conformance.Fixture {
	return conformance.Fixture{
		New: func(s conformance.Scenario) (provider.EvidenceProvider, conformance.Backend) {
			p, err := fake.ForScenario(string(s), canary)
			if err != nil {
				panic(err)
			}
			return p, p
		},
		Canary:     canary,
		Credential: provider.CredentialRef{Provider: fake.Name, Identifier: "app_user", Scope: "test"},
		Now:        time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
	}
}

func TestFakePassesTheConformanceSuite(t *testing.T) {
	conformance.Run(t, fixture())
}

func TestEveryScenarioIsKnownToTheFake(t *testing.T) {
	for _, s := range conformance.AllScenarios() {
		if _, err := fake.ForScenario(string(s), canary); err != nil {
			t.Errorf("scenario %q: %v", s, err)
		}
	}
	if _, err := fake.ForScenario("no-such-scenario", canary); err == nil {
		t.Error("an unknown scenario must be an error")
	}
}

func TestTheFakeRefusesAWeakCredential(t *testing.T) {
	if _, err := fake.New(fake.ModeHealthy, "short"); err == nil {
		t.Fatal("a credential that cannot be redacted must be refused")
	}
}
