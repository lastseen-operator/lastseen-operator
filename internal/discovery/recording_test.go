package discovery

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var errForbidden = errors.New("recording reader: forbidden call")

type listCall struct {
	kind      string
	namespace string
	limit     int64
	continued bool
}

// recordingReader wraps a client.Reader and reports a violation of the scanner's
// contract: any Get, any List of Secrets, any List without a namespace or a limit.
type recordingReader struct {
	inner  client.Reader
	report func(string)

	mu    sync.Mutex
	lists []listCall
}

func (r *recordingReader) Get(_ context.Context, _ client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	r.report(fmt.Sprintf("the scanner called Get on %T; it must only List", obj))
	return errForbidden
}

func (r *recordingReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	lo := &client.ListOptions{}
	lo.ApplyOptions(opts)
	kind := fmt.Sprintf("%T", list)
	switch {
	case isSecretList(list):
		r.report("the scanner listed Secrets; it must never read them")
		return errForbidden
	case lo.Namespace == "":
		r.report(fmt.Sprintf("the scanner listed %s without a namespace", kind))
		return errForbidden
	case lo.Limit <= 0:
		r.report(fmt.Sprintf("the scanner listed %s without a page size", kind))
		return errForbidden
	}
	r.mu.Lock()
	r.lists = append(r.lists, listCall{kind: kind, namespace: lo.Namespace, limit: lo.Limit, continued: lo.Continue != ""})
	r.mu.Unlock()
	return r.inner.List(ctx, list, opts...)
}

func isSecretList(list client.ObjectList) bool {
	if _, ok := list.(*corev1.SecretList); ok {
		return true
	}
	return strings.Contains(fmt.Sprintf("%T", list), "Secret")
}

func (r *recordingReader) callsFor(kindContains string) []listCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []listCall
	for _, c := range r.lists {
		if strings.Contains(c.kind, kindContains) {
			out = append(out, c)
		}
	}
	return out
}

func (r *recordingReader) namespaces() map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]bool{}
	for _, c := range r.lists {
		out[c.namespace] = true
	}
	return out
}

type okReader struct{}

func (okReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return nil
}
func (okReader) List(context.Context, client.ObjectList, ...client.ListOption) error { return nil }

// A guard that never fails proves nothing: show that the recording reader catches each violation.
func TestRecordingReaderCatchesViolations(t *testing.T) {
	var reports []string
	rr := &recordingReader{inner: okReader{}, report: func(m string) { reports = append(reports, m) }}
	ctx := context.Background()

	// Baseline: a legitimate call is allowed and reports nothing.
	if err := rr.List(ctx, &corev1.PodList{}, client.InNamespace("team-a"), client.Limit(10)); err != nil || len(reports) != 0 {
		t.Fatalf("a legitimate call was rejected: err=%v reports=%v", err, reports)
	}
	faults := []struct {
		name string
		call func() error
	}{
		{"Get", func() error { return rr.Get(ctx, client.ObjectKey{Name: "x"}, &corev1.Pod{}) }},
		{"listing Secrets", func() error {
			return rr.List(ctx, &corev1.SecretList{}, client.InNamespace("team-a"), client.Limit(10))
		}},
		{"no namespace", func() error { return rr.List(ctx, &corev1.PodList{}, client.Limit(10)) }},
		{"no limit", func() error { return rr.List(ctx, &corev1.PodList{}, client.InNamespace("team-a")) }},
	}
	for _, f := range faults {
		before := len(reports)
		if err := f.call(); !errors.Is(err, errForbidden) {
			t.Errorf("%s: expected the forbidden error, got %v", f.name, err)
		}
		if len(reports) != before+1 {
			t.Errorf("%s: expected exactly one report", f.name)
		}
	}
}
