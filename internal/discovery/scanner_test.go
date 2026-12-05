package discovery

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func testCtx(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return c
}

func create(t *testing.T, c client.Client, obj client.Object) {
	t.Helper()
	if err := c.Create(testCtx(t), obj); err != nil {
		t.Fatalf("cannot create %T %q: %v", obj, obj.GetName(), err)
	}
}

func newNamespace(t *testing.T, c client.Client) string {
	t.Helper()
	name := fmt.Sprintf("disc-%d", time.Now().UnixNano())
	create(t, c, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})
	return name
}

func template(name string, restart corev1.RestartPolicy, env ...corev1.EnvVar) corev1.PodTemplateSpec {
	return corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name}},
		Spec: corev1.PodSpec{
			RestartPolicy: restart,
			Containers:    []corev1.Container{{Name: "app", Image: "registry.example/app:1", Env: env}},
		},
	}
}

func usesSecret(secretName, key string) corev1.EnvVar {
	return secretKeyEnv("DB_PASSWORD", secretName, key, nil)
}

func createDeployment(t *testing.T, c client.Client, ns, name string, env ...corev1.EnvVar) {
	t.Helper()
	create(t, c, &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
			Template: template(name, "", env...),
		},
	})
}

func createStatefulSet(t *testing.T, c client.Client, ns, name string, env ...corev1.EnvVar) {
	t.Helper()
	create(t, c, &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: appsv1.StatefulSetSpec{
			ServiceName: "svc",
			Selector:    &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
			Template:    template(name, "", env...),
		},
	})
}

func createDaemonSet(t *testing.T, c client.Client, ns, name string, env ...corev1.EnvVar) {
	t.Helper()
	create(t, c, &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: appsv1.DaemonSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
			Template: template(name, "", env...),
		},
	})
}

func createCronJob(t *testing.T, c client.Client, ns, name string, env ...corev1.EnvVar) *batchv1.CronJob {
	t.Helper()
	cj := &batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: batchv1.CronJobSpec{
			Schedule: "*/5 * * * *",
			JobTemplate: batchv1.JobTemplateSpec{
				Spec: batchv1.JobSpec{Template: template(name, corev1.RestartPolicyNever, env...)},
			},
		},
	}
	create(t, c, cj)
	return cj
}

// createJob creates a Job by hand. Envtest runs no controllers, so a CronJob never
// creates one itself. owner may be nil for a standalone Job.
func createJob(t *testing.T, c client.Client, ns, name string, owner *batchv1.CronJob, env ...corev1.EnvVar) {
	t.Helper()
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       batchv1.JobSpec{Template: template(name, corev1.RestartPolicyNever, env...)},
	}
	if owner != nil {
		job.OwnerReferences = []metav1.OwnerReference{{
			APIVersion:         "batch/v1",
			Kind:               "CronJob",
			Name:               owner.Name,
			UID:                owner.UID,
			Controller:         ptr(true),
			BlockOwnerDeletion: ptr(true),
		}}
	}
	create(t, c, job)
}

func newScanner(t *testing.T, c client.Client) (*Scanner, *recordingReader) {
	t.Helper()
	rr := &recordingReader{inner: c, report: func(m string) { t.Error(m) }}
	return &Scanner{Reader: rr}, rr
}

func scan(t *testing.T, s *Scanner, ns, secretName string) Result {
	t.Helper()
	res, err := s.Scan(testCtx(t), ns, secretName)
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	return res
}

func names(res Result) []string {
	out := make([]string, 0, len(res.Consumers))
	for _, c := range res.Consumers {
		out = append(out, c.Kind+"/"+c.Name)
	}
	return out
}

func TestScanFindsEveryKindAndSortsTheResult(t *testing.T) {
	c := testClient(t)
	ns := newNamespace(t, c)
	env := usesSecret(secret, "password")
	createDeployment(t, c, ns, "web", env)
	createStatefulSet(t, c, ns, "db", env)
	createDaemonSet(t, c, ns, "agent", env)
	createCronJob(t, c, ns, "nightly", env)
	createJob(t, c, ns, "migrate", nil, env)
	createDeployment(t, c, ns, "other-app", usesSecret("other-secret", "password"))
	createDeployment(t, c, ns, "plain")

	s, _ := newScanner(t, c)
	res := scan(t, s, ns, secret)

	want := []string{"CronJob/nightly", "DaemonSet/agent", "Deployment/web", "Job/migrate", "StatefulSet/db"}
	if got := names(res); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if res.Truncated {
		t.Error("the result must not be truncated")
	}
	for _, cons := range res.Consumers {
		if cons.Edge != EdgeInferred {
			t.Errorf("%s: edge %q, want %q", cons.Name, cons.Edge, EdgeInferred)
		}
		if !reflect.DeepEqual(cons.ReferenceKinds, []string{RefEnv}) {
			t.Errorf("%s: reference kinds %v", cons.Name, cons.ReferenceKinds)
		}
		wantSchedule := ""
		if cons.Kind == KindCronJob {
			wantSchedule = "*/5 * * * *"
		}
		if cons.Schedule != wantSchedule {
			t.Errorf("%s: schedule %q, want %q", cons.Name, cons.Schedule, wantSchedule)
		}
	}
}

func TestScanStaysInTheNamespace(t *testing.T) {
	c := testClient(t)
	nsA, nsB := newNamespace(t, c), newNamespace(t, c)
	createDeployment(t, c, nsA, "web-a", usesSecret(secret, "password"))
	createDeployment(t, c, nsB, "web-b", usesSecret(secret, "password"))

	s, rr := newScanner(t, c)
	res := scan(t, s, nsA, secret)
	if got := names(res); !reflect.DeepEqual(got, []string{"Deployment/web-a"}) {
		t.Fatalf("got %v", got)
	}
	if ns := rr.namespaces(); len(ns) != 1 || !ns[nsA] {
		t.Fatalf("lists were made in %v, want only %q", ns, nsA)
	}
}

func TestScanFoldsJobsIntoTheirCronJob(t *testing.T) {
	c := testClient(t)

	t.Run("baseline: a standalone Job is kept next to the CronJob", func(t *testing.T) {
		ns := newNamespace(t, c)
		env := usesSecret(secret, "password")
		createCronJob(t, c, ns, "nightly", env)
		createJob(t, c, ns, "nightly-001", nil, env)
		s, _ := newScanner(t, c)
		if got := names(scan(t, s, ns, secret)); !reflect.DeepEqual(got, []string{"CronJob/nightly", "Job/nightly-001"}) {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("a Job owned by a matching CronJob, using the secret the same way, is folded", func(t *testing.T) {
		ns := newNamespace(t, c)
		env := usesSecret(secret, "password")
		cj := createCronJob(t, c, ns, "nightly", env)
		createJob(t, c, ns, "nightly-001", cj, env)
		s, _ := newScanner(t, c)
		if got := names(scan(t, s, ns, secret)); !reflect.DeepEqual(got, []string{"CronJob/nightly"}) {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("stale template: a Job is kept when its CronJob no longer references the secret", func(t *testing.T) {
		ns := newNamespace(t, c)
		cj := createCronJob(t, c, ns, "nightly", usesSecret("other-secret", "password"))
		createJob(t, c, ns, "nightly-001", cj, usesSecret(secret, "password"))
		s, _ := newScanner(t, c)
		if got := names(scan(t, s, ns, secret)); !reflect.DeepEqual(got, []string{"Job/nightly-001"}) {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("a Job that uses a different key than its CronJob is kept", func(t *testing.T) {
		ns := newNamespace(t, c)
		cj := createCronJob(t, c, ns, "nightly", usesSecret(secret, "password-new"))
		createJob(t, c, ns, "nightly-001", cj, usesSecret(secret, "password-old"))
		s, _ := newScanner(t, c)
		if got := names(scan(t, s, ns, secret)); !reflect.DeepEqual(got, []string{"CronJob/nightly", "Job/nightly-001"}) {
			t.Fatalf("got %v", got)
		}
	})
}

func TestScanPaginates(t *testing.T) {
	c := testClient(t)
	ns := newNamespace(t, c)
	for i := 0; i < 5; i++ {
		createDeployment(t, c, ns, fmt.Sprintf("web-%d", i), usesSecret(secret, "password"))
	}
	s, rr := newScanner(t, c)
	s.PageSize = 2
	res := scan(t, s, ns, secret)
	if len(res.Consumers) != 5 {
		t.Fatalf("got %d consumers, want 5: %v", len(res.Consumers), names(res))
	}
	calls := rr.callsFor("DeploymentList")
	if len(calls) < 3 {
		t.Fatalf("expected at least 3 pages of 2 for 5 Deployments, got %d List calls", len(calls))
	}
	for _, call := range calls {
		if call.limit != 2 {
			t.Errorf("a page used limit %d, want 2", call.limit)
		}
	}
	if !calls[len(calls)-1].continued {
		t.Error("the last page must have been read with a continue token")
	}
}

func TestScanCapsTheNumberOfConsumers(t *testing.T) {
	c := testClient(t)
	ns := newNamespace(t, c)
	for i := 0; i < 5; i++ {
		createDeployment(t, c, ns, fmt.Sprintf("web-%d", i), usesSecret(secret, "password"))
	}

	// Baseline: a limit equal to the number of matches returns everything, not truncated.
	s, _ := newScanner(t, c)
	s.MaxConsumers = 5
	if res := scan(t, s, ns, secret); len(res.Consumers) != 5 || res.Truncated {
		t.Fatalf("baseline: got %d consumers, truncated=%v", len(res.Consumers), res.Truncated)
	}
	// Fault: only the limit changes.
	s, _ = newScanner(t, c)
	s.MaxConsumers = 3
	res := scan(t, s, ns, secret)
	if len(res.Consumers) != 3 || !res.Truncated {
		t.Fatalf("got %d consumers, truncated=%v; want 3 and true", len(res.Consumers), res.Truncated)
	}
}

func TestScanRejectsBadInput(t *testing.T) {
	c := testClient(t)
	s, rr := newScanner(t, c)
	ctx := testCtx(t)

	if _, err := s.Scan(ctx, "", secret); !errors.Is(err, ErrNamespaceRequired) {
		t.Errorf("an empty namespace: got %v", err)
	}
	if _, err := s.Scan(ctx, "team-a", ""); !errors.Is(err, ErrSecretNameRequired) {
		t.Errorf("an empty Secret name: got %v", err)
	}
	if n := len(rr.callsFor("")); n != 0 {
		t.Errorf("bad input must not reach the API server, but %d List calls were made", n)
	}
	if _, err := (&Scanner{}).Scan(ctx, "team-a", secret); err == nil {
		t.Error("a Scanner without a Reader must fail")
	}
}

func TestScanFailsClosedOnAnError(t *testing.T) {
	failing := &Scanner{Reader: failingReader{}}
	res, err := failing.Scan(testCtx(t), "team-a", secret)
	if err == nil {
		t.Fatal("a List error must be returned")
	}
	if len(res.Consumers) != 0 || res.Truncated {
		t.Errorf("an error must come with an empty result: %+v", res)
	}
}

type failingReader struct{}

func (failingReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return errors.New("get failed")
}

func (failingReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return errors.New("list failed")
}

// Known limit, pinned so a change is deliberate: bare Pods are not scanned
// (docs/THREAT_MODEL.md).
func TestKnownLimitBarePodsAreNotScanned(t *testing.T) {
	c := testClient(t)
	ns := newNamespace(t, c)
	createDeployment(t, c, ns, "web", usesSecret(secret, "password"))
	tpl := template("bare", "", usesSecret(secret, "password"))
	create(t, c, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "bare", Namespace: ns}, Spec: tpl.Spec})

	s, _ := newScanner(t, c)
	if got := names(scan(t, s, ns, secret)); !reflect.DeepEqual(got, []string{"Deployment/web"}) {
		t.Fatalf("got %v; bare Pods are expected to be invisible to the scanner", got)
	}
}
