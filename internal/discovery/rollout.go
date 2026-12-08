package discovery

import (
	"slices"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	HotReloadAnnotation     = "security.lastseen-operator.github.io/hot-reload"
	AssumptionVolumeRestart = "Assumed volume-mounted Secret requires pod restart"

	assumptionHotReload = "Workload annotated " + HotReloadAnnotation +
		"=true; assumed the application reloads the volume-mounted Secret without a pod restart"
	assumptionSubPath      = "Volume mount uses subPath/subPathExpr; kubelet does not update subPath mounts so hot-reload annotation cannot bypass restart"
	assumptionScaledToZero = "Workload has zero desired replicas; no live consumer to restart"
	assumptionNoActivePods = "No active pods observed for a workload with desired replicas; not treated as rolled"
	assumptionSuspended    = "CronJob is suspended; treated as rolled"
)

type RolloutStatus struct {
	Rolled            bool
	Edge              string
	ConfidenceLowered bool
	Assumptions       []string
}

type PodRollout struct {
	Pod  *corev1.Pod
	Refs SecretContainerRefs
}

func EvaluateDeploymentRollout(d *appsv1.Deployment, pods []PodRollout, distributedAt time.Time) RolloutStatus {
	want := replicasOrDefault(d.Spec.Replicas)
	if want == 0 {
		return scaledToZero()
	}
	active := countActive(pods)
	st := RolloutStatus{Edge: workloadEdge(want, active)}
	s := d.Status
	if s.ObservedGeneration+1 <= d.Generation || s.UpdatedReplicas != want ||
		s.ReadyReplicas != want || s.AvailableReplicas != want {
		return st
	}
	st.Rolled = podsRolled(d, pods, active, distributedAt, &st)
	return st
}

func EvaluateStatefulSetRollout(ss *appsv1.StatefulSet, pods []PodRollout, distributedAt time.Time) RolloutStatus {
	want := replicasOrDefault(ss.Spec.Replicas)
	if want == 0 {
		return scaledToZero()
	}
	active := countActive(pods)
	st := RolloutStatus{Edge: workloadEdge(want, active)}
	s := ss.Status
	if s.ObservedGeneration+1 <= ss.Generation || s.UpdateRevision == "" ||
		s.UpdateRevision != s.CurrentRevision || s.UpdatedReplicas != want {
		return st
	}
	st.Rolled = podsRolled(ss, pods, active, distributedAt, &st)
	return st
}

func EvaluateDaemonSetRollout(ds *appsv1.DaemonSet, pods []PodRollout, distributedAt time.Time) RolloutStatus {
	desired := ds.Status.DesiredNumberScheduled
	if desired == 0 {
		return scaledToZero()
	}
	active := countActive(pods)
	st := RolloutStatus{Edge: workloadEdge(desired, active)}
	s := ds.Status
	if s.ObservedGeneration+1 <= ds.Generation || s.UpdatedNumberScheduled != desired ||
		s.NumberAvailable != desired {
		return st
	}
	st.Rolled = podsRolled(ds, pods, active, distributedAt, &st)
	return st
}

func EvaluateJobRollout(pods []PodRollout, distributedAt time.Time) RolloutStatus {
	st := RolloutStatus{Rolled: true}
	active := 0
	for _, pr := range pods {
		if pr.Pod == nil || !isRunningOrPending(pr.Pod) {
			continue
		}
		active++
		if startedAtOrBefore(pr.Pod, distributedAt) {
			st.Rolled = false
		}
	}
	st.Edge = workloadEdge(1, active)
	return st
}

func EvaluateCronJobRollout(cj *batchv1.CronJob, childPods []PodRollout, distributedAt time.Time) RolloutStatus {
	if cj.Spec.Suspend != nil && *cj.Spec.Suspend && countActive(childPods) == 0 {
		return RolloutStatus{
			Rolled:      true,
			Edge:        string(EdgeInferred),
			Assumptions: []string{assumptionSuspended},
		}
	}
	return EvaluateJobRollout(childPods, distributedAt)
}
func podsRolled(
	w metav1.Object,
	pods []PodRollout,
	active int,
	distributedAt time.Time,
	st *RolloutStatus,
) bool {
	if active == 0 {
		addAssumption(st, assumptionNoActivePods)
		return false
	}
	hotReload := w.GetAnnotations()[HotReloadAnnotation] == "true"
	for _, pr := range pods {
		if pr.Pod == nil {
			continue
		}
		if _, live := classifyPod(pr.Pod); !live {
			continue
		}
		if pr.Refs.VolumeOnly {
			if hotReload && !pr.Refs.SubPath {
				st.ConfidenceLowered = true
				addAssumption(st, assumptionHotReload)
				continue
			}
			if hotReload && pr.Refs.SubPath {
				addAssumption(st, assumptionSubPath)
			}
			addAssumption(st, AssumptionVolumeRestart)
		}
		if !podRestartedAfter(pr.Pod, pr.Refs, distributedAt) {
			return false
		}
	}
	return true
}

type containerStatusEntry struct {
	status          corev1.ContainerStatus
	allowTerminated bool
}

func podRestartedAfter(pod *corev1.Pod, refs SecretContainerRefs, t time.Time) bool {
	statuses := make(map[string]containerStatusEntry)
	for _, cs := range pod.Status.ContainerStatuses {
		statuses[cs.Name] = containerStatusEntry{status: cs}
	}
	for _, cs := range pod.Status.InitContainerStatuses {
		statuses[cs.Name] = containerStatusEntry{status: cs, allowTerminated: true}
	}
	for _, cs := range pod.Status.EphemeralContainerStatuses {
		statuses[cs.Name] = containerStatusEntry{status: cs, allowTerminated: true}
	}
	required := requiredContainers(pod, refs)
	if len(required) == 0 {
		return false
	}
	for _, name := range required {
		e, ok := statuses[name]
		if !ok || !containerStartedAfter(e, t) {
			return false
		}
	}
	return true
}
func requiredContainers(pod *corev1.Pod, refs SecretContainerRefs) []string {
	if !refs.AllContainers {
		names := make([]string, 0, len(refs.Containers))
		for n := range refs.Containers {
			names = append(names, n)
		}
		return names
	}
	spec := &pod.Spec
	names := make([]string, 0, len(spec.Containers)+len(spec.InitContainers)+len(spec.EphemeralContainers))
	for i := range spec.Containers {
		names = append(names, spec.Containers[i].Name)
	}
	for i := range spec.InitContainers {
		names = append(names, spec.InitContainers[i].Name)
	}
	for i := range spec.EphemeralContainers {
		names = append(names, spec.EphemeralContainers[i].Name)
	}
	return names
}
func containerStartedAfter(e containerStatusEntry, t time.Time) bool {
	if r := e.status.State.Running; r != nil {
		return r.StartedAt.After(t)
	}
	if e.allowTerminated {
		if term := e.status.State.Terminated; term != nil {
			return term.StartedAt.After(t)
		}
	}
	return false
}
func isRunningOrPending(pod *corev1.Pod) bool {
	switch pod.Status.Phase {
	case corev1.PodRunning, corev1.PodPending, "":
		return true
	default:
		return false
	}
}
func startedAtOrBefore(pod *corev1.Pod, t time.Time) bool {
	if pod.Status.StartTime == nil {
		return false
	}
	return !pod.Status.StartTime.After(t)
}
func countActive(pods []PodRollout) int {
	n := 0
	for _, pr := range pods {
		if pr.Pod == nil {
			continue
		}
		if _, live := classifyPod(pr.Pod); live {
			n++
		}
	}
	return n
}
func workloadEdge(desired int32, active int) string {
	edge, _ := ClassifyEdge("", false, desired, active)
	return edge
}
func scaledToZero() RolloutStatus {
	return RolloutStatus{
		Rolled:      true,
		Edge:        string(EdgeInferred),
		Assumptions: []string{assumptionScaledToZero},
	}
}
func replicasOrDefault(r *int32) int32 {
	if r == nil {
		return 1
	}
	return *r
}
func addAssumption(st *RolloutStatus, a string) {
	if !slices.Contains(st.Assumptions, a) {
		st.Assumptions = append(st.Assumptions, a)
	}
}

const assumptionPodNotLive = "Bare Pod is not live (Succeeded or Failed); it holds no running consumer"

// EvaluatePodRollout evaluates a bare Pod (no controller owner).
func EvaluatePodRollout(pod *corev1.Pod, refs SecretContainerRefs, distributedAt time.Time) RolloutStatus {
	if pod == nil {
		return RolloutStatus{Edge: string(EdgeInferred)}
	}
	edge, live := classifyPod(pod)
	if !live {
		return RolloutStatus{
			Rolled:      true,
			Edge:        string(EdgeInferred),
			Assumptions: []string{assumptionPodNotLive},
		}
	}
	st := RolloutStatus{Edge: edge}
	st.Rolled = podsRolled(pod, []PodRollout{{Pod: pod, Refs: refs}}, 1, distributedAt, &st)
	return st
}
