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
	"errors"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
	"github.com/lastseen-operator/lastseen-operator/internal/discovery"
	"github.com/lastseen-operator/lastseen-operator/internal/provider"
	"github.com/lastseen-operator/lastseen-operator/internal/provider/postgres"
	"github.com/lastseen-operator/lastseen-operator/internal/redact"
)

// DefaultOperatorNamespace is where the audit Secret is read when POD_NAMESPACE is not set.
// Keep it in step with the namespace in the Secret RBAC marker below.
const DefaultOperatorNamespace = "lastseen-system"

const (
	pcReasonValidated   = "Validated"
	pcReasonMissing     = "SecretNotFound"
	pcReasonBadKeys     = "SecretKeyMissing"
	pcReasonUnreadable  = "SecretUnreadable"
	pcReasonPreflight   = "PreflightFailed"
	pcReasonUnsupported = "UnsupportedProvider"

	pcMsgValidated   = "The provider preflight passed."
	pcMsgMissing     = "The audit credential Secret was not found in the operator namespace."
	pcMsgBadKeys     = "The audit credential Secret is missing a required key, or a value is empty."
	pcMsgUnreadable  = "The audit credential Secret could not be read."
	pcMsgPreflight   = "The provider preflight failed. Check connectivity and that the audit role is a member of pg_read_all_stats."
	pcMsgUnsupported = "This provider type has no adapter in this version of the operator."

	pcRevalidateEvery   = 5 * time.Minute
	pcPreflightWindow   = time.Minute
	pcPreflightIdentity = "lastseen-preflight-probe"
)

// Fixed-text errors: none of them carries a name, address or driver message.
var (
	errSecretNotFound    = errors.New("audit credential Secret not found")
	errSecretInvalid     = errors.New("audit credential Secret is missing a key or value")
	errSecretUnreadable  = errors.New("audit credential Secret could not be read")
	errUnsupportedProv   = errors.New("provider type is not supported")
	errAdapterUnavailabe = errors.New("provider adapter is unavailable")
)

// SessionAdapter is what the reconciler and the registry need from an adapter.
// *postgres.Adapter satisfies it.
type SessionAdapter interface {
	SampleSessions(ctx context.Context, identity string, window time.Duration, now time.Time,
		podIPs discovery.PodIPIndex) (postgres.SessionStats, error)
	Close()
}

// AdapterFactory builds an adapter. Like postgres.New it owns username and
// password and must wipe them; callers pass fresh copies.
type AdapterFactory func(ctx context.Context, cfg *securityv1alpha1.ProviderConfig, username, password []byte) (SessionAdapter, error)

// PostgresAdapterFactory is the production factory.
func PostgresAdapterFactory(ctx context.Context, cfg *securityv1alpha1.ProviderConfig, username, password []byte) (SessionAdapter, error) {
	if cfg == nil || cfg.Spec.Type != securityv1alpha1.ProviderTypePostgreSQL || cfg.Spec.Postgresql == nil {
		return nil, errUnsupportedProv
	}
	a, err := postgres.New(ctx, *cfg.Spec.Postgresql, username, password)
	if err != nil {
		return nil, err
	}
	return a, nil
}

// loadAuditCredentials reads the audit Secret with an uncached reader, so the
// Secret never sits in an informer cache (ADR-005). It returns fresh copies of
// the two values and zeroes the decoded Secret's own buffers.
func loadAuditCredentials(
	ctx context.Context, reader client.Reader, namespace string, ref securityv1alpha1.AdminSecretRef,
) (username, password []byte, err error) {
	if reader == nil {
		return nil, nil, errSecretUnreadable
	}
	var s corev1.Secret
	if gerr := reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: ref.Name}, &s); gerr != nil {
		if apierrors.IsNotFound(gerr) {
			return nil, nil, errSecretNotFound
		}
		return nil, nil, errSecretUnreadable
	}
	defer func() {
		for _, v := range s.Data {
			clear(v)
		}
	}()
	u, p := s.Data[ref.UsernameKey], s.Data[ref.PasswordKey]
	if len(u) == 0 || len(p) == 0 {
		return nil, nil, errSecretInvalid
	}
	return slices.Clone(u), slices.Clone(p), nil
}

func mapSessionStats(s postgres.SessionStats) SessionEvidence {
	return SessionEvidence{
		PreflightOK:          s.PreflightOK,
		CoverageComplete:     s.CoverageComplete,
		GapDetected:          s.GapDetected,
		UnsupportedMode:      s.UnsupportedMode,
		ActiveOldSessions:    s.ActiveOldSessions,
		UnattributedSessions: s.UnattributedSessions,
		AmbiguousSessions:    s.AmbiguousSessions,
		PooledSessions:       s.PooledSessions,
	}
}

// ---- LiveProviderRegistry ---------------------------------------------------

// LiveProviderRegistry is the production ProviderRegistry.
type LiveProviderRegistry struct {
	// Reader must be uncached (mgr.GetAPIReader()).
	Reader client.Reader
	// OperatorNamespace holds the audit Secrets. Empty means DefaultOperatorNamespace.
	OperatorNamespace string
	// Factory builds adapters. Nil means PostgresAdapterFactory.
	Factory AdapterFactory
}

var _ ProviderRegistry = (*LiveProviderRegistry)(nil)

func (l *LiveProviderRegistry) namespace() string {
	if l.OperatorNamespace != "" {
		return l.OperatorNamespace
	}
	return DefaultOperatorNamespace
}

func (l *LiveProviderRegistry) factory() AdapterFactory {
	if l.Factory != nil {
		return l.Factory
	}
	return PostgresAdapterFactory
}

// SamplerFor checks the config and returns a sampler. The Secret is read and
// the adapter built inside Sample, so the adapter can be closed right after use.
func (l *LiveProviderRegistry) SamplerFor(_ context.Context, cfg *securityv1alpha1.ProviderConfig) (SessionSampler, error) {
	if cfg == nil || cfg.Spec.Type != securityv1alpha1.ProviderTypePostgreSQL || cfg.Spec.Postgresql == nil {
		return nil, errUnsupportedProv
	}
	return &liveSampler{reg: l, cfg: cfg.DeepCopy()}, nil
}

type liveSampler struct {
	reg *LiveProviderRegistry
	cfg *securityv1alpha1.ProviderConfig
}

// Sample reads the audit Secret, opens a short-lived adapter and samples. Errors
// are fixed text only.
func (s *liveSampler) Sample(ctx context.Context, req SampleRequest) (SessionEvidence, error) {
	user, pass, err := loadAuditCredentials(ctx, s.reg.Reader, s.reg.namespace(), s.cfg.Spec.AdminSecretRef)
	if err != nil {
		return SessionEvidence{}, err
	}
	defer clear(user)
	defer clear(pass)

	adapter, err := s.reg.factory()(ctx, s.cfg, user, pass)
	if err != nil {
		return SessionEvidence{}, err
	}
	if adapter == nil {
		return SessionEvidence{}, errAdapterUnavailabe
	}
	defer adapter.Close()

	stats, err := adapter.SampleSessions(ctx, req.Identity, req.Window, req.Now, req.PodIPs)
	if err != nil {
		return SessionEvidence{}, err
	}
	return mapSessionStats(stats), nil
}

// ---- ProviderConfigReconciler -----------------------------------------------

// ProviderConfigReconciler checks that a ProviderConfig can really be used and
// records the result in its Ready condition. It only reads from the provider.
type ProviderConfigReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	// APIReader must read from the API server (mgr.GetAPIReader()); it is used for Secrets.
	APIReader client.Reader
	Recorder  events.EventRecorder
	Redactor  *redact.Registry

	// OperatorNamespace holds the audit Secrets. Empty means DefaultOperatorNamespace.
	OperatorNamespace string
	// Factory builds adapters. Nil means PostgresAdapterFactory.
	Factory AdapterFactory
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
}

// +kubebuilder:rbac:groups=security.lastseen-operator.github.io,resources=providerconfigs,verbs=get;list;watch
// +kubebuilder:rbac:groups=security.lastseen-operator.github.io,resources=providerconfigs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=core,resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=core,resources=secrets,verbs=get,namespace=lastseen-system

// Reconcile validates one ProviderConfig. Secrets are not watched (no list or
// watch on Secrets is granted), so it re-checks on a timer.
func (r *ProviderConfigReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var pc securityv1alpha1.ProviderConfig
	if err := r.Get(ctx, req.NamespacedName, &pc); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	reason, msg, requeue := r.validate(ctx, &pc)
	status := metav1.ConditionFalse
	if reason == pcReasonValidated {
		status = metav1.ConditionTrue
	}

	base := pc.DeepCopy()
	msg = r.redactor().Message(msg, maxTextLen)
	changed := meta.SetStatusCondition(&pc.Status.Conditions, metav1.Condition{
		Type:               providerReadyCondition,
		Status:             status,
		Reason:             reason,
		Message:            msg,
		ObservedGeneration: pc.Generation,
	})
	if changed {
		if err := r.Status().Patch(ctx, &pc, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, client.IgnoreNotFound(err)
		}
		if r.Recorder != nil {
			evType := corev1.EventTypeWarning
			if status == metav1.ConditionTrue {
				evType = corev1.EventTypeNormal
			}
			r.Recorder.Eventf(&pc, nil, evType, reason, "Validate", "%s", msg)
		}
	}
	return ctrl.Result{RequeueAfter: requeue}, nil
}

// validate returns a reason and a fixed message. Nothing from the Secret or the
// provider ever reaches either.
func (r *ProviderConfigReconciler) validate(
	ctx context.Context, pc *securityv1alpha1.ProviderConfig,
) (reason, msg string, requeue time.Duration) {
	if pc.Spec.Type != securityv1alpha1.ProviderTypePostgreSQL || pc.Spec.Postgresql == nil {
		return pcReasonUnsupported, pcMsgUnsupported, 0
	}

	user, pass, err := loadAuditCredentials(ctx, r.APIReader, r.namespace(), pc.Spec.AdminSecretRef)
	switch {
	case errors.Is(err, errSecretNotFound):
		return pcReasonMissing, pcMsgMissing, failClosedRequeue
	case errors.Is(err, errSecretInvalid):
		return pcReasonBadKeys, pcMsgBadKeys, failClosedRequeue
	case err != nil:
		return pcReasonUnreadable, pcMsgUnreadable, failClosedRequeue
	}
	defer clear(user)
	defer clear(pass)

	adapter, err := r.factory()(ctx, pc.DeepCopy(), user, pass)
	if err != nil || adapter == nil {
		return pcReasonPreflight, pcMsgPreflight, failClosedRequeue
	}
	defer adapter.Close()

	stats, err := adapter.SampleSessions(ctx, pcPreflightIdentity, pcPreflightWindow, r.now(), nil)
	if (err != nil && !errors.Is(err, provider.ErrNotFound)) || !stats.PreflightOK {
		return pcReasonPreflight, pcMsgPreflight, failClosedRequeue
	}
	return pcReasonValidated, pcMsgValidated, pcRevalidateEvery
}

// SetupWithManager sets up the controller with the Manager. Status writes do not
// change the generation, so they do not trigger another pass.
func (r *ProviderConfigReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&securityv1alpha1.ProviderConfig{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Named("providerconfig").
		Complete(r)
}

func (r *ProviderConfigReconciler) namespace() string {
	if r.OperatorNamespace != "" {
		return r.OperatorNamespace
	}
	return DefaultOperatorNamespace
}

func (r *ProviderConfigReconciler) factory() AdapterFactory {
	if r.Factory != nil {
		return r.Factory
	}
	return PostgresAdapterFactory
}

func (r *ProviderConfigReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *ProviderConfigReconciler) redactor() *redact.Registry {
	if r.Redactor != nil {
		return r.Redactor
	}
	return defaultRedactor
}
