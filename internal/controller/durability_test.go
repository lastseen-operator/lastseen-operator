package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
)

type durabilityFakeSampler struct {
	ev SessionEvidence
}

func (s *durabilityFakeSampler) Sample(_ context.Context, _ SampleRequest) (SessionEvidence, error) {
	return s.ev, nil
}

type durabilityFakeRegistry struct {
	sampler SessionSampler
}

func (r *durabilityFakeRegistry) SamplerFor(_ context.Context, _ *securityv1alpha1.ProviderConfig) (SessionSampler, error) {
	return r.sampler, nil
}

func newDurabilityFixture(t *testing.T, now time.Time) (client.Client, *runtime.Scheme, types.NamespacedName) {
	t.Helper()

	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme,
		appsv1.AddToScheme,
		batchv1.AddToScheme,
		securityv1alpha1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatalf("add scheme: %v", err)
		}
	}

	const (
		ns         = "payments"
		secretName = "app-db-secret" //nolint:gosec // fixture Secret name only
		crName     = "rotate-app-db"
		pcName     = "pg-prod"
	)

	distAt := metav1.NewTime(now.Add(-20 * time.Minute))
	rolledAt := metav1.NewTime(now.Add(-15 * time.Minute))
	startedAt := metav1.NewTime(now.Add(-16 * time.Minute))
	replicas := int32(1)
	isCtrl := true

	deploy := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "api",
			Namespace:  ns,
			UID:        types.UID("deploy-uid-1"),
			Generation: 1,
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "api"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "api"}},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name:  "api",
						Image: "example/api:v1",
						Env: []corev1.EnvVar{{
							Name: "DB_PASS",
							ValueFrom: &corev1.EnvVarSource{
								SecretKeyRef: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: secretName},
									Key:                  "password",
								},
							},
						}},
					}},
				},
			},
		},
		Status: appsv1.DeploymentStatus{
			ObservedGeneration: 1,
			Replicas:           1,
			UpdatedReplicas:    1,
			ReadyReplicas:      1,
			AvailableReplicas:  1,
			Conditions: []appsv1.DeploymentCondition{
				{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionTrue},
				{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionTrue, Reason: "NewReplicaSetAvailable"},
			},
		},
	}

	rs := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "api-rs-1",
			Namespace:   ns,
			UID:         types.UID("rs-uid-1"),
			Annotations: map[string]string{"deployment.kubernetes.io/revision": "1"},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1",
				Kind:       "Deployment",
				Name:       deploy.Name,
				UID:        deploy.UID,
				Controller: &isCtrl,
			}},
		},
	}

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "api-pod-1",
			Namespace: ns,
			Labels:    map[string]string{"app": "api"},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1",
				Kind:       "ReplicaSet",
				Name:       rs.Name,
				UID:        rs.UID,
				Controller: &isCtrl,
			}},
		},
		Spec: deploy.Spec.Template.Spec,
		Status: corev1.PodStatus{
			Phase:     corev1.PodRunning,
			PodIP:     "10.244.1.10",
			StartTime: &startedAt,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "api",
				Ready: true,
				State: corev1.ContainerState{
					Running: &corev1.ContainerStateRunning{StartedAt: startedAt},
				},
			}},
		},
	}

	pc := &securityv1alpha1.ProviderConfig{
		ObjectMeta: metav1.ObjectMeta{Name: pcName},
		Spec: securityv1alpha1.ProviderConfigSpec{
			Type: securityv1alpha1.ProviderTypePostgreSQL,
			Postgresql: &securityv1alpha1.PostgresqlConfig{
				Host: "pg.internal", Port: 5432, Database: "app", SSLMode: "verify-full",
			},
			AdminSecretRef: securityv1alpha1.AdminSecretRef{
				Name: "pg-audit", UsernameKey: "user", PasswordKey: "pass",
			},
			AllowedNamespaces: []string{ns},
		},
		Status: securityv1alpha1.ProviderConfigStatus{
			Conditions: []metav1.Condition{{
				Type:   providerReadyCondition,
				Status: metav1.ConditionTrue,
				Reason: "Ready",
			}},
		},
	}

	cr := &securityv1alpha1.CredentialRotation{
		ObjectMeta: metav1.ObjectMeta{
			Name:       crName,
			Namespace:  ns,
			Generation: 1,
		},
		Spec: securityv1alpha1.CredentialRotationSpec{
			TargetSecretRef: securityv1alpha1.SecretNameRef{Name: secretName},
			ProviderRef:     securityv1alpha1.ProviderRef{Name: pcName},
			Target:          securityv1alpha1.Target{Identity: "app_old"},
			RevocationPolicy: &securityv1alpha1.RevocationPolicy{
				MinObservationWindow: "10m",
				ScheduleSlackPercent: 150,
			},
			DistributedAt: &distAt,
		},
		Status: securityv1alpha1.CredentialRotationStatus{
			Phase:         securityv1alpha1.PhaseObserving,
			StartedAt:     &distAt,
			DistributedAt: &distAt,
			RolledAt:      &rolledAt,
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&securityv1alpha1.CredentialRotation{}, &securityv1alpha1.ProviderConfig{}).
		WithObjects(deploy, rs, pod, pc, cr).
		Build()

	return cl, scheme, types.NamespacedName{Namespace: ns, Name: crName}
}

func newFreshReconciler(
	cl client.Client, scheme *runtime.Scheme, sampler SessionSampler, now time.Time,
) *CredentialRotationReconciler {
	return &CredentialRotationReconciler{
		Client:     cl,
		Scheme:     scheme,
		APIReader:  cl,
		RESTMapper: meta.NewDefaultRESTMapper(nil),
		Providers:  &durabilityFakeRegistry{sampler: sampler},
		Now:        func() time.Time { return now },
	}
}

func summaryContains(cr *securityv1alpha1.CredentialRotation, substr string) bool {
	if cr.Status.EvidenceSummary == nil {
		return false
	}
	for _, item := range cr.Status.EvidenceSummary.Items {
		if strings.Contains(string(item), substr) {
			return true
		}
	}
	return false
}

func hasReasonCode(cr *securityv1alpha1.CredentialRotation, code string) bool {
	if cr.Status.GateVerdict == nil {
		return false
	}
	for _, r := range cr.Status.GateVerdict.Reasons {
		if r.Code == code {
			return true
		}
	}
	return false
}

func TestReconcileSIGKILLDetectsSamplingGap(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	cl, scheme, key := newDurabilityFixture(t, t0)
	clean := &durabilityFakeSampler{ev: SessionEvidence{PreflightOK: true, CoverageComplete: true}}

	// Reconciler 1 runs cleanly at t0 in PhaseObserving.
	r1 := newFreshReconciler(cl, scheme, clean, t0)
	res, err := r1.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	if err != nil {
		t.Fatalf("r1 reconcile: %v", err)
	}
	if res.RequeueAfter != sampleInterval {
		t.Fatalf("observing requeue = %v, want %v", res.RequeueAfter, sampleInterval)
	}

	// Simulate SIGKILL: fresh reconciler struct wakes up 45s later (> 2 * 15s).
	r2 := newFreshReconciler(cl, scheme, clean, t0.Add(45*time.Second))
	if _, err := r2.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("r2 reconcile: %v", err)
	}

	var got securityv1alpha1.CredentialRotation
	if err := cl.Get(context.Background(), key, &got); err != nil {
		t.Fatalf("get CR: %v", err)
	}
	if got.Status.GateVerdict == nil || got.Status.GateVerdict.Decision != securityv1alpha1.GateDecision("Blocked") {
		t.Fatalf("want Blocked after sampling gap, got %+v", got.Status.GateVerdict)
	}
	if !hasReasonCode(&got, "EvidenceUnavailable") || !summaryContains(&got, "Missing evidence: SAMPLING_GAP") {
		t.Fatalf("expected SAMPLING_GAP in status, reasons=%+v summary=%+v",
			got.Status.GateVerdict.Reasons, got.Status.EvidenceSummary)
	}

	// Subsequent normal reconcile 15s later on another fresh reconciler must still remember the gap.
	r3 := newFreshReconciler(cl, scheme, clean, t0.Add(60*time.Second))
	if _, err := r3.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("r3 reconcile: %v", err)
	}
	if err := cl.Get(context.Background(), key, &got); err != nil {
		t.Fatalf("get CR after r3: %v", err)
	}
	if got.Status.GateVerdict.Decision != securityv1alpha1.GateDecision("Blocked") ||
		!summaryContains(&got, "Missing evidence: SAMPLING_GAP") {
		t.Fatalf("sampling gap was forgotten across reconcile: verdict=%+v summary=%+v",
			got.Status.GateVerdict, got.Status.EvidenceSummary)
	}
}

func TestReconcileSIGKILLPreservesPriorSighting(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	cl, scheme, key := newDurabilityFixture(t, t0)

	// Reconciler 1 observes a transient old-credential session at t0.
	seen := &durabilityFakeSampler{ev: SessionEvidence{
		PreflightOK:          true,
		CoverageComplete:     true,
		ActiveOldSessions:    1,
		UnattributedSessions: 1,
	}}
	r1 := newFreshReconciler(cl, scheme, seen, t0)
	if _, err := r1.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("r1 reconcile: %v", err)
	}

	// Simulate SIGKILL: fresh reconciler runs 15s later (no gap), and the transient
	// session has disconnected so pg_stat_activity now reports 0 sessions.
	clean := &durabilityFakeSampler{ev: SessionEvidence{PreflightOK: true, CoverageComplete: true}}
	r2 := newFreshReconciler(cl, scheme, clean, t0.Add(15*time.Second))
	if _, err := r2.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("r2 reconcile: %v", err)
	}

	var got securityv1alpha1.CredentialRotation
	if err := cl.Get(context.Background(), key, &got); err != nil {
		t.Fatalf("get CR: %v", err)
	}
	if got.Status.GateVerdict == nil || got.Status.GateVerdict.Decision != securityv1alpha1.GateDecision("Blocked") {
		t.Fatalf("transient sighting before SIGKILL must remain Blocked, got %+v", got.Status.GateVerdict)
	}
	if !hasReasonCode(&got, "OldCredentialActive") || !hasReasonCode(&got, "UnattributedClient") {
		t.Fatalf("expected OldCredentialActive and UnattributedClient to be carried forward, got %+v",
			got.Status.GateVerdict.Reasons)
	}
	if !summaryContains(&got, "Old credential sighting: lastSeenAt=2026-12-09T12:00:00Z") {
		t.Fatalf("expected durable sighting timestamp in EvidenceSummary, got %+v", got.Status.EvidenceSummary)
	}
	if len(got.Status.EvidenceSummary.Items) > maxStatusItems {
		t.Fatalf("EvidenceSummary exceeded %d items: %d", maxStatusItems, len(got.Status.EvidenceSummary.Items))
	}
}

func TestReconcileNormalObservingIntervalHasNoGap(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	cl, scheme, key := newDurabilityFixture(t, t0)
	clean := &durabilityFakeSampler{ev: SessionEvidence{PreflightOK: true, CoverageComplete: true}}

	r1 := newFreshReconciler(cl, scheme, clean, t0)
	if _, err := r1.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("r1 reconcile: %v", err)
	}

	// Fresh reconciler runs exactly 15s later: within 2 * sampleInterval -> no gap.
	r2 := newFreshReconciler(cl, scheme, clean, t0.Add(sampleInterval))
	if _, err := r2.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("r2 reconcile: %v", err)
	}

	var got securityv1alpha1.CredentialRotation
	if err := cl.Get(context.Background(), key, &got); err != nil {
		t.Fatalf("get CR: %v", err)
	}
	if summaryContains(&got, "SAMPLING_GAP") {
		t.Fatalf("unexpected SAMPLING_GAP on normal 15s cadence: %+v", got.Status.EvidenceSummary)
	}
}
