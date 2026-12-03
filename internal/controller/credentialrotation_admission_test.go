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

// Admission tests for the v1alpha1 CRDs.
//
// CEL validation rules run inside the kube-apiserver binary that envtest starts.
// The Kubernetes version under test is ENVTEST_K8S_VERSION in the Makefile, not the
// k8s.io/api version in go.mod.

import (
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
)

const apiVersion = "security.lastseen-operator.github.io/v1alpha1"

func uniqueName(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
}

func validCredentialRotation() *securityv1alpha1.CredentialRotation {
	return &securityv1alpha1.CredentialRotation{
		ObjectMeta: metav1.ObjectMeta{Name: uniqueName("rot"), Namespace: "default"},
		Spec: securityv1alpha1.CredentialRotationSpec{
			TargetSecretRef: securityv1alpha1.SecretNameRef{Name: "db-creds"},
			ProviderRef:     securityv1alpha1.ProviderRef{Name: "pg-main"},
			Target:          securityv1alpha1.Target{Identity: "app_user"},
			KeyMapping: &securityv1alpha1.KeyMapping{
				OldKeyField: "password-old",
				NewKeyField: "password-new",
			},
		},
	}
}

func validProviderConfig() *securityv1alpha1.ProviderConfig {
	return &securityv1alpha1.ProviderConfig{
		ObjectMeta: metav1.ObjectMeta{Name: uniqueName("pg")},
		Spec: securityv1alpha1.ProviderConfigSpec{
			Type: securityv1alpha1.ProviderTypePostgreSQL,
			Postgresql: &securityv1alpha1.PostgresqlConfig{
				Host:     "db.example.internal",
				Port:     5432,
				Database: "app",
				SSLMode:  "verify-full",
			},
			AdminSecretRef: securityv1alpha1.AdminSecretRef{
				Name:        "admin-audit",
				UsernameKey: "username",
				PasswordKey: "password",
			},
			AllowedNamespaces: []string{"default"},
		},
	}
}

// mustCreate creates the object and registers cleanup. It proves a fixture is valid.
func mustCreate(obj client.Object) {
	GinkgoHelper()
	Expect(k8sClient.Create(ctx, obj)).To(Succeed(), "baseline fixture must be valid")
	DeferCleanup(func() { _ = k8sClient.Delete(ctx, obj) })
}

// expectInvalid asserts an Invalid (422) API error containing the message substring.
func expectInvalid(err error, want string) {
	GinkgoHelper()
	Expect(err).To(HaveOccurred())
	Expect(apierrors.IsInvalid(err)).To(BeTrue(), "expected an Invalid error, got: %v", err)
	Expect(err.Error()).To(ContainSubstring(want))
}

var _ = Describe("CredentialRotation admission", func() {
	It("accepts a valid resource and applies defaults to optional objects", func() {
		cr := validCredentialRotation()
		mustCreate(cr)
		Expect(cr.Spec.RevocationPolicy).NotTo(BeNil())
		Expect(cr.Spec.RevocationPolicy.MinObservationWindow).To(Equal("10m"))
		Expect(cr.Spec.RevocationPolicy.ScheduleSlackPercent).To(Equal(int32(150)))
	})

	It("defaults revocationPolicy when the whole object is absent", func() {
		u := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": apiVersion,
			"kind":       "CredentialRotation",
			"metadata":   map[string]interface{}{"name": uniqueName("rot"), "namespace": "default"},
			"spec": map[string]interface{}{
				"targetSecretRef": map[string]interface{}{"name": "db-creds"},
				"providerRef":     map[string]interface{}{"name": "pg-main"},
				"target":          map[string]interface{}{"identity": "app_user"},
			},
		}}
		mustCreate(u)
		window, found, err := unstructured.NestedString(u.Object, "spec", "revocationPolicy", "minObservationWindow")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue(), "nested default needs a defaulted parent object")
		Expect(window).To(Equal("10m"))
		slack, found, err := unstructured.NestedInt64(u.Object, "spec", "revocationPolicy", "scheduleSlackPercent")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())
		Expect(slack).To(Equal(int64(150)))
	})

	DescribeTable("rejects a single fault from a valid baseline",
		func(mutate func(*securityv1alpha1.CredentialRotation), want string) {
			mustCreate(validCredentialRotation())
			bad := validCredentialRotation()
			mutate(bad)
			expectInvalid(k8sClient.Create(ctx, bad), want)
		},
		Entry("(a) old and new key are equal", func(cr *securityv1alpha1.CredentialRotation) {
			cr.Spec.KeyMapping = &securityv1alpha1.KeyMapping{OldKeyField: "same", NewKeyField: "same"}
		}, "must differ"),
		Entry("(b) minObservationWindow below one minute", func(cr *securityv1alpha1.CredentialRotation) {
			cr.Spec.RevocationPolicy = &securityv1alpha1.RevocationPolicy{MinObservationWindow: "10s"}
		}, "minObservationWindow must be at least 1m"),
		Entry("(f1) scheduleSlackPercent 99", func(cr *securityv1alpha1.CredentialRotation) {
			cr.Spec.RevocationPolicy = &securityv1alpha1.RevocationPolicy{ScheduleSlackPercent: 99}
		}, "greater than or equal to 100"),
		Entry("(f2) scheduleSlackPercent 501", func(cr *securityv1alpha1.CredentialRotation) {
			cr.Spec.RevocationPolicy = &securityv1alpha1.RevocationPolicy{ScheduleSlackPercent: 501}
		}, "less than or equal to 500"),
	)

	DescribeTable("(h) rejects mutation of an immutable field",
		func(mutate func(*securityv1alpha1.CredentialRotation), want string) {
			cr := validCredentialRotation()
			mustCreate(cr)
			mutate(cr)
			expectInvalid(k8sClient.Update(ctx, cr), want)
		},
		Entry("targetSecretRef", func(cr *securityv1alpha1.CredentialRotation) {
			cr.Spec.TargetSecretRef.Name = "other-secret"
		}, "targetSecretRef is immutable"),
		Entry("providerRef", func(cr *securityv1alpha1.CredentialRotation) {
			cr.Spec.ProviderRef.Name = "pg-other"
		}, "providerRef is immutable"),
		Entry("target.identity", func(cr *securityv1alpha1.CredentialRotation) {
			cr.Spec.Target.Identity = "other_user"
		}, "target.identity is immutable"),
		Entry("keyMapping", func(cr *securityv1alpha1.CredentialRotation) {
			cr.Spec.KeyMapping.NewKeyField = "password-newer"
		}, "keyMapping is immutable"),
	)

	It("allows distributedAt to be set once, then forbids change and removal", func() {
		cr := validCredentialRotation()
		mustCreate(cr)
		first := metav1.NewTime(time.Date(2026, 12, 3, 6, 0, 0, 0, time.UTC))
		cr.Spec.DistributedAt = &first
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())

		fresh := &securityv1alpha1.CredentialRotation{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(cr), fresh)).To(Succeed())
		later := metav1.NewTime(first.Add(time.Hour))
		fresh.Spec.DistributedAt = &later
		expectInvalid(k8sClient.Update(ctx, fresh), "spec.distributedAt cannot change once set")

		fresh2 := &securityv1alpha1.CredentialRotation{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(cr), fresh2)).To(Succeed())
		fresh2.Spec.DistributedAt = nil
		expectInvalid(k8sClient.Update(ctx, fresh2), "spec.distributedAt cannot be removed once set")
	})

	It("(i) rejects 51 discovered consumers in a status update", func() {
		cr := validCredentialRotation()
		mustCreate(cr)
		consumers := make([]securityv1alpha1.DiscoveredConsumer, 51)
		for i := range consumers {
			consumers[i] = securityv1alpha1.DiscoveredConsumer{
				Kind:           securityv1alpha1.ConsumerKind("Deployment"),
				Name:           fmt.Sprintf("app-%d", i),
				Edge:           securityv1alpha1.ConsumerEdge("observed"),
				ReferenceKinds: []securityv1alpha1.ReferenceKind{"env"},
			}
		}
		cr.Status.DiscoveredConsumers = consumers
		expectInvalid(k8sClient.Status().Update(ctx, cr), "must have at most 50 items")
	})

	It("persists a status update without touching the spec", func() {
		cr := validCredentialRotation()
		mustCreate(cr)
		generation := cr.Generation
		specBefore := cr.Spec.DeepCopy()

		cr.Status.Phase = securityv1alpha1.PhaseStaged
		Expect(k8sClient.Status().Update(ctx, cr)).To(Succeed())

		fresh := &securityv1alpha1.CredentialRotation{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(cr), fresh)).To(Succeed())
		Expect(fresh.Status.Phase).To(Equal(securityv1alpha1.PhaseStaged))
		Expect(fresh.Generation).To(Equal(generation))
		Expect(fresh.Spec).To(Equal(*specBefore))
	})

	It("rejects an invalid discovered consumer: schedule on a non-CronJob", func() {
		cr := validCredentialRotation()
		mustCreate(cr)
		cr.Status.DiscoveredConsumers = []securityv1alpha1.DiscoveredConsumer{{
			Kind:     securityv1alpha1.ConsumerKind("Deployment"),
			Name:     "app",
			Schedule: "*/5 * * * *",
			Edge:     securityv1alpha1.ConsumerEdge("observed"),
		}}
		expectInvalid(k8sClient.Status().Update(ctx, cr), "schedule is only valid for kind CronJob")
	})
})

var _ = Describe("ProviderConfig admission", func() {
	It("accepts a valid postgresql config", func() {
		mustCreate(validProviderConfig())
	})

	It("accepts a valid aws-iam config", func() {
		pc := validProviderConfig()
		pc.Spec.Type = securityv1alpha1.ProviderTypeAWSIAM
		pc.Spec.Postgresql = nil
		pc.Spec.AwsIam = &securityv1alpha1.AwsIamConfig{Region: "ap-south-1"}
		mustCreate(pc)
	})

	DescribeTable("rejects a single fault from a valid baseline",
		func(mutate func(*securityv1alpha1.ProviderConfig), want string) {
			mustCreate(validProviderConfig())
			bad := validProviderConfig()
			mutate(bad)
			expectInvalid(k8sClient.Create(ctx, bad), want)
		},
		Entry("(d) type postgresql with only awsIam set", func(pc *securityv1alpha1.ProviderConfig) {
			pc.Spec.Postgresql = nil
			pc.Spec.AwsIam = &securityv1alpha1.AwsIamConfig{Region: "us-east-1"}
		}, "exactly one provider block"),
		Entry("(e) both provider blocks set", func(pc *securityv1alpha1.ProviderConfig) {
			pc.Spec.AwsIam = &securityv1alpha1.AwsIamConfig{Region: "us-east-1"}
		}, "exactly one provider block"),
		Entry("(g) host is a connection string", func(pc *securityv1alpha1.ProviderConfig) {
			pc.Spec.Postgresql.Host = "user:pw@db"
		}, "host must be a DNS name or IPv4 address"),
		Entry("host is an IPv6 literal", func(pc *securityv1alpha1.ProviderConfig) {
			pc.Spec.Postgresql.Host = "2001:db8::1"
		}, "IPv6 literals are not supported"),
		Entry("unencrypted sslMode", func(pc *securityv1alpha1.ProviderConfig) {
			pc.Spec.Postgresql.SSLMode = "disable"
		}, "Unsupported value"),
		Entry("empty allowedNamespaces", func(pc *securityv1alpha1.ProviderConfig) {
			pc.Spec.AllowedNamespaces = []string{}
		}, "at least 1"),
	)

	It("(c, replaced) does not store a namespace in adminSecretRef", func() {
		u := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": apiVersion,
			"kind":       "ProviderConfig",
			"metadata":   map[string]interface{}{"name": uniqueName("pg")},
			"spec": map[string]interface{}{
				"type": "postgresql",
				"postgresql": map[string]interface{}{
					"host": "db.example.internal", "port": int64(5432),
					"database": "app", "sslMode": "verify-full",
				},
				"adminSecretRef": map[string]interface{}{
					"name": "admin-audit", "usernameKey": "username",
					"passwordKey": "password", "namespace": "default",
				},
				"allowedNamespaces": []interface{}{"default"},
			},
		}}
		mustCreate(u)
		_, found, err := unstructured.NestedString(u.Object, "spec", "adminSecretRef", "namespace")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeFalse(), "the schema has no namespace field, so it must be pruned")
	})

	It("persists a status update without touching the spec", func() {
		pc := validProviderConfig()
		mustCreate(pc)
		specBefore := pc.Spec.DeepCopy()
		pc.Status.Conditions = []metav1.Condition{{
			Type:               "Ready",
			Status:             metav1.ConditionTrue,
			Reason:             "Validated",
			Message:            "configuration accepted",
			LastTransitionTime: metav1.Now(),
		}}
		Expect(k8sClient.Status().Update(ctx, pc)).To(Succeed())
		fresh := &securityv1alpha1.ProviderConfig{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(pc), fresh)).To(Succeed())
		Expect(fresh.Status.Conditions).To(HaveLen(1))
		Expect(fresh.Spec).To(Equal(*specBefore))
	})
})

var _ = strings.Contains
