/*
Copyright 2026 The Lastseen Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
	"github.com/lastseen-operator/lastseen-operator/internal/discovery"
	"github.com/lastseen-operator/lastseen-operator/internal/provider"
	"github.com/lastseen-operator/lastseen-operator/internal/provider/fake"
	"github.com/lastseen-operator/lastseen-operator/internal/redact"
	"github.com/lastseen-operator/lastseen-operator/internal/verdict"
)

const (
	day5aTargetSecret = "app-db-credentials"           //nolint:gosec // fixture Secret name only, not a credential
	day5aAdminSecret  = "lastseen-audit"               //nolint:gosec // fixture Secret name only, not a credential
	day5aCanaryDSN    = "super-secret-dsn-password"    //nolint:gosec // fixture canary, not a credential
	day5aPanicText    = "panic-canary-text-7421"       //nolint:gosec // fixture canary, not a credential
	day5aCanaryName   = "canary-secret-value-9"        //nolint:gosec // fixture canary, not a credential
	day5aIdentity     = "app_user"                     // non-secret database role name
	day5aWindow       = "10m"                          // minObservationWindow used by every fixture
	day5aGroupESO     = discovery.ExternalSecretGroup  // external-secrets.io
	day5aKindESO      = discovery.ExternalSecretKind   // ExternalSecret
	day5aImage        = "registry.invalid/day5a/app:1" // never pulled: envtest runs no kubelet
	day5aPodIP        = "10.0.0.5"                     // fixture pod IP
	day5aBlocked      = securityv1alpha1.GateDecision(verdict.DecisionBlocked)
	day5aSafe         = securityv1alpha1.GateDecision(verdict.DecisionSafeToRevoke)
)

// ---- test doubles -------------------------------------------------------

type day5aClock struct{ t time.Time }

func (c *day5aClock) Now() time.Time          { return c.t }
func (c *day5aClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

// day5aAdapter bridges internal/provider/fake to the controller's seam. It is
// both the ProviderRegistry and the SessionSampler. The fake knows only
// "used / not used" and coverage, so ObsUsed becomes one active old session.
type day5aAdapter struct{ prov *fake.Provider }

func (a *day5aAdapter) SamplerFor(context.Context, *securityv1alpha1.ProviderConfig) (SessionSampler, error) {
	return a, nil
}

func (a *day5aAdapter) Sample(c context.Context, req SampleRequest) (SessionEvidence, error) {
	ev, err := a.prov.Observe(c, provider.ObservationRequest{
		Credential: provider.CredentialRef{Provider: fake.Name, Identifier: req.Identity},
		Kind:       provider.KindUsageInWindow,
		Window:     req.Window,
		Now:        req.Now,
	})
	if err != nil {
		return SessionEvidence{}, err
	}
	out := SessionEvidence{PreflightOK: true, CoverageComplete: ev.Coverage == provider.CoverageFull}
	if ev.Observation == provider.ObsUsed {
		out.ActiveOldSessions = 1
	}
	if ev.Observation == provider.ObsUnknown {
		out.CoverageComplete = false
	}
	return out, nil
}

// day5aPanicSampler panics with a canary string, to prove recovery and that the
// panic text never reaches status or Events.
type day5aPanicSampler struct{}

func (s *day5aPanicSampler) SamplerFor(context.Context, *securityv1alpha1.ProviderConfig) (SessionSampler, error) {
	return s, nil
}

func (s *day5aPanicSampler) Sample(context.Context, SampleRequest) (SessionEvidence, error) {
	panic(day5aPanicText)
}

// day5aESOReader serves one ExternalSecret that writes the target Secret. Every
// other read goes to the real API server. The ExternalSecret CRD is not
// installed in envtest, so a real read would fail.
type day5aESOReader struct {
	client.Reader
	namespace string
	secret    string
}

func (e *day5aESOReader) List(c context.Context, list client.ObjectList, opts ...client.ListOption) error {
	ul, ok := list.(*unstructured.UnstructuredList)
	if !ok || ul.GroupVersionKind().Group != day5aGroupESO {
		return e.Reader.List(c, list, opts...)
	}
	var lo client.ListOptions
	lo.ApplyOptions(opts)
	if lo.Namespace != "" && lo.Namespace != e.namespace {
		ul.Items = nil
		return nil
	}
	ul.Items = []unstructured.Unstructured{{Object: map[string]any{
		"apiVersion": day5aGroupESO + "/v1",
		"kind":       day5aKindESO,
		"metadata":   map[string]any{"name": "es-producer", "namespace": e.namespace},
		"spec":       map[string]any{"target": map[string]any{"name": e.secret}},
	}}}
	return nil
}

func day5aESOMapper() meta.RESTMapper {
	gv := schema.GroupVersion{Group: day5aGroupESO, Version: "v1"}
	m := meta.NewDefaultRESTMapper([]schema.GroupVersion{gv})
	m.Add(gv.WithKind(day5aKindESO), meta.RESTScopeNamespace)
	return m
}

// ---- fixtures -------------------------------------------------------------

func day5aPtr[T any](v T) *T { return &v }

func day5aHealthy() ProviderRegistry {
	prov, err := fake.New(fake.ModeHealthy, day5aCanaryDSN)
	Expect(err).NotTo(HaveOccurred())
	return &day5aAdapter{prov: prov}
}

func day5aNewNamespace() string {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "day5a-"}}
	Expect(k8sClient.Create(ctx, ns)).To(Succeed())
	return ns.Name
}

// day5aNewProviderConfig creates a cluster-scoped ProviderConfig and, when
// ready is true, sets Ready=True through the status subresource.
func day5aNewProviderConfig(allowed []string, ready bool) string {
	pc := &securityv1alpha1.ProviderConfig{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "pc-day5a-"},
		Spec: securityv1alpha1.ProviderConfigSpec{
			Type: securityv1alpha1.ProviderTypePostgreSQL,
			Postgresql: &securityv1alpha1.PostgresqlConfig{
				Host: "db.example.internal", Port: 5432, Database: "app", SSLMode: "require",
			},
			AdminSecretRef: securityv1alpha1.AdminSecretRef{
				Name: day5aAdminSecret, UsernameKey: "username", PasswordKey: "password",
			},
			AllowedNamespaces: allowed,
		},
	}
	Expect(k8sClient.Create(ctx, pc)).To(Succeed())
	DeferCleanup(func() {
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, pc))).To(Succeed())
	})
	if ready {
		meta.SetStatusCondition(&pc.Status.Conditions, metav1.Condition{
			Type: "Ready", Status: metav1.ConditionTrue, Reason: "Validated", Message: "Fixture is ready.",
			LastTransitionTime: metav1.Now(),
		})
		Expect(k8sClient.Status().Update(ctx, pc)).To(Succeed())
	}
	return pc.Name
}

func day5aNewRotation(ns, providerName string, distributedAt time.Time) *securityv1alpha1.CredentialRotation {
	cr := &securityv1alpha1.CredentialRotation{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "rot-", Namespace: ns},
		Spec: securityv1alpha1.CredentialRotationSpec{
			TargetSecretRef:  securityv1alpha1.SecretNameRef{Name: day5aTargetSecret},
			ProviderRef:      securityv1alpha1.ProviderRef{Name: providerName},
			Target:           securityv1alpha1.Target{Identity: day5aIdentity},
			RevocationPolicy: &securityv1alpha1.RevocationPolicy{MinObservationWindow: day5aWindow},
			DistributedAt:    &metav1.Time{Time: distributedAt},
		},
	}
	Expect(k8sClient.Create(ctx, cr)).To(Succeed())
	return cr
}

func day5aPodSpec() corev1.PodSpec {
	return corev1.PodSpec{Containers: []corev1.Container{{
		Name:  "app",
		Image: day5aImage,
		Env: []corev1.EnvVar{{
			Name: "DB_URL",
			ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: day5aTargetSecret},
				Key:                  "url",
			}},
		}},
	}}}
}

// day5aNewWorkload fabricates what the missing kube-controller-manager would
// create: a Deployment that references the target Secret, its ReplicaSet and
// one Running Pod whose container started at startedAt.
func day5aNewWorkload(ns, name string, startedAt time.Time) *appsv1.Deployment {
	labels := map[string]string{"app": name}
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: appsv1.DeploymentSpec{
			Replicas: day5aPtr(int32(1)),
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       day5aPodSpec(),
			},
		},
	}
	Expect(k8sClient.Create(ctx, dep)).To(Succeed())
	dep.Status = appsv1.DeploymentStatus{
		ObservedGeneration: dep.Generation,
		Replicas:           1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1,
	}
	Expect(k8sClient.Status().Update(ctx, dep)).To(Succeed())

	rs := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name: name + "-7d9f", Namespace: ns, Labels: labels,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1", Kind: "Deployment", Name: dep.Name, UID: dep.UID,
				Controller: day5aPtr(true), BlockOwnerDeletion: day5aPtr(true),
			}},
		},
		Spec: appsv1.ReplicaSetSpec{
			Replicas: day5aPtr(int32(1)),
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       day5aPodSpec(),
			},
		},
	}
	Expect(k8sClient.Create(ctx, rs)).To(Succeed())

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: name + "-7d9f-x1", Namespace: ns, Labels: labels,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1", Kind: "ReplicaSet", Name: rs.Name, UID: rs.UID,
				Controller: day5aPtr(true), BlockOwnerDeletion: day5aPtr(true),
			}},
		},
		Spec: day5aPodSpec(),
	}
	Expect(k8sClient.Create(ctx, pod)).To(Succeed())
	started := metav1.NewTime(startedAt)
	pod.Status = corev1.PodStatus{
		Phase:     corev1.PodRunning,
		PodIP:     day5aPodIP,
		PodIPs:    []corev1.PodIP{{IP: day5aPodIP}},
		StartTime: &started,
		Conditions: []corev1.PodCondition{{
			Type: corev1.PodReady, Status: corev1.ConditionTrue,
		}},
		ContainerStatuses: []corev1.ContainerStatus{{
			Name: "app", Image: day5aImage, Ready: true,
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: started}},
		}},
	}
	Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
	return dep
}

// ---- helpers ----------------------------------------------------------------

func day5aReconcile(r *CredentialRotationReconciler, cr *securityv1alpha1.CredentialRotation) ctrl.Result {
	res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cr)})
	Expect(err).NotTo(HaveOccurred())
	return res
}

func day5aFetch(cr *securityv1alpha1.CredentialRotation) *securityv1alpha1.CredentialRotation {
	var got securityv1alpha1.CredentialRotation
	Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(cr), &got)).To(Succeed())
	return &got
}

func day5aReasonCodes(cr *securityv1alpha1.CredentialRotation) []string {
	Expect(cr.Status.GateVerdict).NotTo(BeNil())
	codes := make([]string, 0, len(cr.Status.GateVerdict.Reasons))
	for _, r := range cr.Status.GateVerdict.Reasons {
		codes = append(codes, r.Code)
	}
	return codes
}

func day5aEvidenceText(cr *securityv1alpha1.CredentialRotation) string {
	var b strings.Builder
	if cr.Status.EvidenceSummary != nil {
		for _, it := range cr.Status.EvidenceSummary.Items {
			b.WriteString(string(it))
			b.WriteString("\n")
		}
	}
	return b.String()
}

func day5aStatusJSON(cr *securityv1alpha1.CredentialRotation) string {
	b, err := json.Marshal(cr.Status)
	Expect(err).NotTo(HaveOccurred())
	return string(b)
}

// day5aDrain empties the recorder without ever blocking.
func day5aDrain(rec *events.FakeRecorder) string {
	var out []string
	for {
		select {
		case ev := <-rec.Events:
			out = append(out, ev)
		default:
			return strings.Join(out, "\n")
		}
	}
}

// day5aExpectBlockedFor asserts the fail-closed shape for evidence problems.
func day5aExpectBlockedFor(cr *securityv1alpha1.CredentialRotation, wantText string) {
	Expect(cr.Status.GateVerdict).NotTo(BeNil())
	Expect(cr.Status.GateVerdict.Decision).To(Equal(day5aBlocked))
	Expect(day5aReasonCodes(cr)).To(ContainElement("EvidenceUnavailable"))
	Expect(day5aEvidenceText(cr)).To(ContainSubstring(wantText))
}

// day5aExpectAdvisoryOnly is the R10 check: Revocable and Revoked are unreachable.
func day5aExpectAdvisoryOnly(cr *securityv1alpha1.CredentialRotation) {
	Expect(cr.Status.Phase).NotTo(Equal(securityv1alpha1.PhaseRevocable))
	Expect(cr.Status.Phase).NotTo(Equal(securityv1alpha1.PhaseRevoked))
}

// ---- specs ----------------------------------------------------------------

var _ = Describe("CredentialRotation reconcile pipeline (Day 5A)", func() {
	var (
		t0       time.Time
		clock    *day5aClock
		recorder *events.FakeRecorder
		redactor *redact.Registry
	)

	BeforeEach(func() {
		t0 = time.Now().UTC().Truncate(time.Second)
		clock = &day5aClock{t: t0}
		recorder = events.NewFakeRecorder(16)
		redactor = redact.NewRegistry()
	})

	newReconciler := func(reg ProviderRegistry, shadow bool) *CredentialRotationReconciler {
		return &CredentialRotationReconciler{
			Client:     k8sClient,
			Scheme:     scheme.Scheme,
			APIReader:  k8sClient, // an uncached client reads straight from the API server
			RESTMapper: meta.NewDefaultRESTMapper(nil),
			Providers:  reg,
			Recorder:   recorder,
			Redactor:   redactor,
			Shadow:     shadow,
			Now:        clock.Now,
		}
	}

	Context("when provider evidence cannot be trusted (C5, fail closed)", func() {
		It("blocks, requeues in 30s and warns when the ProviderConfig is missing", func() {
			ns := day5aNewNamespace()
			cr := day5aNewRotation(ns, "pc-day5a-does-not-exist", t0.Add(-time.Hour))
			r := newReconciler(day5aHealthy(), true)

			res := day5aReconcile(r, cr)

			Expect(res.RequeueAfter).To(Equal(30 * time.Second))
			got := day5aFetch(cr)
			day5aExpectBlockedFor(got, "ProviderConfig was not found")
			Expect(day5aDrain(recorder)).To(ContainSubstring("Warning"))
			day5aExpectAdvisoryOnly(got)
		})

		It("blocks when the namespace is not in allowedNamespaces (confused-deputy guard)", func() {
			ns := day5aNewNamespace()
			pcName := day5aNewProviderConfig([]string{"some-other-namespace"}, true)
			cr := day5aNewRotation(ns, pcName, t0.Add(-time.Hour))
			r := newReconciler(day5aHealthy(), true)

			day5aReconcile(r, cr)

			day5aExpectBlockedFor(day5aFetch(cr), "not allowed to use the ProviderConfig")
		})

		It("blocks when the ProviderConfig is not Ready", func() {
			ns := day5aNewNamespace()
			pcName := day5aNewProviderConfig([]string{ns}, false)
			cr := day5aNewRotation(ns, pcName, t0.Add(-time.Hour))
			r := newReconciler(day5aHealthy(), true)

			day5aReconcile(r, cr)

			day5aExpectBlockedFor(day5aFetch(cr), "ProviderConfig is not Ready")
		})
	})

	Context("when a workload still runs the old credential", func() {
		It("blocks with ConsumerUnrolled and does not start the window", func() {
			ns := day5aNewNamespace()
			pcName := day5aNewProviderConfig([]string{ns}, true)
			cr := day5aNewRotation(ns, pcName, t0.Add(-time.Hour))
			// The container started two hours ago, before distribution.
			day5aNewWorkload(ns, "web", t0.Add(-2*time.Hour))
			r := newReconciler(day5aHealthy(), true)

			day5aReconcile(r, cr)

			got := day5aFetch(cr)
			Expect(got.Status.GateVerdict).NotTo(BeNil())
			Expect(got.Status.GateVerdict.Decision).To(Equal(day5aBlocked))
			Expect(day5aReasonCodes(got)).To(ContainElement("ConsumerUnrolled"))
			Expect(got.Status.DiscoveredConsumers).To(HaveLen(1))
			Expect(got.Status.DiscoveredConsumers[0].Name).To(Equal("web"))
			Expect(got.Status.DiscoveredConsumers[0].RolledToNewCredential).To(BeFalse())
			Expect(got.Status.RolledAt).To(BeNil())
			day5aExpectAdvisoryOnly(got)
		})
	})

	Context("when every workload rolled and sessions are clean", func() {
		It("observes first, then reports SafeToRevoke after the window and stays advisory", func() {
			ns := day5aNewNamespace()
			pcName := day5aNewProviderConfig([]string{ns}, true)
			cr := day5aNewRotation(ns, pcName, t0.Add(-time.Hour))
			// The container started 30 minutes ago, after distribution.
			day5aNewWorkload(ns, "web", t0.Add(-30*time.Minute))
			r := newReconciler(day5aHealthy(), true)

			day5aReconcile(r, cr)

			first := day5aFetch(cr)
			Expect(first.Status.RolledAt).NotTo(BeNil())
			Expect(first.Status.Phase).To(Equal(securityv1alpha1.PhaseObserving))
			Expect(first.Status.GateVerdict.Decision).To(Equal(day5aBlocked))
			Expect(day5aReasonCodes(first)).To(ContainElement("WindowNotElapsed"))
			Expect(day5aReasonCodes(first)).NotTo(ContainElement("ConsumerUnrolled"))

			for step := 0; step < 60; step++ { // 15m in 15s sample ticks (no sampling gap)
				clock.Advance(15 * time.Second)
				day5aReconcile(r, cr)
			}

			second := day5aFetch(cr)
			Expect(second.Status.GateVerdict.Decision).To(Equal(day5aSafe))
			Expect(second.Status.GateVerdict.Confidence).To(Equal(securityv1alpha1.GateConfidence(verdict.ConfidenceHigh)))
			Expect(second.Status.GateVerdict.Reasons).To(BeEmpty())
			Expect(second.Status.Phase).To(Equal(securityv1alpha1.PhaseObserving))
			day5aExpectAdvisoryOnly(second)
		})
	})

	Context("when an ExternalSecret writes the target Secret", func() {
		It("sets SecretExternallyManaged=True and blocks with ExternallyManaged", func() {
			ns := day5aNewNamespace()
			pcName := day5aNewProviderConfig([]string{ns}, true)
			cr := day5aNewRotation(ns, pcName, t0.Add(-time.Hour))
			r := newReconciler(day5aHealthy(), true)
			r.APIReader = &day5aESOReader{Reader: k8sClient, namespace: ns, secret: day5aTargetSecret}
			r.RESTMapper = day5aESOMapper()

			day5aReconcile(r, cr)

			got := day5aFetch(cr)
			Expect(meta.IsStatusConditionTrue(got.Status.Conditions, "SecretExternallyManaged")).To(BeTrue())
			Expect(got.Status.GateVerdict.Decision).To(Equal(day5aBlocked))
			Expect(day5aReasonCodes(got)).To(ContainElement("ExternallyManaged"))
			day5aExpectAdvisoryOnly(got)
		})
	})

	Context("in shadow mode (ADR-010)", func() {
		It("records an observation, leaves the Deployment untouched and redacts canaries (ADR-005)", func() {
			Expect(redactor.Register(day5aCanaryName)).To(Succeed())
			ns := day5aNewNamespace()
			pcName := day5aNewProviderConfig([]string{ns}, true)
			cr := day5aNewRotation(ns, pcName, t0.Add(-time.Hour))
			// The workload name contains the canary, and it is unrolled, so
			// its name reaches the ConsumerUnrolled evidence text.
			depName := "web-" + day5aCanaryName
			day5aNewWorkload(ns, depName, t0.Add(-2*time.Hour))
			var before appsv1.Deployment
			Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: depName}, &before)).To(Succeed())
			r := newReconciler(day5aHealthy(), true)

			day5aReconcile(r, cr)

			got := day5aFetch(cr)
			Expect(meta.IsStatusConditionTrue(got.Status.Conditions, "ShadowMode")).To(BeTrue())
			evs := day5aDrain(recorder)
			Expect(evs).To(ContainSubstring("ShadowVerdict"))
			Expect(evs).To(ContainSubstring("Shadow-mode observation (nothing is changed)"))
			Expect(evs).NotTo(ContainSubstring(day5aCanaryName))

			Expect(day5aReasonCodes(got)).To(ContainElement("ConsumerUnrolled"))
			var messages []string
			for _, reason := range got.Status.GateVerdict.Reasons {
				messages = append(messages, reason.Message)
			}
			text := strings.Join(messages, "\n") + "\n" + day5aEvidenceText(got)
			Expect(text).NotTo(ContainSubstring(day5aCanaryName))
			Expect(text).To(ContainSubstring(redact.Marker))

			var after appsv1.Deployment
			Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: depName}, &after)).To(Succeed())
			Expect(after.ResourceVersion).To(Equal(before.ResourceVersion))
			Expect(after.Generation).To(Equal(before.Generation))
			day5aExpectAdvisoryOnly(got)
		})
	})

	Context("when the sampler fails (ADR-005)", func() {
		expectNoLeak := func(cr *securityv1alpha1.CredentialRotation, secrets ...string) {
			day5aExpectBlockedFor(cr, "Provider sampling failed")
			evs := day5aDrain(recorder)
			status := day5aStatusJSON(cr)
			for _, s := range secrets {
				Expect(status).NotTo(ContainSubstring(s))
				Expect(evs).NotTo(ContainSubstring(s))
			}
			day5aExpectAdvisoryOnly(cr)
		}

		It("recovers from a panic and leaks none of the panic text", func() {
			ns := day5aNewNamespace()
			pcName := day5aNewProviderConfig([]string{ns}, true)
			cr := day5aNewRotation(ns, pcName, t0.Add(-time.Hour))
			r := newReconciler(&day5aPanicSampler{}, true)

			day5aReconcile(r, cr)

			expectNoLeak(day5aFetch(cr), day5aPanicText)
		})

		It("fails closed when the provider echoes the credential in its error", func() {
			ns := day5aNewNamespace()
			pcName := day5aNewProviderConfig([]string{ns}, true)
			cr := day5aNewRotation(ns, pcName, t0.Add(-time.Hour))
			prov, err := fake.New(fake.ModeEchoesCredential, day5aCanaryDSN)
			Expect(err).NotTo(HaveOccurred())
			r := newReconciler(&day5aAdapter{prov: prov}, true)

			day5aReconcile(r, cr)

			expectNoLeak(day5aFetch(cr), day5aCanaryDSN)
			Expect(prov.Output()).NotTo(ContainSubstring(day5aCanaryDSN))
		})
	})

	Context("when spec.keyMapping is configured", func() {
		It("blocks a rolled Deployment referencing oldKeyField, allows after migration to newKeyField, and reverts if oldKeyField reappears", func() {
			ns := day5aNewNamespace()
			pcName := day5aNewProviderConfig([]string{ns}, true)

			r := newReconciler(day5aHealthy(), false)

			dist := clock.Now()
			cr := &securityv1alpha1.CredentialRotation{
				ObjectMeta: metav1.ObjectMeta{GenerateName: "rot-", Namespace: ns},
				Spec: securityv1alpha1.CredentialRotationSpec{
					TargetSecretRef: securityv1alpha1.SecretNameRef{Name: day5aTargetSecret},
					KeyMapping: &securityv1alpha1.KeyMapping{
						OldKeyField: "OLD_PASSWORD",
						NewKeyField: "NEW_PASSWORD",
					},
					ProviderRef:      securityv1alpha1.ProviderRef{Name: pcName},
					Target:           securityv1alpha1.Target{Identity: day5aIdentity},
					RevocationPolicy: &securityv1alpha1.RevocationPolicy{MinObservationWindow: day5aWindow},
					DistributedAt:    &metav1.Time{Time: dist},
				},
			}
			Expect(k8sClient.Create(ctx, cr)).To(Succeed())

			depName := "api-key-mapped"
			dep := &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: depName},
				Spec: appsv1.DeploymentSpec{
					Replicas: day5aPtr(int32(1)),
					Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": depName}},
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": depName}},
						Spec: corev1.PodSpec{Containers: []corev1.Container{{
							Name:  "app",
							Image: day5aImage,
							Env: []corev1.EnvVar{{
								Name: "DB_PASS",
								ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: day5aTargetSecret},
									Key:                  "OLD_PASSWORD",
								}},
							}},
						}}},
					},
				},
			}
			Expect(k8sClient.Create(ctx, dep)).To(Succeed())

			rs := &appsv1.ReplicaSet{
				ObjectMeta: metav1.ObjectMeta{
					Name: depName + "-rs1", Namespace: ns, Labels: map[string]string{"app": depName},
					OwnerReferences: []metav1.OwnerReference{{
						APIVersion: "apps/v1", Kind: "Deployment", Name: dep.Name, UID: dep.UID, Controller: day5aPtr(true),
					}},
				},
				Spec: appsv1.ReplicaSetSpec{
					Replicas: day5aPtr(int32(1)),
					Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": depName}},
					Template: dep.Spec.Template,
				},
			}
			Expect(k8sClient.Create(ctx, rs)).To(Succeed())

			clock.Advance(time.Minute)
			pod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: ns,
					Name:      depName + "-pod-1",
					Labels:    map[string]string{"app": depName},
					OwnerReferences: []metav1.OwnerReference{{
						APIVersion: "apps/v1", Kind: "ReplicaSet", Name: rs.Name, UID: rs.UID, Controller: day5aPtr(true),
					}},
				},
				Spec: dep.Spec.Template.Spec,
			}
			Expect(k8sClient.Create(ctx, pod)).To(Succeed())
			nowPod := metav1.NewTime(clock.Now())
			pod.Status = corev1.PodStatus{
				Phase:      corev1.PodRunning,
				PodIP:      day5aPodIP,
				PodIPs:     []corev1.PodIP{{IP: day5aPodIP}},
				StartTime:  &nowPod,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
				ContainerStatuses: []corev1.ContainerStatus{{
					Name: "app", Image: day5aImage, Ready: true,
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: nowPod}},
				}},
			}
			Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())

			dep.Status = appsv1.DeploymentStatus{
				ObservedGeneration: dep.Generation,
				Replicas:           1,
				UpdatedReplicas:    1,
				ReadyReplicas:      1,
				AvailableReplicas:  1,
			}
			Expect(k8sClient.Status().Update(ctx, dep)).To(Succeed())

			day5aReconcile(r, cr)
			got := day5aFetch(cr)
			Expect(got.Status.GateVerdict.Decision).To(Equal(day5aBlocked))
			Expect(day5aReasonCodes(got)).To(ContainElement("OldKeyReferenced"))

			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(dep), dep)).To(Succeed())
			dep.Spec.Template.Spec.Containers[0].Env[0].ValueFrom.SecretKeyRef.Key = "NEW_PASSWORD"
			Expect(k8sClient.Update(ctx, dep)).To(Succeed())
			dep.Status.ObservedGeneration = dep.Generation
			Expect(k8sClient.Status().Update(ctx, dep)).To(Succeed())

			Expect(k8sClient.Delete(ctx, pod)).To(Succeed())
			clock.Advance(time.Minute)
			pod2 := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: ns,
					Name:      depName + "-pod-2",
					Labels:    map[string]string{"app": depName},
					OwnerReferences: []metav1.OwnerReference{{
						APIVersion: "apps/v1", Kind: "ReplicaSet", Name: rs.Name, UID: rs.UID, Controller: day5aPtr(true),
					}},
				},
				Spec: dep.Spec.Template.Spec,
			}
			Expect(k8sClient.Create(ctx, pod2)).To(Succeed())
			nowPod2 := metav1.NewTime(clock.Now())
			pod2.Status = corev1.PodStatus{
				Phase:      corev1.PodRunning,
				PodIP:      day5aPodIP,
				PodIPs:     []corev1.PodIP{{IP: day5aPodIP}},
				StartTime:  &nowPod2,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
				ContainerStatuses: []corev1.ContainerStatus{{
					Name: "app", Image: day5aImage, Ready: true,
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: nowPod2}},
				}},
			}
			Expect(k8sClient.Status().Update(ctx, pod2)).To(Succeed())

			day5aReconcile(r, cr)
			for step := 0; step < 60; step++ {
				clock.Advance(15 * time.Second)
				day5aReconcile(r, cr)
			}
			got = day5aFetch(cr)
			Expect(got.Status.GateVerdict.Decision).To(Equal(day5aSafe))

			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(dep), dep)).To(Succeed())
			dep.Spec.Template.Spec.Containers[0].Env[0].ValueFrom.SecretKeyRef.Key = "OLD_PASSWORD"
			Expect(k8sClient.Update(ctx, dep)).To(Succeed())
			dep.Status.ObservedGeneration = dep.Generation
			Expect(k8sClient.Status().Update(ctx, dep)).To(Succeed())

			day5aReconcile(r, cr)
			got = day5aFetch(cr)
			Expect(got.Status.GateVerdict.Decision).To(Equal(day5aBlocked))
			Expect(day5aReasonCodes(got)).To(ContainElement("OldKeyReferenced"))
		})
	})

	Context("Manager status-patch predicate", func() {
		It("does not re-trigger Reconcile when Status().Patch updates evaluatedAt", func() {
			ns := "lastseen-pred-check"
			Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})).To(Succeed())

			mgr, err := ctrl.NewManager(cfg, ctrl.Options{
				Scheme:  k8sClient.Scheme(),
				Metrics: metricsserver.Options{BindAddress: "0"},
			})
			Expect(err).NotTo(HaveOccurred())

			base := &CredentialRotationReconciler{
				Client:    mgr.GetClient(),
				APIReader: mgr.GetAPIReader(),
				Scheme:    mgr.GetScheme(),
				Recorder:  events.NewFakeRecorder(16),
			}
			// Wrap SetupWithManager's reconciler via a thin counting wrapper on the same manager
			Expect(base.SetupWithManager(mgr)).To(Succeed())

			// Add a secondary watch counter on CredentialRotation events using the same predicates
			// or measure status-triggered reconciles via resourceVersion transitions.
			mgrCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = mgr.Start(mgrCtx)
			}()
			defer func() {
				cancel()
				<-done
			}()

			Expect(mgr.GetCache().WaitForCacheSync(mgrCtx)).To(BeTrue())

			cr := &securityv1alpha1.CredentialRotation{
				ObjectMeta: metav1.ObjectMeta{Name: "pred-rot", Namespace: ns},
				Spec: securityv1alpha1.CredentialRotationSpec{
					TargetSecretRef: securityv1alpha1.SecretNameRef{Name: "db-creds"},
					ProviderRef:     securityv1alpha1.ProviderRef{Name: "pg"},
					Target:          securityv1alpha1.Target{Identity: "app_old"},
				},
			}
			Expect(k8sClient.Create(ctx, cr)).To(Succeed())

			Eventually(func() bool {
				var cur securityv1alpha1.CredentialRotation
				if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(cr), &cur); err != nil {
					return false
				}
				return cur.Status.GateVerdict != nil
			}, 5*time.Second, 25*time.Millisecond).Should(BeTrue())

			var afterFirst securityv1alpha1.CredentialRotation
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(cr), &afterFirst)).To(Succeed())
			rv1 := afterFirst.ResourceVersion
			_ = reconcile.Result{}

			// Wait 400ms (much shorter than failClosedRequeue=5s): without GenerationChangedPredicate,
			// the status patch immediately re-enqueues Reconcile and bumps ResourceVersion again.
			time.Sleep(400 * time.Millisecond)
			var afterWait securityv1alpha1.CredentialRotation
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(cr), &afterWait)).To(Succeed())
			Expect(afterWait.ResourceVersion).To(Equal(rv1))
		})
	})
})
