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
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
	"github.com/lastseen-operator/lastseen-operator/internal/discovery"
	"github.com/lastseen-operator/lastseen-operator/internal/notify"
	"github.com/lastseen-operator/lastseen-operator/internal/redact"
	"github.com/lastseen-operator/lastseen-operator/internal/verdict"
)

const (
	condTypeExternallyManaged = "SecretExternallyManaged"
	condTypeShadowMode        = "ShadowMode"

	// kstatus condition types.
	condTypeReady          = "Ready"
	condTypeReconciling    = "Reconciling"
	condTypeStalled        = "Stalled"
	providerReadyCondition = "Ready"

	sampleInterval    = 15 * time.Second
	maxSampleGap      = 2 * sampleInterval
	defaultRequeue    = time.Minute
	failClosedRequeue = 30 * time.Second
	minRequeue        = 15 * time.Second
	defaultWindow     = 10 * time.Minute

	maxStatusConsumers   = 50
	maxStatusItems       = 50
	maxStatusAssumptions = 20
	maxTextLen           = 256
	maxEventLen          = 512

	kindBarePod = "Pod"

	// Fixed-template prefixes for SIGKILL-durable state in .status.evidenceSummary.
	// Only counts and RFC3339 timestamps are stored; never IPs, SQL, or secrets (R4).
	sightingPrefix = "Old credential sighting: "
	gapPrefix      = "Sampling gap detected: "
)

var errUnsupportedKind = errors.New("unsupported consumer kind")

// defaultRedactor is an empty registry. The operator reads no Secret values in
// this controller, so nothing is registered; Message still clips every text.
var defaultRedactor = redact.NewRegistry()

// SessionEvidence is what a provider sampler reports. It holds counts and flags
// only, so no secret or provider text can ride along (ADR-005).
type SessionEvidence struct {
	PreflightOK          bool
	CoverageComplete     bool
	GapDetected          bool
	UnsupportedMode      bool
	ActiveOldSessions    int
	UnattributedSessions int
	AmbiguousSessions    int
	PooledSessions       int
}

// SampleRequest is one read-only sampling question. PodIPs lets the sampler
// attribute database sessions to pods.
type SampleRequest struct {
	Namespace string
	Identity  string
	Window    time.Duration
	Now       time.Time
	PodIPs    discovery.PodIPIndex
}

// SessionSampler reads sessions at a provider. It must never change anything there.
type SessionSampler interface {
	Sample(ctx context.Context, req SampleRequest) (SessionEvidence, error)
}

// ProviderRegistry turns a ProviderConfig into a sampler. Tests inject a fake;
// production injects the real adapters.
type ProviderRegistry interface {
	SamplerFor(ctx context.Context, cfg *securityv1alpha1.ProviderConfig) (SessionSampler, error)
}

// CredentialRotationReconciler reconciles a CredentialRotation object.
// It is advisory only: it never changes workloads, Secrets or provider state.
type CredentialRotationReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	// APIReader must read from the API server (mgr.GetAPIReader()).
	APIReader  client.Reader
	RESTMapper meta.RESTMapper
	Providers  ProviderRegistry
	Recorder   events.EventRecorder
	Redactor   *redact.Registry
	Notifier   notify.Notifier

	// Shadow marks every verdict as an observation (ADR-010).
	Shadow bool
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
}

// RBAC for the advisory-only controller (docs/adr/001): read its own resources,
// update status, and emit Events. No write access to Secrets, workloads or providers.
// +kubebuilder:rbac:groups=security.lastseen-operator.github.io,resources=credentialrotations,verbs=get;list;watch
// +kubebuilder:rbac:groups=security.lastseen-operator.github.io,resources=credentialrotations/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=security.lastseen-operator.github.io,resources=providerconfigs,verbs=get;list;watch
// +kubebuilder:rbac:groups=core,resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch
// Read-only discovery (Day 4). Uncached reads, so get and list only.
// +kubebuilder:rbac:groups=apps,resources=deployments;replicasets;statefulsets;daemonsets,verbs=get;list
// +kubebuilder:rbac:groups=batch,resources=cronjobs;jobs,verbs=get;list
// +kubebuilder:rbac:groups=core,resources=pods,verbs=get;list
// +kubebuilder:rbac:groups=external-secrets.io,resources=externalsecrets,verbs=get;list

// Reconcile gathers evidence, evaluates the verdict and records it in status.
// Every failure to gather evidence fails closed (Blocked, LS-EVIDENCE-UNAVAILABLE).
func (r *CredentialRotationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var cr securityv1alpha1.CredentialRotation
	if err := r.Get(ctx, req.NamespacedName, &cr); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !cr.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	orig := cr.DeepCopy()
	now := r.now()
	nowT := metav1.NewTime(now)

	if cr.Status.StartedAt == nil {
		t := nowT
		cr.Status.StartedAt = &t
	}
	// distributedAt is the user's assertion when given, else the first
	// observation time. It is never derived from a Secret (ADR-002).
	switch {
	case cr.Spec.DistributedAt != nil:
		t := *cr.Spec.DistributedAt
		cr.Status.DistributedAt = &t
	case cr.Status.DistributedAt == nil:
		t := nowT
		cr.Status.DistributedAt = &t
	}
	distributedAt := cr.Status.DistributedAt.Time

	window, slack := observationWindow(cr.Spec.RevocationPolicy)

	d := r.discover(ctx, &cr, distributedAt)

	// The window starts once, when every discovered consumer holds the new credential.
	if cr.Status.RolledAt == nil && d.allRolled() {
		t := nowT
		cr.Status.RolledAt = &t
	}

	p := r.gatherProvider(ctx, &cr, window, now, d.podIPs)

	// Reconstruct SIGKILL-durable continuity strictly from persisted .status timestamps.
	// Sightings and gaps must be remembered for the whole effective window (the
	// longest CronJob period times the slack), not only minObservationWindow.
	// Zero means never expire, which is the safe choice when the scan is incomplete.
	retention := verdict.EffectiveWindow(now, window, slack, d.consumers)
	if d.scanErr || d.truncated {
		retention = 0
	}
	dur := mergeDurableState(orig.Status, cr.Status.RolledAt, p, retention, now)

	in := verdict.Input{
		Now:                    now,
		MinObservationWindow:   window,
		ScheduleSlackPercent:   slack,
		ProviderConfigured:     p.configured,
		ProviderPreflightOK:    p.preflightOK,
		ProviderErr:            p.err,
		UnsupportedMode:        p.unsupported,
		SampleCoverageComplete: p.coverageComplete,
		SamplingGapDetected:    dur.gapDetected,
		ActiveOldSessions:      dur.active,
		UnattributedSessions:   dur.unattributed,
		AmbiguousSessions:      dur.ambiguous,
		PooledSessions:         dur.pooled,
		ScanErr:                d.scanErr,
		ConsumersTruncated:     d.truncated,
		ExternallyManaged:      d.producers > 0,
		KeyMappingConfigured:   keyNamesFromSpec(cr.Spec.KeyMapping).Configured(),
		Consumers:              d.consumers,
	}
	if cr.Status.RolledAt != nil {
		t := cr.Status.RolledAt.Time
		in.RolledAt = &t
	}
	v := verdict.Evaluate(in)

	shadow := r.Shadow
	prev := orig.Status.GateVerdict

	r.applyStatus(&cr, v, d, p, dur, shadow)

	if err := r.Status().Patch(ctx, &cr, client.MergeFrom(orig)); err != nil {
		log.Info("status update failed", "errorClass", errorClass(err))
		return ctrl.Result{}, err
	}

	r.emitVerdictEvent(&cr, prev, v, shadow)
	r.notifyVerdict(ctx, &cr, v, shadow)

	log.Info("evaluated",
		"decision", string(v.Decision),
		"confidence", string(v.Confidence),
		"reasons", len(v.Reasons),
		"consumers", len(d.consumers),
		"shadow", shadow,
	)
	return ctrl.Result{RequeueAfter: requeueForPhase(cr.Status.Phase, v, now)}, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *CredentialRotationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&securityv1alpha1.CredentialRotation{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Named("credentialrotation").
		Complete(r)
}

func (r *CredentialRotationReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *CredentialRotationReconciler) redactor() *redact.Registry {
	if r.Redactor != nil {
		return r.Redactor
	}
	return defaultRedactor
}

// observationWindow returns the window and slack for the verdict. An
// unparsable window becomes zero, which the verdict treats as missing evidence.
func observationWindow(p *securityv1alpha1.RevocationPolicy) (time.Duration, int) {
	if p == nil || p.MinObservationWindow == "" {
		return defaultWindow, 0
	}
	w, err := time.ParseDuration(p.MinObservationWindow)
	if err != nil {
		w = 0
	}
	return w, int(p.ScheduleSlackPercent)
}

// ---- SIGKILL-durable observation state -------------------------------------

type durableSighting struct {
	lastSeenAt   time.Time
	active       int
	unattributed int
	ambiguous    int
	pooled       int
}

type durableState struct {
	gapDetected  bool
	gapAt        *time.Time
	sighting     *durableSighting
	active       int
	unattributed int
	ambiguous    int
	pooled       int
}

// mergeDurableState derives sampling-gap continuity and prior sighting carry-forward
// strictly from persisted .status timestamps (zero in-memory state across restarts).
func mergeDurableState(
	prev securityv1alpha1.CredentialRotationStatus,
	rolledAt *metav1.Time,
	p providerOutcome,
	window time.Duration,
	now time.Time,
) durableState {
	out := durableState{
		gapDetected:  p.gap,
		active:       p.active,
		unattributed: p.unattributed,
		ambiguous:    p.ambiguous,
		pooled:       p.pooled,
	}

	// Detect a controller pause/SIGKILL mid-observation window via GateVerdict.EvaluatedAt.
	if prev.Phase == securityv1alpha1.PhaseObserving &&
		prev.GateVerdict != nil && prev.GateVerdict.EvaluatedAt != nil &&
		now.Sub(prev.GateVerdict.EvaluatedAt.Time) > maxSampleGap {
		out.gapDetected = true
	}
	// A failed or unavailable sample is a hole in the observation too: nothing
	// was watching the old credential, so remember it like a restart gap.
	if prev.Phase == securityv1alpha1.PhaseObserving && !out.gapDetected &&
		(!p.configured || p.err || !p.preflightOK || p.unsupported) {
		t := now.UTC()
		out.gapAt = &t
	}
	if out.gapDetected {
		t := now.UTC()
		out.gapAt = &t
	}

	priorSighting, priorGap := readDurableFromSummary(prev.EvidenceSummary, rolledAt, window, now)
	if out.gapAt == nil && priorGap != nil {
		out.gapDetected = true
		out.gapAt = priorGap
	}

	if p.active > 0 || p.unattributed > 0 || p.ambiguous > 0 {
		s := durableSighting{
			lastSeenAt:   now.UTC(),
			active:       max(p.active, 0),
			unattributed: max(p.unattributed, 0),
			ambiguous:    max(p.ambiguous, 0),
			pooled:       max(p.pooled, 0),
		}
		if priorSighting != nil {
			s.active = max(s.active, priorSighting.active)
			s.unattributed = max(s.unattributed, priorSighting.unattributed)
			s.ambiguous = max(s.ambiguous, priorSighting.ambiguous)
			s.pooled = max(s.pooled, priorSighting.pooled)
		}
		out.sighting = &s
	} else if priorSighting != nil {
		out.sighting = priorSighting
	}

	if out.sighting != nil {
		if out.active >= 0 {
			out.active = max(out.active, out.sighting.active)
		}
		if out.unattributed >= 0 {
			out.unattributed = max(out.unattributed, out.sighting.unattributed)
		}
		if out.ambiguous >= 0 {
			out.ambiguous = max(out.ambiguous, out.sighting.ambiguous)
		}
	}
	return out
}

func readDurableFromSummary(
	summary *securityv1alpha1.EvidenceSummary,
	rolledAt *metav1.Time,
	window time.Duration,
	now time.Time,
) (*durableSighting, *time.Time) {
	if summary == nil {
		return nil, nil
	}
	var bestSighting *durableSighting
	var bestGap *time.Time
	for _, raw := range summary.Items {
		line := string(raw)
		if s, ok := parseDurableSighting(line); ok && isWithinObservationWindow(s.lastSeenAt, rolledAt, window, now) {
			if bestSighting == nil || s.lastSeenAt.After(bestSighting.lastSeenAt) {
				c := s
				bestSighting = &c
			}
			continue
		}
		if g, ok := parseDurableGap(line); ok && isWithinObservationWindow(g, rolledAt, window, now) {
			if bestGap == nil || g.After(*bestGap) {
				c := g
				bestGap = &c
			}
		}
	}
	return bestSighting, bestGap
}

func isWithinObservationWindow(ts time.Time, rolledAt *metav1.Time, window time.Duration, now time.Time) bool {
	if ts.IsZero() || ts.After(now) {
		return false
	}
	if rolledAt != nil && ts.Before(rolledAt.Time.UTC().Truncate(time.Second)) {
		return false
	}
	if window > 0 && now.Sub(ts) >= window {
		return false
	}
	return true
}

func formatDurableSighting(s durableSighting) string {
	return fmt.Sprintf("%slastSeenAt=%s active=%d unattributed=%d ambiguous=%d pooled=%d",
		sightingPrefix, s.lastSeenAt.UTC().Format(time.RFC3339), s.active, s.unattributed, s.ambiguous, s.pooled)
}

func parseDurableSighting(line string) (durableSighting, bool) {
	if !strings.HasPrefix(line, sightingPrefix) {
		return durableSighting{}, false
	}
	var s durableSighting
	var hasTime bool
	for _, field := range strings.Fields(strings.TrimPrefix(line, sightingPrefix)) {
		k, v, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		switch k {
		case "lastSeenAt":
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return durableSighting{}, false
			}
			s.lastSeenAt = t.UTC()
			hasTime = true
		case "active":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return durableSighting{}, false
			}
			s.active = n
		case "unattributed":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return durableSighting{}, false
			}
			s.unattributed = n
		case "ambiguous":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return durableSighting{}, false
			}
			s.ambiguous = n
		}
	}
	if !hasTime || (s.active == 0 && s.unattributed == 0 && s.ambiguous == 0) {
		return durableSighting{}, false
	}
	return s, true
}

func formatDurableGap(at time.Time) string {
	return fmt.Sprintf("%sat=%s", gapPrefix, at.UTC().Format(time.RFC3339))
}

func parseDurableGap(line string) (time.Time, bool) {
	if !strings.HasPrefix(line, gapPrefix) {
		return time.Time{}, false
	}
	for _, field := range strings.Fields(strings.TrimPrefix(line, gapPrefix)) {
		k, v, ok := strings.Cut(field, "=")
		if !ok || k != "at" {
			continue
		}
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return time.Time{}, false
		}
		return t.UTC(), true
	}
	return time.Time{}, false
}

// ---- discovery -------------------------------------------------------------

type discoveryOutcome struct {
	consumers []verdict.Consumer
	status    []securityv1alpha1.DiscoveredConsumer

	assumptions      []string
	podIPs           discovery.PodIPIndex
	producers        int
	producersChecked bool
	truncated        bool
	scanErr          bool
}

// allRolled is false on any doubt. Zero consumers never starts the window.
func (d discoveryOutcome) allRolled() bool {
	if d.scanErr || d.truncated || len(d.consumers) == 0 {
		return false
	}
	for _, c := range d.consumers {
		if !c.Rolled {
			return false
		}
	}
	return true
}

func keyNamesFromSpec(km *securityv1alpha1.KeyMapping) discovery.KeyNames {
	if km == nil {
		return discovery.KeyNames{}
	}
	return discovery.KeyNames{
		OldKeyField: km.OldKeyField,
		NewKeyField: km.NewKeyField,
	}
}

func (r *CredentialRotationReconciler) discover(
	ctx context.Context, cr *securityv1alpha1.CredentialRotation, distributedAt time.Time,
) discoveryOutcome {
	var out discoveryOutcome
	if r.APIReader == nil || r.RESTMapper == nil {
		out.scanErr = true
		return out
	}
	ns, secretName := cr.Namespace, cr.Spec.TargetSecretRef.Name

	producers, err := discovery.FindExternalSecretProducers(ctx, r.APIReader, r.RESTMapper, ns, secretName)
	if err != nil {
		out.scanErr = true
	} else {
		out.producers = len(producers)
		out.producersChecked = true
	}

	keys := keyNamesFromSpec(cr.Spec.KeyMapping)
	scanner := &discovery.Scanner{Reader: r.APIReader}
	res, err := scanner.ScanWithKeys(ctx, ns, secretName, keys)
	if err != nil {
		out.scanErr = true
		return out
	}
	attr, err := discovery.AttributePods(ctx, r.APIReader, ns, secretName)
	if err != nil || attr == nil {
		out.scanErr = true
		return out
	}
	out.podIPs = attr.IPIndex
	out.truncated = res.Truncated

	add := func(c discovery.Consumer, st discovery.RolloutStatus) {
		edge := c.Edge
		if st.Edge != "" {
			edge = st.Edge
		}
		if st.ConfidenceLowered {
			// The verdict has no separate flag, so lowered confidence is
			// expressed as an unverified (inferred) link.
			edge = verdict.EdgeInferred
		}
		for _, a := range st.Assumptions {
			if !slices.Contains(out.assumptions, a) {
				out.assumptions = append(out.assumptions, a)
			}
		}
		out.consumers = append(out.consumers, verdict.Consumer{
			Kind: c.Kind, Namespace: ns, Name: c.Name,
			Edge: edge, Rolled: st.Rolled, Schedule: c.Schedule,
			ReferencesOldKey:     c.Match.ReferencesOldKey,
			ReferencesNewKey:     c.Match.ReferencesNewKey,
			UnobservableKeyUsage: c.Match.UnobservableKeyUsage,
		})
		if len(out.status) < maxStatusConsumers {
			refs := make([]securityv1alpha1.ReferenceKind, 0, len(c.ReferenceKinds))
			for _, k := range c.ReferenceKinds {
				refs = append(refs, securityv1alpha1.ReferenceKind(k))
			}
			out.status = append(out.status, securityv1alpha1.DiscoveredConsumer{
				Kind:                  securityv1alpha1.ConsumerKind(c.Kind),
				Name:                  c.Name,
				Schedule:              c.Schedule,
				Edge:                  securityv1alpha1.ConsumerEdge(edge),
				RolledToNewCredential: st.Rolled,
				ReferenceKinds:        refs,
			})
		}
	}

	for _, c := range res.Consumers {
		pods := podsOwnedBy(attr, c.Kind, c.Name)
		if keys.Configured() {
			for _, pr := range pods {
				if pr.Pod == nil {
					continue
				}
				pm := discovery.InspectPodSpec(&pr.Pod.Spec, secretName).Classify(keys)
				if pm.ReferencesOldKey {
					c.Match.ReferencesOldKey = true
				}
				if pm.ReferencesNewKey {
					c.Match.ReferencesNewKey = true
				}
				if pm.UnobservableKeyUsage {
					c.Match.UnobservableKeyUsage = true
				}
			}
		}
		st, err := r.rolloutFor(ctx, ns, c, pods, distributedAt)
		switch {
		case err == nil:
			add(c, st)
		case apierrors.IsNotFound(err):
			// The workload was deleted after the scan, so it is no longer a consumer.
		default:
			out.scanErr = true
			return out
		}
	}

	// Bare Pods have no controller owner.
	for _, a := range attr.Pods {
		if a.Pod == nil || (a.Owner.Kind != "" && a.Owner.Kind != kindBarePod) {
			continue
		}
		bm := discovery.InspectPodSpec(&a.Pod.Spec, secretName).Classify(keys)
		add(discovery.Consumer{
			Kind: kindBarePod, Name: a.Identity.Name, Edge: a.Edge, Match: bm,
		}, discovery.EvaluatePodRollout(a.Pod, a.Refs, distributedAt))
	}
	return out
}

func podsOwnedBy(attr *discovery.AttributionResult, kind, name string) []discovery.PodRollout {
	var out []discovery.PodRollout
	for _, a := range attr.Pods {
		if a.Owner.Kind == kind && a.Owner.Name == name {
			out = append(out, a.Rollout())
		}
	}
	return out
}

func (r *CredentialRotationReconciler) rolloutFor(
	ctx context.Context, ns string, c discovery.Consumer, pods []discovery.PodRollout, at time.Time,
) (discovery.RolloutStatus, error) {
	key := client.ObjectKey{Namespace: ns, Name: c.Name}
	switch c.Kind {
	case discovery.KindDeployment:
		var o appsv1.Deployment
		if err := r.APIReader.Get(ctx, key, &o); err != nil {
			return discovery.RolloutStatus{}, err
		}
		return discovery.EvaluateDeploymentRollout(&o, pods, at), nil
	case discovery.KindStatefulSet:
		var o appsv1.StatefulSet
		if err := r.APIReader.Get(ctx, key, &o); err != nil {
			return discovery.RolloutStatus{}, err
		}
		return discovery.EvaluateStatefulSetRollout(&o, pods, at), nil
	case discovery.KindDaemonSet:
		var o appsv1.DaemonSet
		if err := r.APIReader.Get(ctx, key, &o); err != nil {
			return discovery.RolloutStatus{}, err
		}
		return discovery.EvaluateDaemonSetRollout(&o, pods, at), nil
	case discovery.KindCronJob:
		var o batchv1.CronJob
		if err := r.APIReader.Get(ctx, key, &o); err != nil {
			return discovery.RolloutStatus{}, err
		}
		return discovery.EvaluateCronJobRollout(&o, pods, at), nil
	case discovery.KindJob:
		return discovery.EvaluateJobRollout(pods, at), nil
	default:
		return discovery.RolloutStatus{}, errUnsupportedKind
	}
}

// ---- provider --------------------------------------------------------------

type providerOutcome struct {
	configured       bool
	preflightOK      bool
	err              bool
	unsupported      bool
	coverageComplete bool
	gap              bool
	active           int
	unattributed     int
	ambiguous        int
	pooled           int
	note             string // fixed text only
}

func (r *CredentialRotationReconciler) gatherProvider(
	ctx context.Context, cr *securityv1alpha1.CredentialRotation,
	window time.Duration, now time.Time, podIPs discovery.PodIPIndex,
) providerOutcome {
	cfg, note := r.resolveProviderConfig(ctx, cr)
	if cfg == nil {
		return providerOutcome{note: note}
	}
	if r.Providers == nil {
		return providerOutcome{note: "No provider registry is configured."}
	}
	return r.sampleProvider(ctx, cfg, cr, window, now, podIPs)
}

// resolveProviderConfig fails closed: any problem returns a nil config and fixed text.
// ProviderConfig is cluster-scoped, so it is looked up by name only.
func (r *CredentialRotationReconciler) resolveProviderConfig(
	ctx context.Context, cr *securityv1alpha1.CredentialRotation,
) (*securityv1alpha1.ProviderConfig, string) {
	var cfg securityv1alpha1.ProviderConfig
	if err := r.Get(ctx, client.ObjectKey{Name: cr.Spec.ProviderRef.Name}, &cfg); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, "The ProviderConfig was not found."
		}
		return nil, "The ProviderConfig could not be read."
	}
	// Confused-deputy guard: the reconciler enforces allowedNamespaces.
	if !slices.Contains(cfg.Spec.AllowedNamespaces, cr.Namespace) {
		return nil, "This namespace is not allowed to use the ProviderConfig."
	}
	if !meta.IsStatusConditionTrue(cfg.Status.Conditions, providerReadyCondition) {
		return nil, "The ProviderConfig is not Ready."
	}
	return &cfg, ""
}

// sampleProvider never panics and never returns provider error text. On any
// failure the outcome says only "provider error".
func (r *CredentialRotationReconciler) sampleProvider(
	ctx context.Context, cfg *securityv1alpha1.ProviderConfig, cr *securityv1alpha1.CredentialRotation,
	window time.Duration, now time.Time, podIPs discovery.PodIPIndex,
) (out providerOutcome) {
	// preflightOK is true on error so the verdict does not name a specific
	// cause (a missing privilege) that was never observed.
	failed := providerOutcome{configured: true, preflightOK: true, err: true, note: "Provider sampling failed."}
	out = failed
	defer func() {
		if rec := recover(); rec != nil {
			out = failed
		}
	}()

	sampler, err := r.Providers.SamplerFor(ctx, cfg)
	if err != nil || sampler == nil {
		return failed
	}
	ev, err := sampler.Sample(ctx, SampleRequest{
		Namespace: cr.Namespace,
		Identity:  cr.Spec.Target.Identity,
		Window:    window,
		Now:       now,
		PodIPs:    podIPs,
	})
	if err != nil {
		return failed
	}
	return providerOutcome{
		configured:       true,
		preflightOK:      ev.PreflightOK,
		unsupported:      ev.UnsupportedMode,
		coverageComplete: ev.CoverageComplete,
		gap:              ev.GapDetected,
		active:           ev.ActiveOldSessions,
		unattributed:     ev.UnattributedSessions,
		ambiguous:        ev.AmbiguousSessions,
		pooled:           ev.PooledSessions,
	}
}

// ---- status ----------------------------------------------------------------

func (r *CredentialRotationReconciler) applyStatus(
	cr *securityv1alpha1.CredentialRotation, v verdict.Verdict,
	d discoveryOutcome, p providerOutcome, dur durableState, shadow bool,
) {
	red := r.redactor()
	st := &cr.Status

	st.ObservedGeneration = cr.Generation
	st.Phase = clampPhase(phaseFor(st))
	st.DiscoveredConsumers = d.status
	st.ConsumerCount = int32(min(len(d.consumers), 1<<30)) //nolint:gosec // bounded by min
	st.ConsumersTruncated = d.truncated || len(d.consumers) > maxStatusConsumers

	gv := &securityv1alpha1.GateVerdict{
		Decision:   securityv1alpha1.GateDecision(v.Decision),
		Confidence: securityv1alpha1.GateConfidence(v.Confidence),
	}
	for _, rs := range v.Reasons {
		gv.Reasons = append(gv.Reasons, securityv1alpha1.GateReason{
			Code:    statusReasonCode(rs.Code),
			Message: red.Message(string(rs.Code)+": "+rs.Evidence, maxTextLen),
		})
	}
	for i, a := range d.assumptions {
		if i >= maxStatusAssumptions {
			break
		}
		gv.Assumptions = append(gv.Assumptions, securityv1alpha1.GateReason{
			Code:    fmt.Sprintf("RolloutAssumption%d", i+1),
			Message: red.Message(a, maxTextLen),
		})
	}
	if !v.EvaluatedAt.IsZero() {
		t := metav1.NewTime(v.EvaluatedAt)
		gv.EvaluatedAt = &t
	}
	st.GateVerdict = gv
	updateFirstEligibleAt(st, v)
	setKStatusConditions(cr, v)

	var items []securityv1alpha1.EvidenceText
	if dur.sighting != nil {
		items = append(items, securityv1alpha1.EvidenceText(red.Message(formatDurableSighting(*dur.sighting), maxTextLen)))
	}
	if dur.gapAt != nil {
		items = append(items, securityv1alpha1.EvidenceText(red.Message(formatDurableGap(*dur.gapAt), maxTextLen)))
	}
	for _, rs := range v.Reasons {
		items = append(items, securityv1alpha1.EvidenceText(red.Message(rs.Evidence, maxTextLen)))
	}
	for _, m := range v.MissingEvidence {
		items = append(items, securityv1alpha1.EvidenceText("Missing evidence: "+string(m)))
	}
	if p.note != "" {
		items = append(items, securityv1alpha1.EvidenceText(red.Message(p.note, maxTextLen)))
	}
	if len(items) > maxStatusItems {
		items = items[:maxStatusItems]
	}
	st.EvidenceSummary = &securityv1alpha1.EvidenceSummary{Items: items}

	switch {
	case !d.producersChecked:
		setCondition(cr, condTypeExternallyManaged, metav1.ConditionUnknown, "CheckFailed",
			"Could not tell whether an ExternalSecret writes this Secret.")
	case d.producers > 0:
		setCondition(cr, condTypeExternallyManaged, metav1.ConditionTrue, "ExternalSecretFound",
			fmt.Sprintf("%d ExternalSecret(s) write this Secret.", d.producers))
	default:
		setCondition(cr, condTypeExternallyManaged, metav1.ConditionFalse, "NoExternalSecretFound",
			"No ExternalSecret writes this Secret.")
	}

	if shadow {
		setCondition(cr, condTypeShadowMode, metav1.ConditionTrue, "ShadowModeEnabled",
			"Verdicts are recorded as observations only. Nothing is changed.")
	} else {
		setCondition(cr, condTypeShadowMode, metav1.ConditionFalse, "ShadowModeDisabled",
			"Verdicts are advisory. Nothing is changed.")
	}
}

// updateFirstEligibleAt keeps the start of the current unbroken SafeToRevoke run.
// A sampling gap always yields a Blocked verdict, so it clears the value too.
func updateFirstEligibleAt(st *securityv1alpha1.CredentialRotationStatus, v verdict.Verdict) {
	if v.Decision != verdict.DecisionSafeToRevoke {
		st.FirstEligibleAt = nil
		return
	}
	if st.FirstEligibleAt == nil {
		t := metav1.NewTime(v.EvaluatedAt)
		st.FirstEligibleAt = &t
	}
}

// setKStatusConditions reports the health of the advisory evaluation, not
// permission to revoke. Messages are fixed text only.
func setKStatusConditions(cr *securityv1alpha1.CredentialRotation, v verdict.Verdict) {
	has := func(code verdict.Code) bool {
		return slices.ContainsFunc(v.Reasons, func(r verdict.Reason) bool { return r.Code == code })
	}
	unavailable := has(verdict.CodeEvidenceUnavailable)
	external := has(verdict.CodeExternallyManaged)

	switch {
	case unavailable:
		setCondition(cr, condTypeStalled, metav1.ConditionTrue, "EvidenceUnavailable",
			"Required evidence is missing or incomplete.")
	case external:
		setCondition(cr, condTypeStalled, metav1.ConditionTrue, "ExternallyManaged",
			"Another system manages this Secret.")
	default:
		setCondition(cr, condTypeStalled, metav1.ConditionFalse, "NotStalled", "Evaluation can make progress.")
	}

	switch {
	case unavailable || external || v.Decision == verdict.DecisionSafeToRevoke:
		setCondition(cr, condTypeReconciling, metav1.ConditionFalse, "Evaluated", "No observation is pending.")
	case cr.Status.RolledAt == nil:
		setCondition(cr, condTypeReconciling, metav1.ConditionTrue, "AwaitingRollout",
			"Waiting for consumers to roll to the new credential.")
	default:
		setCondition(cr, condTypeReconciling, metav1.ConditionTrue, "Observing", "Observation is in progress.")
	}

	if unavailable {
		setCondition(cr, condTypeReady, metav1.ConditionFalse, "EvidenceUnavailable",
			"The advisory verdict could not be fully evaluated.")
		return
	}
	setCondition(cr, condTypeReady, metav1.ConditionTrue, "VerdictEvaluated",
		"The advisory verdict was evaluated. This is not permission to revoke.")
}

func setCondition(cr *securityv1alpha1.CredentialRotation, t string, s metav1.ConditionStatus, reason, msg string) {
	meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
		Type: t, Status: s, Reason: reason, Message: msg, ObservedGeneration: cr.Generation,
	})
}

func phaseFor(st *securityv1alpha1.CredentialRotationStatus) securityv1alpha1.RotationPhase {
	switch {
	case st.RolledAt != nil:
		return securityv1alpha1.PhaseObserving
	case st.DistributedAt != nil:
		return securityv1alpha1.PhaseDistributed
	default:
		return securityv1alpha1.PhaseStaged
	}
}

// clampPhase keeps Revocable and Revoked unreachable (C4/C6, ADR-001).
func clampPhase(p securityv1alpha1.RotationPhase) securityv1alpha1.RotationPhase {
	if p == securityv1alpha1.PhaseRevocable || p == securityv1alpha1.PhaseRevoked {
		return securityv1alpha1.PhaseObserving
	}
	return p
}

// statusReasonCode turns LS-EVIDENCE-UNAVAILABLE into EvidenceUnavailable,
// because status.gateVerdict.reasons[].code must match ^[A-Z][A-Za-z0-9]+$.
func statusReasonCode(c verdict.Code) string {
	var b strings.Builder
	for _, part := range strings.Split(strings.TrimPrefix(string(c), "LS-"), "-") {
		if part == "" {
			continue
		}
		b.WriteString(part[:1])
		b.WriteString(strings.ToLower(part[1:]))
	}
	if b.Len() < 2 {
		return "Unknown"
	}
	return b.String()
}

// ---- events and requeue ----------------------------------------------------

// emitVerdictEvent writes one redacted Event when the decision or reason set changes.
func (r *CredentialRotationReconciler) emitVerdictEvent(
	cr *securityv1alpha1.CredentialRotation, prev *securityv1alpha1.GateVerdict, v verdict.Verdict, shadow bool,
) {
	if r.Recorder == nil {
		return
	}
	codes := make([]string, 0, len(v.Reasons))
	evidenceUnavailable := false
	for _, rs := range v.Reasons {
		codes = append(codes, statusReasonCode(rs.Code))
		if rs.Code == verdict.CodeEvidenceUnavailable {
			evidenceUnavailable = true
		}
	}
	if prev != nil && string(prev.Decision) == string(v.Decision) && slices.Equal(prevCodes(prev), codes) {
		return
	}

	eventType, reason, prefix := "Normal", "AdvisoryVerdict", ""
	if evidenceUnavailable {
		eventType = "Warning"
	}
	if shadow {
		reason, prefix = "ShadowVerdict", "Shadow-mode observation (nothing is changed): "
	}
	msg := fmt.Sprintf("%sDecision=%s Confidence=%s Reasons=[%s]",
		prefix, v.Decision, v.Confidence, strings.Join(codes, ","))
	r.Recorder.Eventf(cr, nil, eventType, reason, "Reconcile", "%s", r.redactor().Message(msg, maxEventLen))
}

// notifyVerdict dispatches a best-effort, fail-open notification after status patch.
func (r *CredentialRotationReconciler) notifyVerdict(
	ctx context.Context, cr *securityv1alpha1.CredentialRotation, v verdict.Verdict, shadow bool,
) {
	if r.Notifier == nil {
		return
	}
	reasons := make([]notify.Reason, 0, len(v.Reasons))
	for _, rs := range v.Reasons {
		reasons = append(reasons, notify.Reason{Code: string(rs.Code), Evidence: rs.Evidence})
	}
	var firstEligibleAt *time.Time
	if cr.Status.FirstEligibleAt != nil {
		t := cr.Status.FirstEligibleAt.Time
		firstEligibleAt = &t
	}
	var evaluatedAt *time.Time
	if !v.EvaluatedAt.IsZero() {
		t := v.EvaluatedAt
		evaluatedAt = &t
	}
	r.Notifier.Notify(ctx, notify.Notification{
		Namespace:       cr.Namespace,
		Name:            cr.Name,
		Decision:        string(v.Decision),
		Confidence:      string(v.Confidence),
		FirstEligibleAt: firstEligibleAt,
		EvaluatedAt:     evaluatedAt,
		Reasons:         reasons,
		Shadow:          shadow,
	})
}

func prevCodes(gv *securityv1alpha1.GateVerdict) []string {
	out := make([]string, 0, len(gv.Reasons))
	for _, rs := range gv.Reasons {
		out = append(out, rs.Code)
	}
	return out
}

func requeueForPhase(phase securityv1alpha1.RotationPhase, v verdict.Verdict, now time.Time) time.Duration {
	if phase == securityv1alpha1.PhaseObserving {
		return sampleInterval
	}
	return requeueFor(v, now)
}

// requeueFor is deterministic: slower polling by default, faster when evidence
// is missing, and never later than the end of the observation window.
func requeueFor(v verdict.Verdict, now time.Time) time.Duration {
	d := defaultRequeue
	for _, rs := range v.Reasons {
		if rs.Code == verdict.CodeEvidenceUnavailable {
			d = failClosedRequeue
		}
	}
	if v.EligibleAt != nil && v.EligibleAt.After(now) {
		if until := v.EligibleAt.Sub(now); until < d {
			d = until
		}
	}
	return max(d, minRequeue)
}

// errorClass is a fixed label, never error text.
func errorClass(err error) string {
	switch {
	case apierrors.IsForbidden(err):
		return "forbidden"
	case apierrors.IsConflict(err):
		return "conflict"
	case apierrors.IsNotFound(err):
		return "notfound"
	default:
		return "other"
	}
}
