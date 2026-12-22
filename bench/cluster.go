package bench

import (
	"context"
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
)

const (
	namespace  = "bench"
	secretName = "db-creds"
	crName     = "rotation"
)

func podSpecWithKey(key string) corev1.PodSpec {
	return corev1.PodSpec{Containers: []corev1.Container{{
		Name: "app", Image: "bench",
		Env: []corev1.EnvVar{{Name: "DB_PASSWORD", ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: secretName}, Key: key,
			},
		}}},
	}}}
}

func podSpec() corev1.PodSpec { return podSpecWithKey("password") }

func owner(apiVersion, kind, name string) []metav1.OwnerReference {
	yes := true
	return []metav1.OwnerReference{{APIVersion: apiVersion, Kind: kind, Name: name, UID: types.UID(name), Controller: &yes}}
}

func objectMeta(name string, owners []metav1.OwnerReference) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: namespace, UID: types.UID(name), OwnerReferences: owners}
}

func runningPod(name, ip string, started time.Time, owners []metav1.OwnerReference) *corev1.Pod {
	at := metav1.NewTime(started)
	return &corev1.Pod{
		ObjectMeta: objectMeta(name, owners),
		Spec:       podSpec(),
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning, PodIP: ip, PodIPs: []corev1.PodIP{{IP: ip}}, StartTime: &at,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "app", Ready: true,
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: at}},
			}},
		},
	}
}

// newCluster builds a rolled API Deployment, the optional CronJob and the CRs.
func newCluster(s *Scenario, t0 time.Time) (client.Client, error) {
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return nil, err
	}
	if err := securityv1alpha1.AddToScheme(scheme); err != nil {
		return nil, err
	}
	one := int32(1)
	distributed := metav1.NewTime(t0)
	apiKey := "password"
	var keyMapping *securityv1alpha1.KeyMapping
	if s.OldKeyAfterRestart {
		apiKey = "password-old"
		keyMapping = &securityv1alpha1.KeyMapping{
			OldKeyField: "password-old",
			NewKeyField: "password-new",
		}
	}
	rotation := &securityv1alpha1.CredentialRotation{
		ObjectMeta: metav1.ObjectMeta{Name: crName, Namespace: namespace, Generation: 1},
		Spec: securityv1alpha1.CredentialRotationSpec{
			TargetSecretRef: securityv1alpha1.SecretNameRef{Name: secretName},
			KeyMapping:      keyMapping,
			ProviderRef:     securityv1alpha1.ProviderRef{Name: "pg"},
			Target:          securityv1alpha1.Target{Identity: identity},
			DistributedAt:   &distributed,
			RevocationPolicy: &securityv1alpha1.RevocationPolicy{
				MinObservationWindow: s.Window.String(),
				ScheduleSlackPercent: int32(s.Slack), //nolint:gosec // 100..200
			},
		},
	}
	provider := &securityv1alpha1.ProviderConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "pg"},
		Spec:       securityv1alpha1.ProviderConfigSpec{AllowedNamespaces: []string{namespace}},
		Status: securityv1alpha1.ProviderConfigStatus{Conditions: []metav1.Condition{{
			Type: "Ready", Status: metav1.ConditionTrue, Reason: "Validated", LastTransitionTime: distributed,
		}}},
	}
	apiPod := runningPod("api-pod", "10.1.0.11", t0.Add(time.Second), owner("apps/v1", "ReplicaSet", "api-rs"))
	apiPod.Spec = podSpecWithKey(apiKey)
	if s.NilStartTimePod {
		apiPod.Status.Phase = corev1.PodPending
		apiPod.Status.StartTime = nil
		apiPod.Status.ContainerStatuses = nil
	}
	objs := []client.Object{
		rotation, provider,
		&appsv1.Deployment{
			ObjectMeta: objectMeta("api", nil),
			Spec:       appsv1.DeploymentSpec{Replicas: &one, Template: corev1.PodTemplateSpec{Spec: podSpecWithKey(apiKey)}},
			Status:     appsv1.DeploymentStatus{UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1},
		},
		&appsv1.ReplicaSet{ObjectMeta: objectMeta("api-rs", owner("apps/v1", "Deployment", "api"))},
		apiPod,
	}
	if s.CronPeriod > 0 {
		objs = append(objs, &batchv1.CronJob{
			ObjectMeta: objectMeta("report", nil),
			Spec: batchv1.CronJobSpec{
				Schedule: fmt.Sprintf("*/%d * * * *", int(s.CronPeriod/time.Minute)),
				JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{
					Template: corev1.PodTemplateSpec{Spec: podSpec()},
				}},
			},
		})
	}
	mapper := meta.NewDefaultRESTMapper(nil)
	return fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(mapper).WithObjects(objs...).
		WithStatusSubresource(&securityv1alpha1.CredentialRotation{}, &securityv1alpha1.ProviderConfig{}).
		Build(), nil
}

// syncRuns creates and removes CronJob pods so the cluster matches the script.
func syncRuns(ctx context.Context, c client.Client, s *Scenario, t0 time.Time, at time.Duration, live map[int]bool) error {
	for i, run := range s.Runs {
		want := at >= run.From && at < run.To
		if want == live[i] {
			continue
		}
		job := &batchv1.Job{
			ObjectMeta: objectMeta(fmt.Sprintf("report-%d", i), owner("batch/v1", "CronJob", "report")),
			Spec:       batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: podSpec()}},
		}
		pod := runningPod(job.Name+"-pod", addrCronPod, t0.Add(run.From), owner("batch/v1", "Job", job.Name))
		for _, obj := range []client.Object{job, pod} {
			var err error
			if want {
				err = c.Create(ctx, obj)
			} else {
				err = c.Delete(ctx, obj)
			}
			if err != nil {
				return fmt.Errorf("sync CronJob pod: %w", err)
			}
		}
		live[i] = want
	}
	return nil
}
