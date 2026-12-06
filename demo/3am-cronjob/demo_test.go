// Package demo holds the CI test for the 3am-cronjob demo manifests.
package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/yaml"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/lastseen-operator/lastseen-operator/internal/cli"
)

const (
	demoNamespace = "lastseen-demo"
	oldSecret     = "db-creds-v1" //nolint:gosec // Secret object name only, not a credential
	newSecret     = "db-creds-v2" //nolint:gosec // Secret object name only, not a credential
	cronJobName   = "nightly-reconciler"
	testToken     = "ephemeral-test-token"
)

func loadManifest(t *testing.T, name string, into any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(".", name)) //nolint:gosec // test reads checked-in demo manifest
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	jsonBytes, err := yaml.ToJSON(raw)
	if err != nil {
		t.Fatalf("convert %s to JSON: %v", name, err)
	}
	if err := json.Unmarshal(jsonBytes, into); err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
}

func newSecretObject(name string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: demoNamespace},
		Data:       map[string][]byte{"password": []byte(testToken)},
	}
}

func newScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatalf("register client-go scheme: %v", err)
	}
	return scheme
}

func runScan(t *testing.T, c client.Reader) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	opts := cli.ScanOptions{
		Namespace: demoNamespace,
		Secret:    oldSecret,
		CheckKeys: true,
		Output:    "text",
		Timeout:   15 * time.Second,
	}
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	code = cli.Execute(context.Background(), opts, c, now, &out, &errOut)
	return code, out.String(), errOut.String()
}

func assertContains(t *testing.T, haystack, needle string) {
	t.Helper()
	if !strings.Contains(haystack, needle) {
		t.Errorf("output does not contain %q\n--- output ---\n%s", needle, haystack)
	}
}

func assertNoSafeClaim(t *testing.T, combined string) {
	t.Helper()
	if strings.Contains(strings.ToLower(combined), "safe") {
		t.Errorf("output contains the word \"safe\"; Lastseen must not make safety claims\n--- output ---\n%s", combined)
	}
}

func assertNoSecretValue(t *testing.T, combined string) {
	t.Helper()
	if strings.Contains(combined, testToken) {
		t.Errorf("output leaks the secret value %q (zero-secret boundary, ADR-005)", testToken)
	}
}

func TestThreeAMCronJobDemo(t *testing.T) {
	var (
		ns      corev1.Namespace
		deploy  appsv1.Deployment
		cronOld batchv1.CronJob
		cronNew batchv1.CronJob
	)
	loadManifest(t, "namespace.yaml", &ns)
	loadManifest(t, "deployment-api.yaml", &deploy)
	loadManifest(t, "cronjob-nightly.yaml", &cronOld)
	loadManifest(t, "cronjob-nightly-migrated.yaml", &cronNew)

	c := fake.NewClientBuilder().
		WithScheme(newScheme(t)).
		WithObjects(&ns, &deploy, &cronOld, newSecretObject(oldSecret), newSecretObject(newSecret)).
		Build()

	// Step A: pre-migration. The CronJob still references db-creds-v1.
	code, stdout, stderr := runScan(t, c)
	combined := stdout + stderr
	if code != cli.ExitFindings {
		t.Fatalf("Step A: exit code = %d, want %d (cli.ExitFindings)\n%s", code, cli.ExitFindings, combined)
	}
	assertContains(t, stdout, "Result: ConsumersFound")
	assertContains(t, stdout, "CronJob "+cronJobName)
	assertContains(t, stdout, "Scan complete: yes")
	assertContains(t, stdout, "Status: Complete")
	assertContains(t, stdout, "LS-CONSUMER-UNROLLED")
	assertNoSafeClaim(t, combined)
	assertNoSecretValue(t, combined)

	// Step B: migrate. Update the existing object so resourceVersion is preserved.
	var live batchv1.CronJob
	key := client.ObjectKey{Namespace: demoNamespace, Name: cronJobName}
	if err := c.Get(context.Background(), key, &live); err != nil {
		t.Fatalf("Step B: get CronJob: %v", err)
	}
	live.Spec = cronNew.Spec
	if err := c.Update(context.Background(), &live); err != nil {
		t.Fatalf("Step B: update CronJob: %v", err)
	}

	// Step C: post-migration. No remaining references to db-creds-v1.
	code, stdout, stderr = runScan(t, c)
	combined = stdout + stderr
	if code != cli.ExitOK {
		t.Fatalf("Step C: exit code = %d, want %d (cli.ExitOK)\n%s", code, cli.ExitOK, combined)
	}
	assertContains(t, stdout, "Result: NoKnownConsumers")
	assertContains(t, stdout, "No known consumers found. This is not a claim that revoking will cause no harm.")
	assertNoSafeClaim(t, combined)
	assertNoSecretValue(t, combined)
}

// TestManifestsContainNoSecrets keeps secret material out of git (ADR-005).
func TestManifestsContainNoSecrets(t *testing.T) {
	files, err := filepath.Glob("*.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no demo manifests found (err=%v)", err)
	}
	for _, name := range files {
		raw, err := os.ReadFile(name) //nolint:gosec // test reads checked-in demo manifest
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			for _, banned := range []string{"kind: Secret", "data:", "stringData:"} {
				if strings.HasPrefix(trimmed, banned) {
					t.Errorf("%s:%d contains %q; demo Secrets must be created at runtime by run.sh", name, i+1, banned)
				}
			}
		}
	}
}
