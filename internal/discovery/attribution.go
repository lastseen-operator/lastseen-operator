package discovery

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const EdgeObserved = "observed"

const (
	ownerKindPod        = "Pod"
	ownerKindReplicaSet = "ReplicaSet"
	ownerKindDeployment = "Deployment"
	ownerKindJob        = "Job"
	ownerKindCronJob    = "CronJob"
)

type WorkloadKey struct {
	Kind string
	Name string
}

type PodIdentity struct {
	Namespace string
	Name      string
	UID       types.UID
	OwnerKind string
	OwnerName string
}

type PodIPIndex map[string]PodIdentity

type SecretContainerRefs struct {
	Containers    map[string]bool
	AllContainers bool
	VolumeOnly    bool
	SubPath       bool
}

func (r SecretContainerRefs) Any() bool {
	return r.AllContainers || len(r.Containers) != 0
}

type PodAttribution struct {
	Identity  PodIdentity
	Owner     WorkloadKey
	Edge      string
	Ambiguous bool
	Refs      SecretContainerRefs
	Pod       *corev1.Pod
}

func (a PodAttribution) Rollout() PodRollout {
	return PodRollout{Pod: a.Pod, Refs: a.Refs}
}

type AttributionResult struct {
	Pods              []PodAttribution
	IPIndex           PodIPIndex
	ActivePodsByOwner map[WorkloadKey]int
}

func ClassifyEdge(phase corev1.PodPhase, terminating bool, replicas int32, activePodCount int) (string, bool) {
	if terminating {
		return EdgeObserved, true
	}
	switch phase {
	case corev1.PodRunning, corev1.PodPending, corev1.PodUnknown:
		return EdgeObserved, true
	case corev1.PodSucceeded, corev1.PodFailed:
		return "", false
	case "":
		if replicas != 0 && activePodCount != 0 {
			return EdgeObserved, true
		}
		return string(EdgeInferred), true
	default:
		return EdgeObserved, true
	}
}

func classifyPod(pod *corev1.Pod) (string, bool) {
	phase := pod.Status.Phase
	if phase == "" {
		phase = corev1.PodPending
	}
	return ClassifyEdge(phase, pod.DeletionTimestamp != nil, 0, 0)
}

func AttributePods(
	ctx context.Context,
	reader client.Reader,
	namespace, secretName string,
) (*AttributionResult, error) {
	replicaSets := map[string]*appsv1.ReplicaSet{}
	if err := listAllPages(ctx, reader, namespace,
		func() *appsv1.ReplicaSetList { return &appsv1.ReplicaSetList{} },
		func(l *appsv1.ReplicaSetList) {
			for i := range l.Items {
				replicaSets[l.Items[i].Name] = &l.Items[i]
			}
		}); err != nil {
		return nil, fmt.Errorf("listing ReplicaSets in %q: %w", namespace, err)
	}

	jobs := map[string]*batchv1.Job{}
	if err := listAllPages(ctx, reader, namespace,
		func() *batchv1.JobList { return &batchv1.JobList{} },
		func(l *batchv1.JobList) {
			for i := range l.Items {
				jobs[l.Items[i].Name] = &l.Items[i]
			}
		}); err != nil {
		return nil, fmt.Errorf("listing Jobs in %q: %w", namespace, err)
	}

	res := &AttributionResult{
		IPIndex:           PodIPIndex{},
		ActivePodsByOwner: map[WorkloadKey]int{},
	}
	collided := map[string]struct{}{}
	if err := listAllPages(ctx, reader, namespace,
		func() *corev1.PodList { return &corev1.PodList{} },
		func(l *corev1.PodList) {
			for i := range l.Items {
				res.observePod(&l.Items[i], secretName, replicaSets, jobs, collided)
			}
		}); err != nil {
		return nil, fmt.Errorf("listing Pods in %q: %w", namespace, err)
	}
	return res, nil
}

func (r *AttributionResult) observePod(
	pod *corev1.Pod,
	secretName string,
	replicaSets map[string]*appsv1.ReplicaSet,
	jobs map[string]*batchv1.Job,
	collided map[string]struct{},
) {
	edge, live := classifyPod(pod)
	if !live {
		return
	}
	owner := resolveOwner(pod, replicaSets, jobs)
	r.ActivePodsByOwner[owner]++

	id := PodIdentity{
		Namespace: pod.Namespace,
		Name:      pod.Name,
		UID:       pod.UID,
		OwnerKind: owner.Kind,
		OwnerName: owner.Name,
	}
	if !pod.Spec.HostNetwork {
		r.IPIndex.addPod(pod, id, collided)
	}

	refs := secretRefsForPod(&pod.Spec, secretName)
	if !refs.Any() {
		return
	}
	r.Pods = append(r.Pods, PodAttribution{
		Identity:  id,
		Owner:     owner,
		Edge:      edge,
		Ambiguous: pod.Spec.HostNetwork,
		Refs:      refs,
		Pod:       pod,
	})
}

func resolveOwner(
	pod *corev1.Pod,
	replicaSets map[string]*appsv1.ReplicaSet,
	jobs map[string]*batchv1.Job,
) WorkloadKey {
	ref := metav1.GetControllerOf(pod)
	if ref == nil {
		return WorkloadKey{Kind: ownerKindPod, Name: pod.Name}
	}
	switch ref.Kind {
	case ownerKindReplicaSet:
		if rs, ok := replicaSets[ref.Name]; ok {
			return liftOwner(ref, rs, ownerKindDeployment)
		}
	case ownerKindJob:
		if job, ok := jobs[ref.Name]; ok {
			return liftOwner(ref, job, ownerKindCronJob)
		}
	}
	return WorkloadKey{Kind: ref.Kind, Name: ref.Name}
}

func liftOwner(ref *metav1.OwnerReference, parent metav1.Object, upKind string) WorkloadKey {
	self := WorkloadKey{Kind: ref.Kind, Name: ref.Name}
	if parent.GetUID() != ref.UID {
		return self
	}
	up := metav1.GetControllerOf(parent)
	if up == nil || up.Kind != upKind {
		return self
	}
	return WorkloadKey{Kind: up.Kind, Name: up.Name}
}

func (idx PodIPIndex) addPod(pod *corev1.Pod, id PodIdentity, collided map[string]struct{}) {
	ips := make([]string, 0, len(pod.Status.PodIPs)+1)
	for _, p := range pod.Status.PodIPs {
		ips = append(ips, p.IP)
	}
	if len(ips) == 0 && pod.Status.PodIP != "" {
		ips = append(ips, pod.Status.PodIP)
	}
	for _, ip := range ips {
		if ip == "" {
			continue
		}
		if _, bad := collided[ip]; bad {
			continue
		}
		if prev, ok := idx[ip]; ok && prev.UID != id.UID {
			delete(idx, ip)
			collided[ip] = struct{}{}
			continue
		}
		idx[ip] = id
	}
}

func listAllPages[L client.ObjectList](
	ctx context.Context,
	reader client.Reader,
	namespace string,
	newList func() L,
	visit func(L),
) error {
	cont := ""
	for {
		list := newList()
		opts := []client.ListOption{client.InNamespace(namespace), client.Limit(DefaultPageSize)}
		if cont != "" {
			opts = append(opts, client.Continue(cont))
		}
		if err := reader.List(ctx, list, opts...); err != nil {
			return err
		}
		visit(list)
		cont = list.GetContinue()
		if cont == "" {
			return nil
		}
	}
}

func secretRefsForPod(spec *corev1.PodSpec, secretName string) SecretContainerRefs {
	m := InspectPodSpec(spec, secretName)
	if !m.Matched {
		return SecretContainerRefs{Containers: map[string]bool{}}
	}
	out := SecretContainerRefs{Containers: map[string]bool{}, VolumeOnly: true}
	for _, ref := range m.Refs {
		if ref.Container == "" {
			out.AllContainers = true
		} else {
			out.Containers[ref.Container] = true
		}
		if ref.SubPath {
			out.SubPath = true
		}
		if ref.Kind != RefVolume && ref.Kind != RefProjected && ref.Kind != RefCSI {
			out.VolumeOnly = false
		}
	}
	return out
}

func secretMountedViaSubPath(spec *corev1.PodSpec, secretName string) bool {
	vols := map[string]bool{}
	for i := range spec.Volumes {
		if volumeCarriesSecret(&spec.Volumes[i], secretName) {
			vols[spec.Volumes[i].Name] = true
		}
	}
	if len(vols) == 0 {
		return false
	}
	for i := range spec.Containers {
		if mountsViaSubPath(spec.Containers[i].VolumeMounts, vols) {
			return true
		}
	}
	for i := range spec.InitContainers {
		if mountsViaSubPath(spec.InitContainers[i].VolumeMounts, vols) {
			return true
		}
	}
	for i := range spec.EphemeralContainers {
		if mountsViaSubPath(spec.EphemeralContainers[i].VolumeMounts, vols) {
			return true
		}
	}
	return false
}

func volumeCarriesSecret(v *corev1.Volume, secretName string) bool {
	if v.Secret != nil && v.Secret.SecretName == secretName {
		return true
	}
	if v.Projected == nil {
		return false
	}
	for i := range v.Projected.Sources {
		if src := v.Projected.Sources[i].Secret; src != nil && src.Name == secretName {
			return true
		}
	}
	return false
}

func mountsViaSubPath(mounts []corev1.VolumeMount, vols map[string]bool) bool {
	for i := range mounts {
		m := &mounts[i]
		if vols[m.Name] && (m.SubPath != "" || m.SubPathExpr != "") {
			return true
		}
	}
	return false
}
