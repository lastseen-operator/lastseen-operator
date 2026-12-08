package discovery

import (
	"slices"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var (
	day4DistributedAt = time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	day4Stale         = day4DistributedAt.Add(-time.Hour)
	day4Fresh         = day4DistributedAt.Add(time.Hour)
)

func day4RolloutPod(name string, appStart, initStart time.Time) *corev1.Pod {
	p := day4LivePod(day4NS, name)
	p.Spec.InitContainers = []corev1.Container{{Name: day4Init, Image: day4Image}}
	p.Status.StartTime = &metav1.Time{Time: initStart}
	p.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name:  day4App,
		State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(appStart)}},
	}}
	p.Status.InitContainerStatuses = []corev1.ContainerStatus{{
		Name:  day4Init,
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{StartedAt: metav1.NewTime(initStart)}},
	}}
	return p
}

func day4JobPod(name string, phase corev1.PodPhase, started time.Time) *corev1.Pod {
	p := day4LivePod(day4NS, name)
	p.Status.Phase = phase
	p.Status.StartTime = &metav1.Time{Time: started}
	return p
}

func day4Deployment(replicas, updated, ready, available int32, ann map[string]string) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: day4NS, Name: day4DeployName, Generation: 2, Annotations: ann},
		Spec:       appsv1.DeploymentSpec{Replicas: day4Int32(replicas)},
		Status: appsv1.DeploymentStatus{
			ObservedGeneration: 2,
			UpdatedReplicas:    updated,
			ReadyReplicas:      ready,
			AvailableReplicas:  available,
		},
	}
}

func day4StatefulSet(updateRev, currentRev string, updated int32) *appsv1.StatefulSet {
	return &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Namespace: day4NS, Name: day4STSName, Generation: 1},
		Spec:       appsv1.StatefulSetSpec{Replicas: day4Int32(1)},
		Status: appsv1.StatefulSetStatus{
			ObservedGeneration: 1,
			UpdateRevision:     updateRev,
			CurrentRevision:    currentRev,
			UpdatedReplicas:    updated,
		},
	}
}

func day4DaemonSet(desired, updated, available int32) *appsv1.DaemonSet {
	return &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Namespace: day4NS, Name: day4DSName, Generation: 1},
		Status: appsv1.DaemonSetStatus{
			ObservedGeneration:     1,
			DesiredNumberScheduled: desired,
			UpdatedNumberScheduled: updated,
			NumberAvailable:        available,
		},
	}
}

func day4CronJob(suspended bool) *batchv1.CronJob {
	return &batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Namespace: day4NS, Name: day4CronName},
		Spec:       batchv1.CronJobSpec{Schedule: "0 3 * * *", Suspend: day4Bool(suspended)},
	}
}

func day4One(p *corev1.Pod, r SecretContainerRefs) []PodRollout {
	return []PodRollout{{Pod: p, Refs: r}}
}

func TestRolloutRules(t *testing.T) {
	inferred := string(EdgeInferred)
	dist := day4DistributedAt
	hot := map[string]string{HotReloadAnnotation: "true"}
	rev := "db-7c9"

	appRefs := SecretContainerRefs{Containers: map[string]bool{day4App: true}}
	appInitRefs := SecretContainerRefs{Containers: map[string]bool{day4App: true, day4Init: true}}
	volRefs := SecretContainerRefs{Containers: map[string]bool{day4App: true}, VolumeOnly: true}
	subPathRefs := SecretContainerRefs{Containers: map[string]bool{day4App: true}, VolumeOnly: true, SubPath: true}

	stalePod := day4RolloutPod("stale", day4Stale, day4Stale)
	freshPod := day4RolloutPod("fresh", day4Fresh, day4Fresh)
	freshAppStaleInit := day4RolloutPod("mixed", day4Fresh, day4Stale)
	freshPodB := day4RolloutPod("fresh-b", day4Fresh, day4Fresh)

	cases := []struct {
		name           string
		eval           func() RolloutStatus
		wantRolled     bool
		wantEdge       string
		wantLowered    bool
		wantAssumption string
	}{
		{
			name: "deployment UpdatedReplicas less than replicas",
			eval: func() RolloutStatus {
				return EvaluateDeploymentRollout(day4Deployment(3, 2, 3, 3, nil), day4One(freshPod, appRefs), dist)
			},
			wantEdge: EdgeObserved,
		},
		{
			name: "deployment observedGeneration less than generation",
			eval: func() RolloutStatus {
				d := day4Deployment(1, 1, 1, 1, nil)
				d.Status.ObservedGeneration = 1
				return EvaluateDeploymentRollout(d, day4One(freshPod, appRefs), dist)
			},
			wantEdge: EdgeObserved,
		},
		{
			name: "deployment fully updated but containers predate distributedAt (Secret-only change)",
			eval: func() RolloutStatus {
				return EvaluateDeploymentRollout(day4Deployment(1, 1, 1, 1, nil), day4One(stalePod, appRefs), dist)
			},
			wantEdge: EdgeObserved,
		},
		{
			name: "deployment app and initContainer restarted after distributedAt",
			eval: func() RolloutStatus {
				return EvaluateDeploymentRollout(day4Deployment(1, 1, 1, 1, nil), day4One(freshPod, appInitRefs), dist)
			},
			wantRolled: true,
			wantEdge:   EdgeObserved,
		},
		{
			name: "deployment initContainer predates distributedAt",
			eval: func() RolloutStatus {
				return EvaluateDeploymentRollout(day4Deployment(1, 1, 1, 1, nil),
					day4One(freshAppStaleInit, appInitRefs), dist)
			},
			wantEdge: EdgeObserved,
		},
		{
			name: "deployment replicas=0",
			eval: func() RolloutStatus {
				return EvaluateDeploymentRollout(day4Deployment(0, 0, 0, 0, nil), nil, dist)
			},
			wantRolled:     true,
			wantEdge:       inferred,
			wantAssumption: assumptionScaledToZero,
		},
		{
			name: "deployment replicas above 0 with no active pods is not rolled",
			eval: func() RolloutStatus {
				return EvaluateDeploymentRollout(day4Deployment(1, 1, 1, 1, nil), nil, dist)
			},
			wantEdge:       inferred,
			wantAssumption: assumptionNoActivePods,
		},
		{
			name: "statefulset revisions equal and container restarted",
			eval: func() RolloutStatus {
				return EvaluateStatefulSetRollout(day4StatefulSet(rev, rev, 1), day4One(freshPod, appRefs), dist)
			},
			wantRolled: true,
			wantEdge:   EdgeObserved,
		},
		{
			name: "statefulset updateRevision != currentRevision",
			eval: func() RolloutStatus {
				return EvaluateStatefulSetRollout(day4StatefulSet(rev, "db-5a1", 1), day4One(freshPod, appRefs), dist)
			},
			wantEdge: EdgeObserved,
		},
		{
			name: "statefulset revisions equal but container predates distributedAt",
			eval: func() RolloutStatus {
				return EvaluateStatefulSetRollout(day4StatefulSet(rev, rev, 1), day4One(stalePod, appRefs), dist)
			},
			wantEdge: EdgeObserved,
		},
		{
			name: "daemonset updated == desired == available and containers restarted",
			eval: func() RolloutStatus {
				pods := []PodRollout{{Pod: freshPod, Refs: appRefs}, {Pod: freshPodB, Refs: appRefs}}
				return EvaluateDaemonSetRollout(day4DaemonSet(2, 2, 2), pods, dist)
			},
			wantRolled: true,
			wantEdge:   EdgeObserved,
		},
		{
			name: "daemonset numberAvailable less than desired",
			eval: func() RolloutStatus {
				pods := []PodRollout{{Pod: freshPod, Refs: appRefs}, {Pod: freshPodB, Refs: appRefs}}
				return EvaluateDaemonSetRollout(day4DaemonSet(2, 2, 1), pods, dist)
			},
			wantEdge: EdgeObserved,
		},
		{
			name: "volume-only default requires restart (stale)",
			eval: func() RolloutStatus {
				return EvaluateDeploymentRollout(day4Deployment(1, 1, 1, 1, nil), day4One(stalePod, volRefs), dist)
			},
			wantEdge:       EdgeObserved,
			wantAssumption: AssumptionVolumeRestart,
		},
		{
			name: "volume-only default with restart after distributedAt",
			eval: func() RolloutStatus {
				return EvaluateDeploymentRollout(day4Deployment(1, 1, 1, 1, nil), day4One(freshPod, volRefs), dist)
			},
			wantRolled:     true,
			wantEdge:       EdgeObserved,
			wantAssumption: AssumptionVolumeRestart,
		},
		{
			name: "volume-only with hot-reload annotation rolls without restart",
			eval: func() RolloutStatus {
				return EvaluateDeploymentRollout(day4Deployment(1, 1, 1, 1, hot), day4One(stalePod, volRefs), dist)
			},
			wantRolled:     true,
			wantEdge:       EdgeObserved,
			wantLowered:    true,
			wantAssumption: assumptionHotReload,
		},
		{
			name: "subPath mount: hot-reload annotation does not bypass restart",
			eval: func() RolloutStatus {
				return EvaluateDeploymentRollout(day4Deployment(1, 1, 1, 1, hot), day4One(stalePod, subPathRefs), dist)
			},
			wantEdge:       EdgeObserved,
			wantAssumption: assumptionSubPath,
		},
		{
			name: "cronjob with stale active child pod",
			eval: func() RolloutStatus {
				return EvaluateCronJobRollout(day4CronJob(false),
					day4One(day4JobPod("cj-stale", corev1.PodRunning, day4Stale), appRefs), dist)
			},
			wantEdge: EdgeObserved,
		},
		{
			name: "cronjob with fresh active child pod",
			eval: func() RolloutStatus {
				return EvaluateCronJobRollout(day4CronJob(false),
					day4One(day4JobPod("cj-fresh", corev1.PodRunning, day4Fresh), appRefs), dist)
			},
			wantRolled: true,
			wantEdge:   EdgeObserved,
		},
		{
			name: "suspended cronjob with no active child pods",
			eval: func() RolloutStatus {
				return EvaluateCronJobRollout(day4CronJob(true),
					day4One(day4JobPod("cj-done", corev1.PodSucceeded, day4Stale), appRefs), dist)
			},
			wantRolled:     true,
			wantEdge:       inferred,
			wantAssumption: assumptionSuspended,
		},
		{
			name: "suspended cronjob with stale active child pod is not rolled",
			eval: func() RolloutStatus {
				return EvaluateCronJobRollout(day4CronJob(true),
					day4One(day4JobPod("cj-running", corev1.PodRunning, day4Stale), appRefs), dist)
			},
			wantEdge: EdgeObserved,
		},
		{
			name: "completed job",
			eval: func() RolloutStatus {
				return EvaluateJobRollout(day4One(day4JobPod("job-done", corev1.PodSucceeded, day4Stale), appRefs), dist)
			},
			wantRolled: true,
			wantEdge:   inferred,
		},
		{
			name: "bare pod restarted after distributedAt",
			eval: func() RolloutStatus {
				return EvaluatePodRollout(freshPod, appRefs, dist)
			},
			wantRolled: true,
			wantEdge:   EdgeObserved,
		},
		{
			name: "bare pod predates distributedAt",
			eval: func() RolloutStatus {
				return EvaluatePodRollout(stalePod, appRefs, dist)
			},
			wantEdge: EdgeObserved,
		},
		{
			name: "bare pod already succeeded",
			eval: func() RolloutStatus {
				return EvaluatePodRollout(day4JobPod("bare-done", corev1.PodSucceeded, day4Stale), appRefs, dist)
			},
			wantRolled:     true,
			wantEdge:       inferred,
			wantAssumption: assumptionPodNotLive,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.eval()
			if got.Rolled != tc.wantRolled {
				t.Errorf("Rolled = %v, want %v (assumptions=%v)", got.Rolled, tc.wantRolled, got.Assumptions)
			}
			if got.Edge != tc.wantEdge {
				t.Errorf("Edge = %q, want %q", got.Edge, tc.wantEdge)
			}
			if got.ConfidenceLowered != tc.wantLowered {
				t.Errorf("ConfidenceLowered = %v, want %v", got.ConfidenceLowered, tc.wantLowered)
			}
			if tc.wantAssumption != "" && !slices.Contains(got.Assumptions, tc.wantAssumption) {
				t.Errorf("Assumptions = %v, missing %q", got.Assumptions, tc.wantAssumption)
			}
		})
	}
}
