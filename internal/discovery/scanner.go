package discovery

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Consumer kinds, as in the API.
const (
	KindCronJob     = "CronJob"
	KindDaemonSet   = "DaemonSet"
	KindDeployment  = "Deployment"
	KindJob         = "Job"
	KindStatefulSet = "StatefulSet"
)

// EdgeInferred is the edge every consumer has at this stage: the link is read from
// a template, not observed on a running pod.
const EdgeInferred = "inferred"

const (
	// DefaultMaxConsumers caps how many matching consumers are returned.
	DefaultMaxConsumers = 500
	// DefaultPageSize is the page size of every List call.
	DefaultPageSize = 100
)

var (
	ErrNamespaceRequired  = errors.New("discovery: a namespace is required; the scanner never lists across namespaces")
	ErrSecretNameRequired = errors.New("discovery: a Secret name is required")
)

// Consumer is a workload whose pod template references the Secret.
type Consumer struct {
	Kind           string
	Name           string
	Schedule       string // CronJobs only
	Edge           string
	ReferenceKinds []string // sorted, without duplicates
	Match          Match
}

// Result is what a scan found.
type Result struct {
	Consumers []Consumer // sorted by Kind, then Name
	// Truncated is true when there are more matching consumers than were returned.
	Truncated bool
}

// Scanner lists the workloads of one namespace and inspects their pod templates.
//
// It lists Deployments, StatefulSets, DaemonSets, CronJobs and Jobs, always with
// client.InNamespace and a page size. It never calls Get, never reads Secrets and
// never lists across namespaces. It does not scan bare Pods, ReplicaSets or custom
// workload kinds (docs/THREAT_MODEL.md).
//
// Reader should read from the API server (mgr.GetAPIReader()) because a cached
// reader may not support continue tokens. How the cache is scoped is a separate
// decision, made before the scanner is wired into the controller.
type Scanner struct {
	Reader       client.Reader
	MaxConsumers int   // zero means DefaultMaxConsumers
	PageSize     int64 // zero means DefaultPageSize
}

// Scan is ScanWithKeys with no key mapping: the key usage flags stay false.
func (s *Scanner) Scan(ctx context.Context, namespace, secretName string) (Result, error) {
	return s.ScanWithKeys(ctx, namespace, secretName, KeyNames{})
}

// ScanWithKeys returns the consumers in the namespace whose pod templates
// reference the Secret, classified against the key names.
// On any error it returns an empty Result and the error, never a partial answer.
func (s *Scanner) ScanWithKeys(ctx context.Context, namespace, secretName string, keys KeyNames) (Result, error) {
	if namespace == "" {
		return Result{}, ErrNamespaceRequired
	}
	if secretName == "" {
		return Result{}, ErrSecretNameRequired
	}
	if s == nil || s.Reader == nil {
		return Result{}, errors.New("discovery: the Scanner has no Reader")
	}
	limit := s.MaxConsumers
	if limit <= 0 {
		limit = DefaultMaxConsumers
	}
	page := s.PageSize
	if page <= 0 {
		page = DefaultPageSize
	}

	c := &collector{secret: secretName, keys: keys, limit: limit, cron: map[string]Match{}}

	// CronJobs come before Jobs so that Jobs can be folded into them as they are read.
	steps := []struct {
		name    string
		newList func() client.ObjectList
		visit   func(client.ObjectList) bool
	}{
		{"Deployments", func() client.ObjectList { return &appsv1.DeploymentList{} }, func(l client.ObjectList) bool {
			list := l.(*appsv1.DeploymentList)
			for i := range list.Items {
				d := &list.Items[i]
				if c.addTemplate(KindDeployment, d.Name, "", &d.Spec.Template) {
					return true
				}
			}
			return false
		}},
		{"StatefulSets", func() client.ObjectList { return &appsv1.StatefulSetList{} }, func(l client.ObjectList) bool {
			list := l.(*appsv1.StatefulSetList)
			for i := range list.Items {
				d := &list.Items[i]
				if c.addTemplate(KindStatefulSet, d.Name, "", &d.Spec.Template) {
					return true
				}
			}
			return false
		}},
		{"DaemonSets", func() client.ObjectList { return &appsv1.DaemonSetList{} }, func(l client.ObjectList) bool {
			list := l.(*appsv1.DaemonSetList)
			for i := range list.Items {
				d := &list.Items[i]
				if c.addTemplate(KindDaemonSet, d.Name, "", &d.Spec.Template) {
					return true
				}
			}
			return false
		}},
		{"CronJobs", func() client.ObjectList { return &batchv1.CronJobList{} }, func(l client.ObjectList) bool {
			list := l.(*batchv1.CronJobList)
			for i := range list.Items {
				cj := &list.Items[i]
				if c.addCronJob(cj) {
					return true
				}
			}
			return false
		}},
		{"Jobs", func() client.ObjectList { return &batchv1.JobList{} }, func(l client.ObjectList) bool {
			list := l.(*batchv1.JobList)
			for i := range list.Items {
				if c.addJob(&list.Items[i]) {
					return true
				}
			}
			return false
		}},
	}

	for _, step := range steps {
		if c.truncated {
			break
		}
		if err := s.paginate(ctx, namespace, page, step.newList, step.visit); err != nil {
			return Result{}, fmt.Errorf("discovery: listing %s in namespace %q: %w", step.name, namespace, err)
		}
	}
	return c.result(), nil
}

// paginate reads one kind page by page, always within the namespace.
func (s *Scanner) paginate(ctx context.Context, namespace string, page int64,
	newList func() client.ObjectList, visit func(client.ObjectList) bool) error {
	token := ""
	for {
		list := newList()
		opts := []client.ListOption{client.InNamespace(namespace), client.Limit(page)}
		if token != "" {
			opts = append(opts, client.Continue(token))
		}
		if err := s.Reader.List(ctx, list, opts...); err != nil {
			return err
		}
		if stop := visit(list); stop {
			return nil
		}
		token = list.GetContinue()
		if token == "" {
			return nil
		}
	}
}

type collector struct {
	secret    string
	keys      KeyNames
	limit     int
	consumers []Consumer
	truncated bool
	cron      map[string]Match // matching CronJobs by name
}

// record adds a consumer. It returns true, and marks the result truncated, when one
// more consumer exists beyond the limit, so scanning can stop.
func (c *collector) record(kind, name, schedule string, m Match) bool {
	if len(c.consumers) >= c.limit {
		c.truncated = true
		return true
	}
	m = m.Classify(c.keys)
	c.consumers = append(c.consumers, Consumer{
		Kind: kind, Name: name, Schedule: schedule, Edge: EdgeInferred,
		ReferenceKinds: referenceKinds(m), Match: m,
	})
	return false
}

func (c *collector) addTemplate(kind, name, schedule string, tpl *corev1.PodTemplateSpec) bool {
	m := InspectPodTemplate(tpl, c.secret)
	if !m.Matched {
		return false
	}
	return c.record(kind, name, schedule, m)
}

func (c *collector) addCronJob(cj *batchv1.CronJob) bool {
	m := InspectPodTemplate(&cj.Spec.JobTemplate.Spec.Template, c.secret)
	if !m.Matched {
		return false
	}
	c.cron[cj.Name] = m
	return c.record(KindCronJob, cj.Name, cj.Spec.Schedule, m)
}

// addJob folds a Job into its CronJob only when the CronJob also matches AND the Job
// uses the Secret in the same way (every key, or the same keys). A Job started from
// an older template may still use the old key, so it must stay visible.
func (c *collector) addJob(job *batchv1.Job) bool {
	m := InspectPodTemplate(&job.Spec.Template, c.secret)
	if !m.Matched {
		return false
	}
	owner := metav1.GetControllerOf(job)
	if owner != nil && owner.Kind == "CronJob" && strings.HasPrefix(owner.APIVersion, "batch/") {
		if parent, ok := c.cron[owner.Name]; ok && sameUse(parent, m) {
			return false
		}
	}
	return c.record(KindJob, job.Name, "", m)
}

func (c *collector) result() Result {
	sort.Slice(c.consumers, func(i, j int) bool {
		a, b := c.consumers[i], c.consumers[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Name < b.Name
	})
	return Result{Consumers: c.consumers, Truncated: c.truncated}
}

func sameUse(a, b Match) bool {
	return a.AllKeys == b.AllKeys && slices.Equal(a.Keys, b.Keys)
}

func referenceKinds(m Match) []string {
	var kinds []string
	for _, r := range m.Refs {
		kinds = append(kinds, r.Kind)
	}
	slices.Sort(kinds)
	return slices.Compact(kinds)
}
