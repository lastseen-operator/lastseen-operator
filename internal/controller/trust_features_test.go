package controller

import (
	"context"
	"encoding/json"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
)

// trustSampler reports a clean, fully covered sample with a settable session count.
type trustSampler struct{ active int }

func (s *trustSampler) SamplerFor(context.Context, *securityv1alpha1.ProviderConfig) (SessionSampler, error) {
	return s, nil
}

func (s *trustSampler) Sample(context.Context, SampleRequest) (SessionEvidence, error) {
	return SessionEvidence{PreflightOK: true, CoverageComplete: true, ActiveOldSessions: s.active}, nil
}

var _ = Describe("Trust features (Phase 5)", func() {
	var (
		t0    time.Time
		clock *day5aClock
	)

	BeforeEach(func() {
		t0 = time.Now().UTC().Truncate(time.Second)
		clock = &day5aClock{t: t0}
	})

	newReconciler := func(reg ProviderRegistry) *CredentialRotationReconciler {
		return &CredentialRotationReconciler{
			Client:     k8sClient,
			Scheme:     scheme.Scheme,
			APIReader:  k8sClient,
			RESTMapper: meta.NewDefaultRESTMapper(nil),
			Providers:  reg,
			Recorder:   events.NewFakeRecorder(128),
			Shadow:     true,
			Now:        clock.Now,
		}
	}

	healthyRotation := func() (*securityv1alpha1.CredentialRotation, string) {
		ns := day5aNewNamespace()
		pc := day5aNewProviderConfig([]string{ns}, true)
		day5aNewWorkload(ns, "web", t0.Add(-30*time.Minute))
		return day5aNewRotation(ns, pc, t0.Add(-time.Hour)), pc
	}

	tick := func(r *CredentialRotationReconciler, cr *securityv1alpha1.CredentialRotation, n int) {
		for range n {
			clock.Advance(sampleInterval)
			day5aReconcile(r, cr)
		}
	}

	expectCondition := func(
		cr *securityv1alpha1.CredentialRotation, t string, s metav1.ConditionStatus, reason string,
	) {
		GinkgoHelper()
		c := meta.FindStatusCondition(cr.Status.Conditions, t)
		Expect(c).NotTo(BeNil(), t)
		Expect(c.Status).To(Equal(s), t)
		Expect(c.Reason).To(Equal(reason), t)
	}

	It("admits status.firstEligibleAt and still admits status without it", func() {
		cr := day5aNewRotation(day5aNewNamespace(), "pc-none", t0)

		cr.Status.Phase = securityv1alpha1.PhaseObserving
		Expect(k8sClient.Status().Update(ctx, cr)).To(Succeed())
		Expect(day5aFetch(cr).Status.FirstEligibleAt).To(BeNil())

		got := day5aFetch(cr)
		at := metav1.NewTime(t0)
		got.Status.FirstEligibleAt = &at
		Expect(k8sClient.Status().Update(ctx, got)).To(Succeed())
		stored := day5aFetch(cr).Status.FirstEligibleAt
		Expect(stored).NotTo(BeNil())
		Expect(stored.Time.Equal(t0)).To(BeTrue())
	})

	It("keeps firstEligibleAt across ticks, clears it on a blocker and sets kstatus conditions", func() {
		cr, _ := healthyRotation()
		sampler := &trustSampler{}
		r := newReconciler(sampler)

		day5aReconcile(r, cr)
		got := day5aFetch(cr)
		Expect(got.Status.FirstEligibleAt).To(BeNil())
		expectCondition(got, condTypeReady, metav1.ConditionTrue, "VerdictEvaluated")
		expectCondition(got, condTypeReconciling, metav1.ConditionTrue, "Observing")
		expectCondition(got, condTypeStalled, metav1.ConditionFalse, "NotStalled")

		tick(r, cr, 40) // the 10m window ends on the 40th tick
		got = day5aFetch(cr)
		Expect(got.Status.GateVerdict.Decision).To(Equal(day5aSafe))
		Expect(got.Status.FirstEligibleAt).NotTo(BeNil())
		first := got.Status.FirstEligibleAt.DeepCopy()
		expectCondition(got, condTypeReady, metav1.ConditionTrue, "VerdictEvaluated")
		expectCondition(got, condTypeReconciling, metav1.ConditionFalse, "Evaluated")

		tick(r, cr, 3)
		Expect(day5aFetch(cr).Status.FirstEligibleAt.Equal(first)).To(BeTrue())

		sampler.active = 1
		tick(r, cr, 1)
		got = day5aFetch(cr)
		Expect(got.Status.GateVerdict.Decision).To(Equal(day5aBlocked))
		Expect(got.Status.FirstEligibleAt).To(BeNil())
		day5aExpectAdvisoryOnly(got)
	})

	It("reports Stalled and not Ready when evidence is unavailable", func() {
		cr := day5aNewRotation(day5aNewNamespace(), "pc-does-not-exist", t0.Add(-time.Hour))
		day5aReconcile(newReconciler(&trustSampler{}), cr)

		got := day5aFetch(cr)
		expectCondition(got, condTypeReady, metav1.ConditionFalse, "EvidenceUnavailable")
		expectCondition(got, condTypeReconciling, metav1.ConditionFalse, "Evaluated")
		expectCondition(got, condTypeStalled, metav1.ConditionTrue, "EvidenceUnavailable")
		Expect(got.Status.FirstEligibleAt).To(BeNil())
	})

	It("causes no spec drift in a Server-Side Apply loop", func() {
		seed, pc := healthyRotation()
		name := "gitops-rot"
		manifest, err := json.Marshal(map[string]any{
			"apiVersion": securityv1alpha1.GroupVersion.String(),
			"kind":       "CredentialRotation",
			"metadata":   map[string]any{"name": name, "namespace": seed.Namespace},
			"spec": map[string]any{
				"targetSecretRef": map[string]any{"name": day5aTargetSecret},
				"providerRef":     map[string]any{"name": pc},
				"target":          map[string]any{"identity": day5aIdentity},
			},
		})
		Expect(err).NotTo(HaveOccurred())

		// A raw apply patch is Server-Side Apply, sending only what Git holds.
		apply := func() {
			obj := &securityv1alpha1.CredentialRotation{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: seed.Namespace},
			}
			Expect(k8sClient.Patch(ctx, obj, client.RawPatch(types.ApplyPatchType, manifest),
				client.FieldOwner("gitops-test"))).To(Succeed())
		}
		apply()
		key := &securityv1alpha1.CredentialRotation{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: seed.Namespace},
		}
		before := day5aFetch(key)
		r := newReconciler(&trustSampler{})

		for range 3 {
			day5aReconcile(r, before)
			apply()
			clock.Advance(sampleInterval)
			after := day5aFetch(before)
			Expect(after.Generation).To(Equal(before.Generation))
			Expect(after.Spec).To(Equal(before.Spec))
		}
		Expect(day5aFetch(before).Status.Conditions).NotTo(BeEmpty())
	})
})
