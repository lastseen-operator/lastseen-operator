package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
)

func TestReport(t *testing.T) {
	now := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	rotation := func(evaluated time.Time) *securityv1alpha1.CredentialRotation {
		at, first := metav1.NewTime(evaluated), metav1.NewTime(now.Add(-time.Hour))
		return &securityv1alpha1.CredentialRotation{
			ObjectMeta: metav1.ObjectMeta{Name: "safe-rot", Namespace: testNS},
			Status: securityv1alpha1.CredentialRotationStatus{
				Phase:           securityv1alpha1.PhaseObserving,
				FirstEligibleAt: &first,
				GateVerdict: &securityv1alpha1.GateVerdict{
					Decision: "SafeToRevoke", Confidence: "High", EvaluatedAt: &at,
				},
			},
		}
	}
	s := runtime.NewScheme()
	if err := securityv1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, output, want string
		evaluated          time.Time
		exit               int
	}{
		{"fresh", outputTable, "no known blockers since 2026-01-02T09:00:00Z", now, ExitOK},
		{"stale", outputTable, "older than 5m", now.Add(-time.Hour), ExitFindings},
		{"json", outputJSON, `"schemaVersion": "lastseen.verdict/v1"`, now, ExitOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := fake.NewClientBuilder().WithScheme(s).WithObjects(rotation(tc.evaluated)).Build()
			var stdout, stderr bytes.Buffer
			opts := ReportOptions{Namespace: testNS, Output: tc.output}
			code := ExecuteReport(context.Background(), opts, r, now, &stdout, &stderr)
			if code != tc.exit || !strings.Contains(stdout.String(), tc.want) {
				t.Fatalf("exit=%d stderr=%s stdout:\n%s", code, stderr.String(), stdout.String())
			}
			assertNoSafe(t, stdout.String(), stderr.String(), reportUsage)
		})
	}
}
