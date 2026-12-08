package discovery

import (
	"context"
	"maps"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// Shared Day 4 fixtures: object names only. No Secret object or Secret data
// exists anywhere in these tests (ADR-005).
const (
	day4NS          = "team-a"
	day4OtherNS     = "team-b"
	day4Secret      = "db-creds" //nolint:gosec // G101 false positive: fixture Secret name, not a credential
	day4App         = "app"
	day4Init        = "init"
	day4Debug       = "debugger"
	day4Image       = "busybox"
	day4KindSTS     = "StatefulSet"
	day4KindDS      = "DaemonSet"
	day4DeployName  = "web"
	day4RSName      = "web-rs"
	day4CronName    = "nightly"
	day4CronJobName = "nightly-29001"
	day4SoloJob     = "solo"
	day4STSName     = "db"
	day4DSName      = "agent"
	day4BareName    = "bare"
	day4VolName     = "creds-vol"
)

func day4Bool(v bool) *bool { return &v }

func day4Int32(v int32) *int32 { return &v }

func day4CtrlRef(kind, name string) metav1.OwnerReference {
	return metav1.OwnerReference{
		APIVersion: "apps/v1",
		Kind:       kind,
		Name:       name,
		UID:        types.UID("uid-" + name),
		Controller: day4Bool(true),
	}
}

func day4Meta(ns, name string, owners ...metav1.OwnerReference) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Namespace:       ns,
		Name:            name,
		UID:             types.UID("uid-" + name),
		OwnerReferences: owners,
	}
}

func day4LivePod(ns, name string, owners ...metav1.OwnerReference) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: day4Meta(ns, name, owners...),
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: day4App, Image: day4Image}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}
}

func day4EnvFromSecret() []corev1.EnvVar {
	return []corev1.EnvVar{{
		Name: "DB_USER",
		ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: day4Secret},
			Key:                  "username",
		}},
	}}
}

func day4FakeClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatalf("building scheme: %v", err)
	}
	return fake.NewClientBuilder().WithScheme(s).WithObjects(objs...).Build()
}

func TestClassifyEdge(t *testing.T) {
	inferred := string(EdgeInferred)
	cases := []struct {
		name        string
		phase       corev1.PodPhase
		terminating bool
		replicas    int32
		active      int
		wantEdge    string
		wantLive    bool
	}{
		{"running pod", corev1.PodRunning, false, 0, 0, EdgeObserved, true},
		{"pending pod", corev1.PodPending, false, 0, 0, EdgeObserved, true},
		{"unknown pod", corev1.PodUnknown, false, 0, 0, EdgeObserved, true},
		{"terminating pod", corev1.PodRunning, true, 0, 0, EdgeObserved, true},
		{"terminating succeeded pod", corev1.PodSucceeded, true, 0, 0, EdgeObserved, true},
		{"succeeded pod ignored", corev1.PodSucceeded, false, 0, 0, "", false},
		{"failed pod ignored", corev1.PodFailed, false, 0, 0, "", false},
		{"workload replicas>0 with no pods yet", "", false, 3, 0, inferred, true},
		{"workload replicas==0", "", false, 0, 0, inferred, true},
		{"workload replicas==0 with lingering pods", "", false, 0, 2, inferred, true},
		{"cronjob with no active child pods", "", false, 1, 0, inferred, true},
		{"workload with active pods", "", false, 2, 2, EdgeObserved, true},
		{"unrecognised phase is conservative", corev1.PodPhase("Bogus"), false, 0, 0, EdgeObserved, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			edge, live := ClassifyEdge(tc.phase, tc.terminating, tc.replicas, tc.active)
			if edge != tc.wantEdge || live != tc.wantLive {
				t.Fatalf("ClassifyEdge = (%q, %v), want (%q, %v)", edge, live, tc.wantEdge, tc.wantLive)
			}
		})
	}
}

func TestResolveOwner(t *testing.T) {
	rs := &appsv1.ReplicaSet{ObjectMeta: day4Meta(day4NS, day4RSName,
		day4CtrlRef(ownerKindDeployment, day4DeployName))}
	orphanRS := &appsv1.ReplicaSet{ObjectMeta: day4Meta(day4NS, "orphan-rs")}
	cronChild := &batchv1.Job{ObjectMeta: day4Meta(day4NS, day4CronJobName,
		day4CtrlRef(ownerKindCronJob, day4CronName))}
	soloJob := &batchv1.Job{ObjectMeta: day4Meta(day4NS, day4SoloJob)}
	replicaSets := map[string]*appsv1.ReplicaSet{rs.Name: rs, orphanRS.Name: orphanRS}
	jobs := map[string]*batchv1.Job{cronChild.Name: cronChild, soloJob.Name: soloJob}

	staleRSRef := day4CtrlRef(ownerKindReplicaSet, day4RSName)
	staleRSRef.UID = "uid-recreated"
	nonController := day4CtrlRef(day4KindSTS, day4STSName)
	nonController.Controller = day4Bool(false)

	cases := []struct {
		name string
		pod  *corev1.Pod
		want WorkloadKey
	}{
		{
			name: "pod -> replicaset -> deployment",
			pod:  day4LivePod(day4NS, "p-web", day4CtrlRef(ownerKindReplicaSet, day4RSName)),
			want: WorkloadKey{Kind: ownerKindDeployment, Name: day4DeployName},
		},
		{
			name: "pod -> job -> cronjob",
			pod:  day4LivePod(day4NS, "p-cron", day4CtrlRef(ownerKindJob, day4CronJobName)),
			want: WorkloadKey{Kind: ownerKindCronJob, Name: day4CronName},
		},
		{
			name: "pod -> standalone job",
			pod:  day4LivePod(day4NS, "p-solo", day4CtrlRef(ownerKindJob, day4SoloJob)),
			want: WorkloadKey{Kind: ownerKindJob, Name: day4SoloJob},
		},
		{
			name: "pod -> statefulset",
			pod:  day4LivePod(day4NS, "p-sts", day4CtrlRef(day4KindSTS, day4STSName)),
			want: WorkloadKey{Kind: day4KindSTS, Name: day4STSName},
		},
		{
			name: "pod -> daemonset",
			pod:  day4LivePod(day4NS, "p-ds", day4CtrlRef(day4KindDS, day4DSName)),
			want: WorkloadKey{Kind: day4KindDS, Name: day4DSName},
		},
		{
			name: "bare pod",
			pod:  day4LivePod(day4NS, day4BareName),
			want: WorkloadKey{Kind: ownerKindPod, Name: day4BareName},
		},
		{
			name: "non-controller owner ref is a bare pod",
			pod:  day4LivePod(day4NS, "p-noctl", nonController),
			want: WorkloadKey{Kind: ownerKindPod, Name: "p-noctl"},
		},
		{
			name: "replicaset without deployment stays replicaset",
			pod:  day4LivePod(day4NS, "p-orphan", day4CtrlRef(ownerKindReplicaSet, "orphan-rs")),
			want: WorkloadKey{Kind: ownerKindReplicaSet, Name: "orphan-rs"},
		},
		{
			name: "owner UID mismatch is not lifted",
			pod:  day4LivePod(day4NS, "p-stale", staleRSRef),
			want: WorkloadKey{Kind: ownerKindReplicaSet, Name: day4RSName},
		},
		{
			name: "unlisted replicaset is not lifted",
			pod:  day4LivePod(day4NS, "p-gone", day4CtrlRef(ownerKindReplicaSet, "gone-rs")),
			want: WorkloadKey{Kind: ownerKindReplicaSet, Name: "gone-rs"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveOwner(tc.pod, replicaSets, jobs); got != tc.want {
				t.Fatalf("resolveOwner = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestAttributePodsOwnerChains(t *testing.T) {
	done := day4LivePod(day4NS, "p-done", day4CtrlRef(ownerKindReplicaSet, day4RSName))
	done.Status.Phase = corev1.PodSucceeded

	objs := []client.Object{
		&appsv1.ReplicaSet{ObjectMeta: day4Meta(day4NS, day4RSName,
			day4CtrlRef(ownerKindDeployment, day4DeployName))},
		&batchv1.Job{ObjectMeta: day4Meta(day4NS, day4CronJobName,
			day4CtrlRef(ownerKindCronJob, day4CronName))},
		&batchv1.Job{ObjectMeta: day4Meta(day4NS, day4SoloJob)},
		day4LivePod(day4NS, "p-web", day4CtrlRef(ownerKindReplicaSet, day4RSName)),
		day4LivePod(day4NS, "p-cron", day4CtrlRef(ownerKindJob, day4CronJobName)),
		day4LivePod(day4NS, "p-solo", day4CtrlRef(ownerKindJob, day4SoloJob)),
		day4LivePod(day4NS, "p-sts", day4CtrlRef(day4KindSTS, day4STSName)),
		day4LivePod(day4NS, "p-ds", day4CtrlRef(day4KindDS, day4DSName)),
		day4LivePod(day4NS, day4BareName),
		done,
		day4LivePod(day4OtherNS, "p-elsewhere", day4CtrlRef(day4KindSTS, day4STSName)),
	}

	res, err := AttributePods(context.Background(), day4FakeClient(t, objs...), day4NS, day4Secret)
	if err != nil {
		t.Fatalf("AttributePods: %v", err)
	}
	want := map[WorkloadKey]int{
		{Kind: ownerKindDeployment, Name: day4DeployName}: 1,
		{Kind: ownerKindCronJob, Name: day4CronName}:      1,
		{Kind: ownerKindJob, Name: day4SoloJob}:           1,
		{Kind: day4KindSTS, Name: day4STSName}:            1,
		{Kind: day4KindDS, Name: day4DSName}:              1,
		{Kind: ownerKindPod, Name: day4BareName}:          1,
	}
	if !maps.Equal(res.ActivePodsByOwner, want) {
		t.Fatalf("ActivePodsByOwner = %v, want %v", res.ActivePodsByOwner, want)
	}
}

func TestAttributePodsInspectsInitAndEphemeralContainers(t *testing.T) {
	pod := day4LivePod(day4NS, "debug-me")
	pod.Spec.InitContainers = []corev1.Container{{Name: day4Init, Image: day4Image, Env: day4EnvFromSecret()}}
	pod.Spec.EphemeralContainers = []corev1.EphemeralContainer{{
		EphemeralContainerCommon: corev1.EphemeralContainerCommon{
			Name:  day4Debug,
			Image: day4Image,
			Env:   day4EnvFromSecret(),
		},
	}}

	res, err := AttributePods(context.Background(), day4FakeClient(t, pod), day4NS, day4Secret)
	if err != nil {
		t.Fatalf("AttributePods: %v", err)
	}
	if len(res.Pods) != 1 {
		t.Fatalf("got %d attributed pods, want 1", len(res.Pods))
	}
	refs := res.Pods[0].Refs
	for _, name := range []string{day4Init, day4Debug} {
		if !refs.Containers[name] {
			t.Errorf("container %q not attributed; refs=%+v", name, refs)
		}
	}
	if refs.Containers[day4App] {
		t.Errorf("container %q has no Secret reference but was attributed", day4App)
	}
	if refs.VolumeOnly {
		t.Errorf("env-only references must not be VolumeOnly")
	}
	if res.Pods[0].Edge != EdgeObserved {
		t.Errorf("Edge = %q, want %q", res.Pods[0].Edge, EdgeObserved)
	}
}

func TestAttributePodsHostNetworkAndDualStack(t *testing.T) {
	nodeIP := "10.0.0.5"
	podIPv4 := "10.244.1.7"
	podIPv6 := "fd00:10:244:1::7"

	hostPod := day4LivePod(day4NS, "node-agent", day4CtrlRef(day4KindDS, day4DSName))
	hostPod.Spec.HostNetwork = true
	hostPod.Spec.Containers[0].Env = day4EnvFromSecret()
	hostPod.Status.PodIP = nodeIP
	hostPod.Status.PodIPs = []corev1.PodIP{{IP: nodeIP}}

	dual := day4LivePod(day4NS, "web-1", day4CtrlRef(ownerKindReplicaSet, day4RSName))
	dual.Status.PodIPs = []corev1.PodIP{{IP: podIPv4}, {IP: podIPv6}}

	rs := &appsv1.ReplicaSet{ObjectMeta: day4Meta(day4NS, day4RSName,
		day4CtrlRef(ownerKindDeployment, day4DeployName))}

	res, err := AttributePods(context.Background(), day4FakeClient(t, rs, hostPod, dual), day4NS, day4Secret)
	if err != nil {
		t.Fatalf("AttributePods: %v", err)
	}
	for _, ip := range []string{podIPv4, podIPv6} {
		id, ok := res.IPIndex[ip]
		if !ok {
			t.Errorf("IP %s not indexed", ip)
			continue
		}
		if id.Name != dual.Name || id.UID != dual.UID ||
			id.OwnerKind != ownerKindDeployment || id.OwnerName != day4DeployName {
			t.Errorf("IP %s -> %+v, want pod web-1 owned by Deployment/web", ip, id)
		}
	}
	if _, ok := res.IPIndex[nodeIP]; ok {
		t.Errorf("HostNetwork pod node IP %s must not be indexed", nodeIP)
	}
	if len(res.IPIndex) != 2 {
		t.Errorf("IPIndex has %d entries, want 2: %v", len(res.IPIndex), res.IPIndex)
	}
	found := false
	for _, a := range res.Pods {
		if a.Identity.Name == hostPod.Name {
			found = true
			if !a.Ambiguous {
				t.Errorf("HostNetwork pod must be Ambiguous=true")
			}
		}
	}
	if !found {
		t.Fatalf("HostNetwork consumer pod not attributed; pods=%+v", res.Pods)
	}
}

func TestPodIPIndexCollisionAndFallback(t *testing.T) {
	shared := "10.244.2.9"
	ownV6 := "fd00::a"
	idx := PodIPIndex{}
	collided := map[string]struct{}{}

	a := day4LivePod(day4NS, "pod-a")
	a.Status.PodIPs = []corev1.PodIP{{IP: shared}, {IP: ownV6}}
	b := day4LivePod(day4NS, "pod-b")
	b.Status.PodIPs = []corev1.PodIP{{IP: shared}}
	c := day4LivePod(day4NS, "pod-c")
	c.Status.PodIPs = []corev1.PodIP{{IP: shared}}
	legacy := day4LivePod(day4NS, "pod-legacy")
	legacy.Status.PodIP = "10.244.3.3"

	idOf := func(p *corev1.Pod) PodIdentity {
		return PodIdentity{Namespace: p.Namespace, Name: p.Name, UID: p.UID, OwnerKind: ownerKindPod, OwnerName: p.Name}
	}

	idx.addPod(a, idOf(a), collided)
	idx.addPod(a, idOf(a), collided) // same UID twice is not a collision
	if _, ok := idx[shared]; !ok {
		t.Fatalf("re-adding the same UID must keep %s", shared)
	}
	idx.addPod(b, idOf(b), collided)
	if _, ok := idx[shared]; ok {
		t.Fatalf("IP %s claimed by two UIDs must be dropped", shared)
	}
	idx.addPod(c, idOf(c), collided)
	if _, ok := idx[shared]; ok {
		t.Fatalf("collided IP %s must stay dropped after a third claimant", shared)
	}
	if got := idx[ownV6]; got.UID != a.UID {
		t.Fatalf("non-colliding IP %s must stay indexed to pod-a, got %+v", ownV6, got)
	}
	idx.addPod(legacy, idOf(legacy), collided)
	if got := idx[legacy.Status.PodIP]; got.UID != legacy.UID {
		t.Fatalf("legacy Status.PodIP fallback not indexed, got %+v", got)
	}
}

func day4SubPathSpec(vol corev1.Volume, mount corev1.VolumeMount, inInit bool) *corev1.PodSpec {
	c := corev1.Container{Name: day4App, Image: day4Image, VolumeMounts: []corev1.VolumeMount{mount}}
	spec := &corev1.PodSpec{Volumes: []corev1.Volume{vol}}
	if inInit {
		spec.InitContainers = []corev1.Container{c}
	} else {
		spec.Containers = []corev1.Container{c}
	}
	return spec
}

func TestSecretMountedViaSubPath(t *testing.T) {
	secretVol := corev1.Volume{Name: day4VolName, VolumeSource: corev1.VolumeSource{
		Secret: &corev1.SecretVolumeSource{SecretName: day4Secret},
	}}
	projectedVol := corev1.Volume{Name: day4VolName, VolumeSource: corev1.VolumeSource{
		Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{
			Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: day4Secret}},
		}}},
	}}
	unrelatedVol := corev1.Volume{Name: day4VolName, VolumeSource: corev1.VolumeSource{
		Secret: &corev1.SecretVolumeSource{SecretName: "unrelated"},
	}}
	subPathMount := corev1.VolumeMount{Name: day4VolName, MountPath: "/etc/app/user", SubPath: "username"}
	wholeMount := corev1.VolumeMount{Name: day4VolName, MountPath: "/etc/app"}
	exprMount := corev1.VolumeMount{Name: day4VolName, MountPath: "/etc/init", SubPathExpr: "$(POD_NAME)"}
	otherVolMount := corev1.VolumeMount{Name: "scratch", MountPath: "/tmp/x", SubPath: "x"}

	cases := []struct {
		name string
		spec *corev1.PodSpec
		want bool
	}{
		{"secret volume mounted via subPath", day4SubPathSpec(secretVol, subPathMount, false), true},
		{"secret volume mounted whole", day4SubPathSpec(secretVol, wholeMount, false), false},
		{"projected secret via subPathExpr in initContainer", day4SubPathSpec(projectedVol, exprMount, true), true},
		{"unrelated secret via subPath", day4SubPathSpec(unrelatedVol, subPathMount, false), false},
		{"subPath on a different volume", day4SubPathSpec(secretVol, otherVolMount, false), false},
		{"no volumes", &corev1.PodSpec{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := secretMountedViaSubPath(tc.spec, day4Secret); got != tc.want {
				t.Fatalf("secretMountedViaSubPath = %v, want %v", got, tc.want)
			}
		})
	}
}
