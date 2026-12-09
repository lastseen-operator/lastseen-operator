package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
	"github.com/lastseen-operator/lastseen-operator/internal/discovery"
	"github.com/lastseen-operator/lastseen-operator/internal/provider/postgres"
	"github.com/lastseen-operator/lastseen-operator/internal/redact"
)

type pcStubAdapter struct {
	stats    postgres.SessionStats
	err      error
	closes   atomic.Int32
	identity string
	podIPs   discovery.PodIPIndex
}

func (s *pcStubAdapter) SampleSessions(
	_ context.Context, identity string, _ time.Duration, _ time.Time, podIPs discovery.PodIPIndex,
) (postgres.SessionStats, error) {
	s.identity, s.podIPs = identity, podIPs
	return s.stats, s.err
}

func (s *pcStubAdapter) Close() { s.closes.Add(1) }

var _ = Describe("ProviderConfigReconciler & LiveProviderRegistry (Day 5B)", func() {
	const (
		opNS     = "lastseen-d5b-ops"
		canary   = "canary-5f3a9c1e-AUDIT-secret" //nolint:gosec // test value, not a credential
		username = "svc_audit"
		password = "Zx9-correct-horse-battery" //nolint:gosec // test value, not a credential
		dbHost   = "db.example.internal"
	)

	var (
		seq        int
		pcName     string
		secretName string
		recorder   *events.FakeRecorder
		stub       *pcStubAdapter
		factory    AdapterFactory
		factoryErr error
		gotUser    string
		gotPass    string
		reconciler *ProviderConfigReconciler
		fixedNow   = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	)

	BeforeEach(func() {
		seq++
		pcName = fmt.Sprintf("d5b-pc-%d", seq)
		secretName = fmt.Sprintf("d5b-audit-%d", seq)
		recorder = events.NewFakeRecorder(16)
		stub = &pcStubAdapter{stats: postgres.SessionStats{PreflightOK: true, CoverageComplete: true}}
		factoryErr, gotUser, gotPass = nil, "", ""

		factory = func(_ context.Context, _ *securityv1alpha1.ProviderConfig, user, pass []byte) (SessionAdapter, error) {
			gotUser, gotPass = string(user), string(pass)
			clear(user)
			clear(pass)
			if factoryErr != nil {
				return nil, factoryErr
			}
			return stub, nil
		}

		reg := redact.NewRegistry()
		Expect(reg.Register(canary)).To(Succeed())
		reconciler = &ProviderConfigReconciler{
			Client:            k8sClient,
			Scheme:            k8sClient.Scheme(),
			APIReader:         k8sClient,
			Recorder:          recorder,
			Redactor:          reg,
			OperatorNamespace: opNS,
			Factory:           factory,
			Now:               func() time.Time { return fixedNow },
		}

		err := k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: opNS}})
		if err != nil && !apierrors.IsAlreadyExists(err) {
			Expect(err).NotTo(HaveOccurred())
		}
	})

	AfterEach(func() {
		_ = k8sClient.Delete(ctx, &securityv1alpha1.ProviderConfig{ObjectMeta: metav1.ObjectMeta{Name: pcName}})
		_ = k8sClient.Delete(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: opNS}})
	})

	newConfig := func() *securityv1alpha1.ProviderConfig {
		pc := &securityv1alpha1.ProviderConfig{
			ObjectMeta: metav1.ObjectMeta{Name: pcName},
			Spec: securityv1alpha1.ProviderConfigSpec{
				Type: securityv1alpha1.ProviderTypePostgreSQL,
				Postgresql: &securityv1alpha1.PostgresqlConfig{
					Host: dbHost, Port: 5432, Database: "app", SSLMode: "require",
				},
				AdminSecretRef:    securityv1alpha1.AdminSecretRef{Name: secretName, UsernameKey: "username", PasswordKey: "password"},
				AllowedNamespaces: []string{"payments"},
			},
		}
		Expect(k8sClient.Create(ctx, pc)).To(Succeed())
		return pc
	}

	newSecret := func(data map[string][]byte) {
		Expect(k8sClient.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: opNS},
			Data:       data,
		})).To(Succeed())
	}

	reconcileOnce := func() reconcile.Result {
		res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: pcName}})
		Expect(err).NotTo(HaveOccurred())
		return res
	}

	readyCondition := func() (*metav1.Condition, string) {
		var got securityv1alpha1.ProviderConfig
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: pcName}, &got)).To(Succeed())
		raw, err := json.Marshal(got.Status)
		Expect(err).NotTo(HaveOccurred())
		return meta.FindStatusCondition(got.Status.Conditions, providerReadyCondition), string(raw)
	}

	drainEvents := func() string {
		var out []string
		for {
			select {
			case e := <-recorder.Events:
				out = append(out, e)
			default:
				return strings.Join(out, "\n")
			}
		}
	}

	expectNoLeak := func(blob string, extra ...string) {
		for _, bad := range append([]string{canary, password, username, secretName, opNS, dbHost, "10.9.9.9"}, extra...) {
			ExpectWithOffset(1, blob).NotTo(ContainSubstring(bad))
		}
	}

	It("reports SecretNotFound when the audit Secret does not exist, and leaks nothing", func() {
		newConfig()
		res := reconcileOnce()

		cond, status := readyCondition()
		Expect(cond).NotTo(BeNil())
		Expect(cond.Status).To(Equal(metav1.ConditionFalse))
		Expect(cond.Reason).To(Equal("SecretNotFound"))
		Expect(res.RequeueAfter).To(Equal(30 * time.Second))
		expectNoLeak(status)
		expectNoLeak(drainEvents())
		Expect(gotPass).To(BeEmpty(), "no adapter may be built without a Secret")
	})

	It("reports SecretKeyMissing when the password key is absent", func() {
		newSecret(map[string][]byte{"username": []byte(username)})
		newConfig()
		res := reconcileOnce()

		cond, status := readyCondition()
		Expect(cond).NotTo(BeNil())
		Expect(cond.Status).To(Equal(metav1.ConditionFalse))
		Expect(cond.Reason).To(Equal("SecretKeyMissing"))
		Expect(res.RequeueAfter).To(Equal(30 * time.Second))
		expectNoLeak(status)
		expectNoLeak(drainEvents())
	})

	It("reports SecretKeyMissing when a value is empty", func() {
		newSecret(map[string][]byte{"username": []byte(username), "password": {}})
		newConfig()
		reconcileOnce()

		cond, _ := readyCondition()
		Expect(cond).NotTo(BeNil())
		Expect(cond.Reason).To(Equal("SecretKeyMissing"))
	})

	It("marks a valid Secret with a healthy adapter Ready, and closes the adapter", func() {
		newSecret(map[string][]byte{"username": []byte(username), "password": []byte(password)})
		newConfig()
		res := reconcileOnce()

		cond, status := readyCondition()
		Expect(cond).NotTo(BeNil())
		Expect(cond.Status).To(Equal(metav1.ConditionTrue))
		Expect(cond.Reason).To(Equal("Validated"))
		Expect(res.RequeueAfter).To(BeNumerically(">", 0))
		Expect(stub.closes.Load()).To(Equal(int32(1)))
		Expect(stub.identity).To(Equal("lastseen-preflight-probe"))
		Expect(gotUser).To(Equal(username))
		Expect(gotPass).To(Equal(password))
		expectNoLeak(status)
		expectNoLeak(drainEvents())

		var s corev1.Secret
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: opNS, Name: secretName}, &s)).To(Succeed())
		Expect(string(s.Data["password"])).To(Equal(password))
	})

	It("does not emit a second event when nothing changed", func() {
		newSecret(map[string][]byte{"username": []byte(username), "password": []byte(password)})
		newConfig()
		reconcileOnce()
		Expect(drainEvents()).NotTo(BeEmpty())
		reconcileOnce()
		Expect(drainEvents()).To(BeEmpty())
	})

	It("reports PreflightFailed when the privilege check fails", func() {
		stub.stats = postgres.SessionStats{PreflightOK: false}
		newSecret(map[string][]byte{"username": []byte(username), "password": []byte(password)})
		newConfig()
		res := reconcileOnce()

		cond, status := readyCondition()
		Expect(cond).NotTo(BeNil())
		Expect(cond.Status).To(Equal(metav1.ConditionFalse))
		Expect(cond.Reason).To(Equal("PreflightFailed"))
		Expect(res.RequeueAfter).To(Equal(30 * time.Second))
		Expect(stub.closes.Load()).To(Equal(int32(1)))
		expectNoLeak(status)
		expectNoLeak(drainEvents())
	})

	It("reports PreflightFailed without leaking the canary when sampling returns an error", func() {
		stub.err = errors.New("dial failed using password " + canary + " at 10.9.9.9:5432")
		newSecret(map[string][]byte{"username": []byte(username), "password": []byte(password)})
		newConfig()
		reconcileOnce()

		cond, status := readyCondition()
		Expect(cond).NotTo(BeNil())
		Expect(cond.Reason).To(Equal("PreflightFailed"))
		expectNoLeak(status)
		expectNoLeak(drainEvents())
	})

	It("reports PreflightFailed without leaking the canary when the adapter cannot be built", func() {
		factoryErr = errors.New("connect failed with credential " + canary + " host 10.9.9.9")
		newSecret(map[string][]byte{"username": []byte(username), "password": []byte(password)})
		newConfig()
		reconcileOnce()

		cond, status := readyCondition()
		Expect(cond).NotTo(BeNil())
		Expect(cond.Reason).To(Equal("PreflightFailed"))
		expectNoLeak(status)
		expectNoLeak(drainEvents())
	})

	Describe("LiveProviderRegistry", func() {
		It("returns a sampler that maps SessionStats to SessionEvidence field for field", func() {
			stub.stats = postgres.SessionStats{
				PreflightOK: true, CoverageComplete: true, GapDetected: true, UnsupportedMode: false,
				ActiveOldSessions: 3, UnattributedSessions: 2, AmbiguousSessions: 1,
			}
			newSecret(map[string][]byte{"username": []byte(username), "password": []byte(password)})
			pc := newConfig()
			registry := &LiveProviderRegistry{Reader: k8sClient, OperatorNamespace: opNS, Factory: factory}
			sampler, err := registry.SamplerFor(ctx, pc)
			Expect(err).NotTo(HaveOccurred())
			idx := discovery.PodIPIndex{"10.1.2.3": {Namespace: "payments", Name: "api-1"}}
			ev, err := sampler.Sample(ctx, SampleRequest{
				Namespace: "payments", Identity: "app_user", Window: 10 * time.Minute, Now: fixedNow, PodIPs: idx,
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(ev).To(Equal(SessionEvidence{
				PreflightOK: true, CoverageComplete: true, GapDetected: true, UnsupportedMode: false,
				ActiveOldSessions: 3, UnattributedSessions: 2, AmbiguousSessions: 1,
			}))
			Expect(stub.identity).To(Equal("app_user"))
			Expect(stub.podIPs).To(Equal(idx))
			Expect(stub.closes.Load()).To(Equal(int32(1)))
			Expect(gotPass).To(Equal(password))
			var s corev1.Secret
			Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: opNS, Name: secretName}, &s)).To(Succeed())
			Expect(string(s.Data["password"])).To(Equal(password))
		})
		It("closes the adapter after every Sample and returns fixed-text errors", func() {
			stub.err = errors.New("driver said " + canary)
			newSecret(map[string][]byte{"username": []byte(username), "password": []byte(password)})
			pc := newConfig()
			registry := &LiveProviderRegistry{Reader: k8sClient, OperatorNamespace: opNS, Factory: factory}
			sampler, err := registry.SamplerFor(ctx, pc)
			Expect(err).NotTo(HaveOccurred())
			_, err = sampler.Sample(ctx, SampleRequest{Identity: "app_user", Window: time.Minute, Now: fixedNow})
			Expect(err).To(HaveOccurred())
			Expect(stub.closes.Load()).To(Equal(int32(1)))
			_, err = sampler.Sample(ctx, SampleRequest{Identity: "app_user", Window: time.Minute, Now: fixedNow})
			Expect(err).To(HaveOccurred())
			Expect(stub.closes.Load()).To(Equal(int32(2)))
		})
		It("returns a leak-free error when the audit Secret is missing", func() {
			pc := newConfig()
			registry := &LiveProviderRegistry{Reader: k8sClient, OperatorNamespace: opNS, Factory: factory}
			sampler, err := registry.SamplerFor(ctx, pc)
			Expect(err).NotTo(HaveOccurred())
			_, err = sampler.Sample(ctx, SampleRequest{Identity: "app_user", Window: time.Minute, Now: fixedNow})
			Expect(err).To(MatchError(errSecretNotFound))
			expectNoLeak(err.Error())
		})
		It("refuses a config it has no adapter for", func() {
			registry := &LiveProviderRegistry{}
			_, err := registry.SamplerFor(ctx, &securityv1alpha1.ProviderConfig{
				Spec: securityv1alpha1.ProviderConfigSpec{Type: securityv1alpha1.ProviderTypeAWSIAM},
			})
			Expect(err).To(HaveOccurred())
			_, err = registry.SamplerFor(ctx, nil)
			Expect(err).To(HaveOccurred())
		})
	})
})
