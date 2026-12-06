package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/lastseen-operator/lastseen-operator/internal/verdict"
)

var update = flag.Bool("update", false, "rewrite golden files in testdata/")

const (
	testNS     = "payments"
	testSecret = "db-credentials"
	sentinel   = "SENTINEL_SECRET_VALUE_99182"
)

var fixedNow = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

// ---------------------------------------------------------------------------
// Test doubles
// ---------------------------------------------------------------------------

type recordedCall struct {
	Verb      string
	Type      string
	Namespace string
	Name      string
}

// recordingReader records every Get and List that reaches it.
type recordingReader struct {
	inner client.Reader
	mu    sync.Mutex
	calls []recordedCall
}

func (r *recordingReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	r.mu.Lock()
	r.calls = append(r.calls, recordedCall{Verb: "Get", Type: fmt.Sprintf("%T", obj), Namespace: key.Namespace, Name: key.Name})
	r.mu.Unlock()
	return r.inner.Get(ctx, key, obj, opts...)
}

func (r *recordingReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	lo := &client.ListOptions{}
	lo.ApplyOptions(opts)
	r.mu.Lock()
	r.calls = append(r.calls, recordedCall{Verb: "List", Type: fmt.Sprintf("%T", list), Namespace: lo.Namespace})
	r.mu.Unlock()
	return r.inner.List(ctx, list, opts...)
}

func (r *recordingReader) snapshot() []recordedCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedCall(nil), r.calls...)
}

// faultReader injects errors below the recording layer.
type faultReader struct {
	inner   client.Reader
	listErr func(list client.ObjectList) error
	getErr  func(obj client.Object) error
}

func (f *faultReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if f.getErr != nil {
		if err := f.getErr(obj); err != nil {
			return err
		}
	}
	return f.inner.Get(ctx, key, obj, opts...)
}

func (f *faultReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if f.listErr != nil {
		if err := f.listErr(list); err != nil {
			return err
		}
	}
	return f.inner.List(ctx, list, opts...)
}

// ---------------------------------------------------------------------------
// Fixtures
// ---------------------------------------------------------------------------

func fakeReader(t testing.TB, objs ...client.Object) client.Reader {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatalf("registering scheme: %v", err)
	}
	return fake.NewClientBuilder().WithScheme(s).WithObjects(objs...).Build()
}

// tpl references the Secret through envFrom (all keys) when key is empty,
// otherwise through one secretKeyRef.
func tpl(secret, key string) corev1.PodTemplateSpec {
	c := corev1.Container{Name: "app", Image: "example/app:1"}
	if key == "" {
		c.EnvFrom = []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: secret},
		}}}
	} else {
		c.Env = []corev1.EnvVar{{Name: "DB_PASSWORD", ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: secret},
				Key:                  key,
			},
		}}}
	}
	return corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{c}}}
}

func meta(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Namespace: testNS, Name: name} }

func deployment(name, secret, key string) *appsv1.Deployment {
	return &appsv1.Deployment{ObjectMeta: meta(name), Spec: appsv1.DeploymentSpec{Template: tpl(secret, key)}}
}

func statefulSet(name, secret, key string) *appsv1.StatefulSet {
	return &appsv1.StatefulSet{ObjectMeta: meta(name), Spec: appsv1.StatefulSetSpec{Template: tpl(secret, key)}}
}

func daemonSet(name, secret, key string) *appsv1.DaemonSet {
	return &appsv1.DaemonSet{ObjectMeta: meta(name), Spec: appsv1.DaemonSetSpec{Template: tpl(secret, key)}}
}

func cronJob(name, secret, key string) *batchv1.CronJob {
	return &batchv1.CronJob{ObjectMeta: meta(name), Spec: batchv1.CronJobSpec{
		Schedule:    "*/5 * * * *",
		JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{Template: tpl(secret, key)}},
	}}
}

func job(name, secret, key, ownerCron string) *batchv1.Job {
	m := meta(name)
	if ownerCron != "" {
		ctrl := true
		m.OwnerReferences = []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "CronJob", Name: ownerCron, Controller: &ctrl}}
	}
	return &batchv1.Job{ObjectMeta: m, Spec: batchv1.JobSpec{Template: tpl(secret, key)}}
}

// secretObj holds the sentinel as the value of every key.
func secretObj(keys ...string) *corev1.Secret {
	data := map[string][]byte{}
	for _, k := range keys {
		data[k] = []byte(sentinel)
	}
	return &corev1.Secret{ObjectMeta: meta(testSecret), Data: data}
}

func baseOpts(output string, checkKeys bool) ScanOptions {
	return ScanOptions{Namespace: testNS, Secret: testSecret, Output: output, Timeout: 15 * time.Second, CheckKeys: checkKeys}
}

// ---------------------------------------------------------------------------
// Invariant helpers (run on every Execute call)
// ---------------------------------------------------------------------------

type outcome struct {
	code   int
	stdout string
	stderr string
	rec    *recordingReader
}

func assertNoSafe(t *testing.T, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if strings.Contains(strings.ToLower(s), "safe") {
			t.Fatalf("output contains the forbidden word (C9):\n%s", s)
		}
	}
}

func assertNoSentinel(t *testing.T, texts ...string) {
	t.Helper()
	enc := base64.StdEncoding.EncodeToString([]byte(sentinel))
	for _, s := range texts {
		if strings.Contains(s, sentinel) || strings.Contains(s, enc) {
			t.Fatalf("a Secret value leaked into output (R4/ADR-005):\n%s", s)
		}
	}
}

// assertReadOnly checks every call that reached the underlying reader (C4).
func assertReadOnly(t *testing.T, rec *recordingReader, opts ScanOptions) {
	t.Helper()
	for _, c := range rec.snapshot() {
		switch c.Verb {
		case "List":
			if c.Namespace != opts.Namespace {
				t.Errorf("List %s without client.InNamespace(%q): namespace=%q", c.Type, opts.Namespace, c.Namespace)
			}
			if strings.Contains(c.Type, "Secret") {
				t.Errorf("a Secret list was attempted: %s", c.Type)
			}
		case "Get":
			if !opts.CheckKeys {
				t.Errorf("Get %s issued although --check-keys is false", c.Type)
			}
			if !strings.Contains(c.Type, "Secret") || c.Name != opts.Secret || c.Namespace != opts.Namespace {
				t.Errorf("unexpected Get: %+v", c)
			}
		default:
			t.Errorf("unexpected verb %q", c.Verb)
		}
	}
}

func countSecretGets(rec *recordingReader) int {
	n := 0
	for _, c := range rec.snapshot() {
		if c.Verb == "Get" && strings.Contains(c.Type, "Secret") {
			n++
		}
	}
	return n
}

func execute(t *testing.T, opts ScanOptions, inner client.Reader) outcome {
	t.Helper()
	rec := &recordingReader{inner: inner}
	var so, se bytes.Buffer
	code := Execute(context.Background(), opts, rec, fixedNow, &so, &se)
	o := outcome{code: code, stdout: so.String(), stderr: se.String(), rec: rec}
	assertNoSafe(t, o.stdout, o.stderr)
	assertNoSentinel(t, o.stdout, o.stderr)
	assertReadOnly(t, rec, opts)
	return o
}

// ---------------------------------------------------------------------------
// Minimal JSON Schema validator (subset used by schemas/lastseen.scan.v1.schema.json)
// ---------------------------------------------------------------------------

func loadSchema(t testing.TB) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "schemas", "lastseen.scan.v1.schema.json"))
	if err != nil {
		t.Fatalf("reading schema: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("parsing schema: %v", err)
	}
	return m
}

func resolveRef(root map[string]any, ref string) (map[string]any, error) {
	if !strings.HasPrefix(ref, "#/") {
		return nil, fmt.Errorf("unsupported $ref %q", ref)
	}
	var cur any = root
	for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("bad $ref %q", ref)
		}
		cur = m[part]
	}
	out, ok := cur.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("$ref %q does not point at a schema", ref)
	}
	return out, nil
}

func typeMatches(tn string, v any) bool {
	switch tn {
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "integer":
		f, ok := v.(float64)
		return ok && f == math.Trunc(f)
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "null":
		return v == nil
	}
	return false
}

func validateNode(root, node map[string]any, v any, path string) []string {
	var errs []string
	if ref, ok := node["$ref"].(string); ok {
		target, err := resolveRef(root, ref)
		if err != nil {
			return []string{path + ": " + err.Error()}
		}
		return validateNode(root, target, v, path)
	}
	if c, ok := node["const"]; ok && !reflect.DeepEqual(c, v) {
		errs = append(errs, fmt.Sprintf("%s: expected const %v, got %v", path, c, v))
	}
	if e, ok := node["enum"].([]any); ok {
		found := false
		for _, x := range e {
			if reflect.DeepEqual(x, v) {
				found = true
			}
		}
		if !found {
			errs = append(errs, fmt.Sprintf("%s: value %v not in enum %v", path, v, e))
		}
	}
	if tn, ok := node["type"].(string); ok && !typeMatches(tn, v) {
		return append(errs, fmt.Sprintf("%s: expected type %s, got %T", path, tn, v))
	}
	switch tv := v.(type) {
	case string:
		if p, ok := node["pattern"].(string); ok && !regexp.MustCompile(p).MatchString(tv) {
			errs = append(errs, fmt.Sprintf("%s: %q does not match %s", path, tv, p))
		}
		if m, ok := node["minLength"].(float64); ok && float64(len([]rune(tv))) < m {
			errs = append(errs, fmt.Sprintf("%s: shorter than %v", path, m))
		}
	case map[string]any:
		props, _ := node["properties"].(map[string]any)
		if req, ok := node["required"].([]any); ok {
			for _, r := range req {
				name, _ := r.(string)
				if _, present := tv[name]; !present {
					errs = append(errs, fmt.Sprintf("%s: missing required property %q", path, name))
				}
			}
		}
		keys := make([]string, 0, len(tv))
		for k := range tv {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if sub, ok := props[k].(map[string]any); ok {
				errs = append(errs, validateNode(root, sub, tv[k], path+"."+k)...)
			} else if ap, ok := node["additionalProperties"].(bool); ok && !ap {
				errs = append(errs, fmt.Sprintf("%s: unexpected property %q", path, k))
			}
		}
	case []any:
		if items, ok := node["items"].(map[string]any); ok {
			for i, it := range tv {
				errs = append(errs, validateNode(root, items, it, fmt.Sprintf("%s[%d]", path, i))...)
			}
		}
	}
	return errs
}

func schemaErrors(t testing.TB, doc string) []string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, doc)
	}
	root := loadSchema(t)
	return validateNode(root, root, v, "$")
}

func parseJSON(t testing.TB, doc string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(doc), &m); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, doc)
	}
	return m
}

func jsonPath(t testing.TB, m map[string]any, keys ...string) any {
	t.Helper()
	var cur any = m
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("path %v: %T is not an object", keys, cur)
		}
		cur = mm[k]
	}
	return cur
}

func TestSchemaFileIsWellFormed(t *testing.T) {
	root := loadSchema(t)
	if root["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
		t.Fatalf("unexpected $schema: %v", root["$schema"])
	}
	props, _ := root["properties"].(map[string]any)
	sv, _ := props["schemaVersion"].(map[string]any)
	if sv["const"] != JSONSchemaVersion {
		t.Fatalf("schema pins %v, code emits %q", sv["const"], JSONSchemaVersion)
	}
}

func TestSchemaRejectsInvalidDocuments(t *testing.T) {
	o := execute(t, baseOpts("json", false), fakeReader(t))
	if errs := schemaErrors(t, o.stdout); len(errs) != 0 {
		t.Fatalf("baseline output must validate: %v", errs)
	}
	mutate := func(f func(m map[string]any)) string {
		m := parseJSON(t, o.stdout)
		f(m)
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	cases := map[string]string{
		"extra top-level property": mutate(func(m map[string]any) { m["extra"] = true }),
		"wrong schemaVersion":      mutate(func(m map[string]any) { m["schemaVersion"] = "lastseen.scan/v2" }),
		"unknown result":           mutate(func(m map[string]any) { m["result"] = "Fine" }),
		"missing scan":             mutate(func(m map[string]any) { delete(m, "scan") }),
		"exitCode 1":               mutate(func(m map[string]any) { m["exitCode"] = float64(1) }),
		"bad verdict hash": mutate(func(m map[string]any) {
			m["verdict"].(map[string]any)["verdict"].(map[string]any)["verdictHash"] = "xyz"
		}),
	}
	for name, doc := range cases {
		if errs := schemaErrors(t, doc); len(errs) == 0 {
			t.Errorf("%s: schema accepted an invalid document", name)
		}
	}
}

// ---------------------------------------------------------------------------
// Exit code matrix (0 / 2), run in text and JSON mode
// ---------------------------------------------------------------------------

type matrixCase struct {
	name          string
	objs          func() []client.Object
	getErr        func(obj client.Object) error
	checkKeys     bool
	wantCode      int
	wantResult    string
	wantComplete  bool
	wantTruncated bool
	wantKeyStatus string
}

func manyDeployments(n int) []client.Object {
	out := make([]client.Object, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, deployment(fmt.Sprintf("web-%04d", i), testSecret, ""))
	}
	return out
}

func matrixCases() []matrixCase {
	return []matrixCase{
		{
			name:         "exit0 complete scan, no consumers",
			objs:         func() []client.Object { return []client.Object{deployment("unrelated", "other-secret", "")} },
			wantCode:     ExitOK,
			wantResult:   ResultNoKnownConsumers,
			wantComplete: true,
		},
		{
			name:         "exit2 deployment consumer",
			objs:         func() []client.Object { return []client.Object{deployment("api", testSecret, "password")} },
			wantCode:     ExitFindings,
			wantResult:   ResultConsumersFound,
			wantComplete: true,
		},
		{
			name:         "exit2 cronjob consumer",
			objs:         func() []client.Object { return []client.Object{cronJob("nightly", testSecret, "password")} },
			wantCode:     ExitFindings,
			wantResult:   ResultConsumersFound,
			wantComplete: true,
		},
		{
			name:         "exit2 orphan job consumer",
			objs:         func() []client.Object { return []client.Object{job("migrate", testSecret, "password", "")} },
			wantCode:     ExitFindings,
			wantResult:   ResultConsumersFound,
			wantComplete: true,
		},
		{
			name:          "exit2 truncated consumer list",
			objs:          func() []client.Object { return manyDeployments(discovery501()) },
			wantCode:      ExitFindings,
			wantResult:    ResultConsumersFound,
			wantComplete:  false,
			wantTruncated: true,
		},
		{
			name:          "exit0 check-keys complete, no consumers",
			objs:          func() []client.Object { return []client.Object{secretObj("password")} },
			checkKeys:     true,
			wantCode:      ExitOK,
			wantResult:    ResultNoKnownConsumers,
			wantComplete:  true,
			wantKeyStatus: KeyStatusComplete,
		},
		{
			name: "exit2 check-keys complete with consumer",
			objs: func() []client.Object {
				return []client.Object{deployment("api", testSecret, "password"), secretObj("password")}
			},
			checkKeys:     true,
			wantCode:      ExitFindings,
			wantResult:    ResultConsumersFound,
			wantComplete:  true,
			wantKeyStatus: KeyStatusComplete,
		},
		{
			name: "exit2 check-keys missing keys",
			objs: func() []client.Object {
				return []client.Object{deployment("api", testSecret, "password"), secretObj("username")}
			},
			checkKeys:     true,
			wantCode:      ExitFindings,
			wantResult:    ResultConsumersFound,
			wantComplete:  false,
			wantKeyStatus: KeyStatusMissingKeys,
		},
		{
			name:          "exit2 check-keys secret not found",
			objs:          func() []client.Object { return nil },
			checkKeys:     true,
			wantCode:      ExitFindings,
			wantResult:    ResultScanIncomplete,
			wantComplete:  false,
			wantKeyStatus: KeyStatusSecretNotFound,
		},
		{
			name: "exit2 check-keys secret forbidden",
			objs: func() []client.Object { return nil },
			getErr: func(client.Object) error {
				return apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, testSecret, errors.New("denied"))
			},
			checkKeys:     true,
			wantCode:      ExitFindings,
			wantResult:    ResultScanIncomplete,
			wantComplete:  false,
			wantKeyStatus: KeyStatusSecretDenied,
		},
	}
}

// discovery501 is one more than discovery.DefaultMaxConsumers (500).
func discovery501() int { return 501 }

func TestExitMatrix(t *testing.T) {
	for _, tc := range matrixCases() {
		t.Run(tc.name, func(t *testing.T) {
			build := func() client.Reader {
				return &faultReader{inner: fakeReader(t, tc.objs()...), getErr: tc.getErr}
			}

			// Text mode.
			text := execute(t, baseOpts("text", tc.checkKeys), build())
			if text.code != tc.wantCode {
				t.Fatalf("text: exit code %d, want %d\n%s%s", text.code, tc.wantCode, text.stdout, text.stderr)
			}
			if !strings.Contains(text.stdout, "Result: "+tc.wantResult+"\n") {
				t.Errorf("text output lacks %q:\n%s", "Result: "+tc.wantResult, text.stdout)
			}
			if tc.wantCode == ExitOK {
				if !strings.Contains(text.stdout, noConsumersSentence) {
					t.Errorf("exit 0 text lacks the required sentence:\n%s", text.stdout)
				}
				if !strings.Contains(text.stdout, "Blind spots (limits of this check)") {
					t.Errorf("exit 0 text lacks the blind-spot heading:\n%s", text.stdout)
				}
				for _, bs := range verdict.DefaultBlindSpots {
					if !strings.Contains(text.stdout, bs) {
						t.Errorf("exit 0 text lacks blind spot %q", bs)
					}
				}
				if strings.Contains(text.stdout, "Verdict:") {
					t.Errorf("exit 0 text must not render a verdict line:\n%s", text.stdout)
				}
			}

			// JSON mode.
			js := execute(t, baseOpts("json", tc.checkKeys), build())
			if js.code != tc.wantCode {
				t.Fatalf("json: exit code %d, want %d\n%s%s", js.code, tc.wantCode, js.stdout, js.stderr)
			}
			if errs := schemaErrors(t, js.stdout); len(errs) != 0 {
				t.Fatalf("JSON does not match the schema: %v\n%s", errs, js.stdout)
			}
			m := parseJSON(t, js.stdout)
			if got := jsonPath(t, m, "result"); got != tc.wantResult {
				t.Errorf("result = %v, want %v", got, tc.wantResult)
			}
			if got := jsonPath(t, m, "exitCode"); got != float64(tc.wantCode) {
				t.Errorf("exitCode = %v, want %d", got, tc.wantCode)
			}
			if got := jsonPath(t, m, "scan", "complete"); got != tc.wantComplete {
				t.Errorf("scan.complete = %v, want %v", got, tc.wantComplete)
			}
			if got := jsonPath(t, m, "scan", "truncated"); got != tc.wantTruncated {
				t.Errorf("scan.truncated = %v, want %v", got, tc.wantTruncated)
			}
			if tc.wantKeyStatus != "" {
				if got := jsonPath(t, m, "keyCheck", "status"); got != tc.wantKeyStatus {
					t.Errorf("keyCheck.status = %v, want %v", got, tc.wantKeyStatus)
				}
			} else if _, present := m["keyCheck"]; present {
				t.Errorf("keyCheck present although --check-keys was false")
			}
			if tc.checkKeys && countSecretGets(js.rec) != 1 {
				t.Errorf("expected exactly one Secret GET, got %d", countSecretGets(js.rec))
			}
			if !tc.checkKeys && countSecretGets(js.rec) != 0 {
				t.Errorf("Secret was read without --check-keys")
			}
		})
	}
}

func TestForbiddenOnAnyWorkloadKindIsExit2(t *testing.T) {
	kinds := map[string]func(client.ObjectList) bool{
		"Deployments":  func(l client.ObjectList) bool { _, ok := l.(*appsv1.DeploymentList); return ok },
		"StatefulSets": func(l client.ObjectList) bool { _, ok := l.(*appsv1.StatefulSetList); return ok },
		"DaemonSets":   func(l client.ObjectList) bool { _, ok := l.(*appsv1.DaemonSetList); return ok },
		"CronJobs":     func(l client.ObjectList) bool { _, ok := l.(*batchv1.CronJobList); return ok },
		"Jobs":         func(l client.ObjectList) bool { _, ok := l.(*batchv1.JobList); return ok },
	}
	for name, match := range kinds {
		t.Run(name, func(t *testing.T) {
			deny := func(l client.ObjectList) error {
				if match(l) {
					return apierrors.NewForbidden(schema.GroupResource{Group: "apps", Resource: strings.ToLower(name)}, "", errors.New("rbac denied"))
				}
				return nil
			}
			for _, mode := range []string{"text", "json"} {
				o := execute(t, baseOpts(mode, false), &faultReader{inner: fakeReader(t), listErr: deny})
				if o.code != ExitFindings {
					t.Fatalf("%s: exit code %d, want 2\n%s%s", mode, o.code, o.stdout, o.stderr)
				}
				if mode == "json" {
					if errs := schemaErrors(t, o.stdout); len(errs) != 0 {
						t.Fatalf("schema: %v\n%s", errs, o.stdout)
					}
					m := parseJSON(t, o.stdout)
					if jsonPath(t, m, "result") != ResultScanIncomplete || jsonPath(t, m, "scan", "forbidden") != true || jsonPath(t, m, "scan", "complete") != false {
						t.Errorf("unexpected forbidden report:\n%s", o.stdout)
					}
				} else if !strings.Contains(o.stdout, "Scan error: access was denied") {
					t.Errorf("text output lacks the scan error line:\n%s", o.stdout)
				}
			}
		})
	}
}

func TestJobFoldedIntoCronJob(t *testing.T) {
	r := fakeReader(t, cronJob("nightly", testSecret, "password"), job("nightly-2891", testSecret, "password", "nightly"))
	o := execute(t, baseOpts("json", false), r)
	if o.code != ExitFindings {
		t.Fatalf("exit %d", o.code)
	}
	m := parseJSON(t, o.stdout)
	if n := len(jsonPath(t, m, "scan", "consumers").([]any)); n != 1 {
		t.Fatalf("expected the Job to fold into its CronJob (1 consumer), got %d:\n%s", n, o.stdout)
	}
}

func TestWorkloadNameContainingForbiddenWordIsScrubbed(t *testing.T) {
	r := fakeReader(t, deployment("safe-app", testSecret, "password"))
	text := execute(t, baseOpts("text", false), r)
	if text.code != ExitFindings || !strings.Contains(text.stdout, "s_fe-app") {
		t.Fatalf("expected scrubbed name s_fe-app, exit 2:\n%s", text.stdout)
	}
	js := execute(t, baseOpts("json", false), fakeReader(t, deployment("safe-app", testSecret, "password")))
	if js.code != ExitFindings || !strings.Contains(js.stdout, "s_fe-app") {
		t.Fatalf("expected scrubbed name in JSON:\n%s", js.stdout)
	}
	if errs := schemaErrors(t, js.stdout); len(errs) != 0 {
		t.Fatalf("scrubbed JSON no longer matches the schema: %v", errs)
	}
}

// ---------------------------------------------------------------------------
// Exit code 1
// ---------------------------------------------------------------------------

func TestExit1FlagErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing namespace", []string{"--secret", "s"}, "--namespace is required"},
		{"empty namespace", []string{"--namespace=", "--secret", "s"}, "--namespace is required"},
		{"missing secret", []string{"-n", "ns"}, "--secret is required"},
		{"invalid output", []string{"-n", "ns", "--secret", "s", "-o", "yaml"}, "--output must be text or json"},
		{"timeout zero", []string{"-n", "ns", "--secret", "s", "--timeout", "0"}, "--timeout must be greater than zero"},
		{"timeout zero seconds", []string{"-n", "ns", "--secret", "s", "--timeout", "0s"}, "--timeout must be greater than zero"},
		{"unknown flag", []string{"-n", "ns", "--secret", "s", "--bogus"}, "not defined"},
		{"extra argument", []string{"-n", "ns", "--secret", "s", "extra"}, "unexpected argument"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var so, se bytes.Buffer
			code := RunScan(context.Background(), tc.args, &so, &se)
			if code != ExitError {
				t.Fatalf("exit code %d, want 1", code)
			}
			if so.Len() != 0 {
				t.Errorf("stdout must be empty on exit 1, got %q", so.String())
			}
			if !strings.Contains(se.String(), tc.want) {
				t.Errorf("stderr %q lacks %q", se.String(), tc.want)
			}
			assertNoSafe(t, so.String(), se.String())
		})
	}
}

func TestExit1NonForbiddenAPIError(t *testing.T) {
	boom := func(client.ObjectList) error { return apierrors.NewInternalError(errors.New("boom")) }
	o := execute(t, baseOpts("text", false), &faultReader{inner: fakeReader(t), listErr: boom})
	if o.code != ExitError {
		t.Fatalf("exit code %d, want 1", o.code)
	}
	if o.stdout != "" || !strings.Contains(o.stderr, "boom") {
		t.Errorf("stdout=%q stderr=%q", o.stdout, o.stderr)
	}
}

func TestExit1SecretGetNonForbiddenError(t *testing.T) {
	boom := func(client.Object) error { return apierrors.NewInternalError(errors.New("boom")) }
	o := execute(t, baseOpts("json", true), &faultReader{inner: fakeReader(t), getErr: boom})
	if o.code != ExitError || o.stdout != "" {
		t.Fatalf("exit=%d stdout=%q stderr=%q", o.code, o.stdout, o.stderr)
	}
}

func TestHelpExitsZeroWithoutForbiddenWord(t *testing.T) {
	for _, flagName := range []string{"--help", "-h"} {
		var so, se bytes.Buffer
		code := RunScan(context.Background(), []string{flagName}, &so, &se)
		if code != ExitOK || !strings.Contains(so.String(), "Usage: kubectl-lastseen scan") {
			t.Fatalf("%s: exit=%d stdout=%q stderr=%q", flagName, code, so.String(), se.String())
		}
		assertNoSafe(t, so.String(), se.String())
	}
}

// ---------------------------------------------------------------------------
// Read-only wrapper (C4)
// ---------------------------------------------------------------------------

func newRO(t *testing.T, allowSecret bool, objs ...client.Object) (*ReadOnlyNamespaceClient, *recordingReader) {
	t.Helper()
	rec := &recordingReader{inner: fakeReader(t, objs...)}
	ro, err := NewReadOnlyNamespaceClient(rec, testNS, testSecret, allowSecret)
	if err != nil {
		t.Fatal(err)
	}
	return ro, rec
}

func TestReadOnlyClientMethodSetIsGetAndListOnly(t *testing.T) {
	typ := reflect.TypeOf(&ReadOnlyNamespaceClient{})
	var names []string
	for i := 0; i < typ.NumMethod(); i++ {
		names = append(names, typ.Method(i).Name)
	}
	sort.Strings(names)
	if !reflect.DeepEqual(names, []string{"Get", "List"}) {
		t.Fatalf("exported methods = %v, want [Get List]", names)
	}
}

func TestReadOnlyClientRefusals(t *testing.T) {
	ctx := context.Background()
	key := client.ObjectKey{Namespace: testNS, Name: testSecret}

	t.Run("secret get refused by default", func(t *testing.T) {
		ro, rec := newRO(t, false, secretObj("password"))
		err := ro.Get(ctx, key, &corev1.Secret{})
		if !errors.Is(err, ErrSecretGetNotAllowed) || len(rec.snapshot()) != 0 {
			t.Fatalf("err=%v calls=%v", err, rec.snapshot())
		}
	})
	t.Run("secret get allowed only for the named secret", func(t *testing.T) {
		ro, rec := newRO(t, true, secretObj("password"))
		s := &corev1.Secret{}
		if err := ro.Get(ctx, key, s); err != nil {
			t.Fatal(err)
		}
		wipeSecret(s)
		err := ro.Get(ctx, client.ObjectKey{Namespace: testNS, Name: "another"}, &corev1.Secret{})
		if !errors.Is(err, ErrSecretGetNotAllowed) || len(rec.snapshot()) != 1 {
			t.Fatalf("err=%v calls=%v", err, rec.snapshot())
		}
	})
	t.Run("get in another namespace refused", func(t *testing.T) {
		ro, rec := newRO(t, true)
		err := ro.Get(ctx, client.ObjectKey{Namespace: "other", Name: testSecret}, &corev1.Secret{})
		if !errors.Is(err, ErrNamespaceNotAllowed) || len(rec.snapshot()) != 0 {
			t.Fatalf("err=%v calls=%v", err, rec.snapshot())
		}
	})
	t.Run("secret list refused even with InNamespace and Secret GET allowed", func(t *testing.T) {
		ro, rec := newRO(t, true)
		err := ro.List(ctx, &corev1.SecretList{}, client.InNamespace(testNS))
		if !errors.Is(err, ErrSecretListNotAllowed) || len(rec.snapshot()) != 0 {
			t.Fatalf("err=%v calls=%v", err, rec.snapshot())
		}
	})
	t.Run("list without namespace refused", func(t *testing.T) {
		ro, rec := newRO(t, false)
		err := ro.List(ctx, &appsv1.DeploymentList{})
		if !errors.Is(err, ErrNamespaceNotAllowed) || len(rec.snapshot()) != 0 {
			t.Fatalf("err=%v calls=%v", err, rec.snapshot())
		}
	})
	t.Run("list in another namespace refused", func(t *testing.T) {
		ro, rec := newRO(t, false)
		err := ro.List(ctx, &appsv1.DeploymentList{}, client.InNamespace("other"))
		if !errors.Is(err, ErrNamespaceNotAllowed) || len(rec.snapshot()) != 0 {
			t.Fatalf("err=%v calls=%v", err, rec.snapshot())
		}
	})
	t.Run("list in the allowed namespace passes through", func(t *testing.T) {
		ro, rec := newRO(t, false, deployment("api", testSecret, ""))
		list := &appsv1.DeploymentList{}
		if err := ro.List(ctx, list, client.InNamespace(testNS)); err != nil || len(list.Items) != 1 || len(rec.snapshot()) != 1 {
			t.Fatalf("err=%v items=%d calls=%v", err, len(list.Items), rec.snapshot())
		}
	})
}

func TestNewReadOnlyNamespaceClientValidation(t *testing.T) {
	r := fakeReader(t)
	if _, err := NewReadOnlyNamespaceClient(nil, testNS, "s", false); err == nil {
		t.Error("nil reader accepted")
	}
	if _, err := NewReadOnlyNamespaceClient(r, "", "s", false); err == nil {
		t.Error("empty namespace accepted")
	}
	if _, err := NewReadOnlyNamespaceClient(r, testNS, "", true); err == nil {
		t.Error("Secret GET allowed without a name")
	}
}

func TestNewConfigFromFlagsSetsLimits(t *testing.T) {
	path := writeKubeconfig(t, "http://127.0.0.1:65000")
	cfg, err := NewConfigFromFlags(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.QPS != 50 || cfg.Burst != 100 || cfg.Timeout != 15*time.Second {
		t.Fatalf("QPS=%v Burst=%d Timeout=%v", cfg.QPS, cfg.Burst, cfg.Timeout)
	}
}

// ---------------------------------------------------------------------------
// Secret redaction (R4 / ADR-005 / ADR-009)
// ---------------------------------------------------------------------------

func TestSentinelSecretValueNeverAppears(t *testing.T) {
	for _, mode := range []string{"text", "json"} {
		t.Run(mode, func(t *testing.T) {
			r := fakeReader(t, deployment("api", testSecret, "password"), secretObj("password", "username"))
			o := execute(t, baseOpts(mode, true), r) // execute() also scans for the sentinel
			if o.code != ExitFindings {
				t.Fatalf("exit %d\n%s%s", o.code, o.stdout, o.stderr)
			}
			if countSecretGets(o.rec) != 1 {
				t.Fatalf("expected exactly one Secret GET, got %d", countSecretGets(o.rec))
			}
			if !strings.Contains(o.stdout, "password") {
				t.Errorf("key names should be reported:\n%s", o.stdout)
			}
			assertNoSentinel(t, o.stdout, o.stderr)
			if mode == "json" {
				if errs := schemaErrors(t, o.stdout); len(errs) != 0 {
					t.Fatalf("schema: %v", errs)
				}
				got := jsonPath(t, parseJSON(t, o.stdout), "keyCheck", "secretKeys")
				if !reflect.DeepEqual(got, []any{"password", "username"}) {
					t.Errorf("secretKeys = %v, want sorted names", got)
				}
			}
		})
	}
}

func TestReadSecretKeyNamesSortedAndWipes(t *testing.T) {
	ro, _ := newRO(t, true, secretObj("b", "a", "c"))
	keys, err := readSecretKeyNames(context.Background(), ro, testNS, testSecret)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(keys, []string{"a", "b", "c"}) {
		t.Fatalf("keys = %v", keys)
	}
}

func TestWipeSecretZeroesEveryByteSlice(t *testing.T) {
	a, b := []byte("aaaa"), []byte("bbbbbb")
	s := &corev1.Secret{Data: map[string][]byte{"a": a, "b": b}, StringData: map[string]string{"x": "y"}}
	wipeSecret(s)
	for _, v := range [][]byte{a, b} {
		for _, c := range v {
			if c != 0 {
				t.Fatalf("a byte slice was not zeroed: %v", v)
			}
		}
	}
	if s.Data != nil || s.StringData != nil {
		t.Fatal("Data and StringData must be dropped")
	}
}

// ---------------------------------------------------------------------------
// Golden tests
// ---------------------------------------------------------------------------

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path) //nolint:gosec // test reads golden fixture in testdata/
	if err != nil {
		t.Fatalf("missing golden file %s; run 'go test ./internal/cli -run TestGolden -update' once and review it: %v", path, err)
	}
	if string(want) != got {
		t.Errorf("golden mismatch for %s\n--- want\n%s\n--- got\n%s", path, want, got)
	}
}

func TestGolden(t *testing.T) {
	exit0 := func() client.Reader { return fakeReader(t, deployment("unrelated", "other-secret", "")) }
	exit2 := func() client.Reader {
		return fakeReader(t, deployment("api", testSecret, "password"), cronJob("nightly", testSecret, "password"))
	}
	cases := []struct {
		name  string
		mode  string
		build func() client.Reader
		code  int
	}{
		{"exit0_text", "text", exit0, ExitOK},
		{"exit0_json", "json", exit0, ExitOK},
		{"exit2_text", "text", exit2, ExitFindings},
		{"exit2_json", "json", exit2, ExitFindings},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := execute(t, baseOpts(tc.mode, false), tc.build())
			if o.code != tc.code {
				t.Fatalf("exit %d, want %d\n%s%s", o.code, tc.code, o.stdout, o.stderr)
			}
			if tc.mode == "json" {
				if errs := schemaErrors(t, o.stdout); len(errs) != 0 {
					t.Fatalf("schema: %v\n%s", errs, o.stdout)
				}
			}
			golden(t, tc.name, o.stdout)
		})
	}
}

func TestOutputIsDeterministic(t *testing.T) {
	for _, mode := range []string{"text", "json"} {
		build := func() client.Reader {
			return fakeReader(t, deployment("b", testSecret, "password"), deployment("a", testSecret, "password"), cronJob("c", testSecret, "password"))
		}
		first := execute(t, baseOpts(mode, false), build())
		second := execute(t, baseOpts(mode, false), build())
		if first.stdout != second.stdout {
			t.Errorf("%s output differs between runs", mode)
		}
	}
}

// ---------------------------------------------------------------------------
// C7: zero telemetry, zero DB, no traffic beyond the configured API server
// ---------------------------------------------------------------------------

func writeKubeconfig(t testing.TB, server string) string {
	t.Helper()
	cfg := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: t
  cluster:
    server: %s
contexts:
- name: t
  context:
    cluster: t
    user: u
current-context: t
users:
- name: u
  user: {}
`, server)
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestNoTrafficBeyondConfiguredAPIServer(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"forbidden","reason":"Forbidden","code":403}`)
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	var blocked []string
	orig := http.DefaultTransport
	http.DefaultTransport = &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != u.Host {
				mu.Lock()
				blocked = append(blocked, addr)
				mu.Unlock()
				return nil, fmt.Errorf("blocked dial to %s", addr)
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
	defer func() { http.DefaultTransport = orig }()
	t.Setenv("KUBECONFIG", "")

	kc := writeKubeconfig(t, srv.URL)
	var so, se bytes.Buffer
	code := RunScan(context.Background(), []string{"-n", testNS, "--secret", testSecret, "--kubeconfig", kc, "--timeout", "5s"}, &so, &se)
	assertNoSafe(t, so.String(), se.String())
	if code == ExitOK {
		t.Fatalf("a server that denies everything must not give exit 0:\n%s%s", so.String(), se.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(blocked) != 0 {
		t.Errorf("the CLI dialed addresses other than the API server: %v", blocked)
	}
	if len(paths) == 0 {
		t.Error("the API server saw no request; the test did not exercise the client")
	}
	for _, p := range paths {
		if !strings.HasPrefix(p, "/api") && !strings.HasPrefix(p, "/version") {
			t.Errorf("unexpected request path %q (update or telemetry call?)", p)
		}
	}
}

func TestUnreachableAPIServerIsExit1(t *testing.T) {
	kc := writeKubeconfig(t, "http://127.0.0.1:1")
	var so, se bytes.Buffer
	code := RunScan(context.Background(), []string{"-n", testNS, "--secret", testSecret, "--kubeconfig", kc, "--timeout", "3s"}, &so, &se)
	if code != ExitError || so.Len() != 0 || se.Len() == 0 {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, so.String(), se.String())
	}
	assertNoSafe(t, so.String(), se.String())
}

func cliSourceFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	for _, dir := range []string{".", filepath.Join("..", "..", "cmd", "kubectl-lastseen")} {
		matches, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range matches {
			if !strings.HasSuffix(m, "_test.go") {
				files = append(files, m)
			}
		}
	}
	if len(files) < 3 {
		t.Fatalf("expected the CLI source files, found %v", files)
	}
	return files
}

func TestCLISourceHasNoWriteVerbsTelemetryOrDatabase(t *testing.T) {
	banned := map[string]bool{"Create": true, "Update": true, "Patch": true, "Delete": true, "DeleteCollection": true, "Apply": true}
	bannedImports := []string{
		"database/sql", "github.com/jackc/pgx", "github.com/lib/pq", "github.com/go-sql-driver",
		"go.opentelemetry.io", "github.com/getsentry", "github.com/segmentio", "github.com/prometheus/client_golang", "net/smtp",
	}
	for _, f := range cliSourceFiles(t) {
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", f, err)
		}
		for _, imp := range file.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			for _, b := range bannedImports {
				if strings.HasPrefix(path, b) {
					t.Errorf("%s imports %s (C7: no telemetry or database)", f, path)
				}
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && banned[sel.Sel.Name] {
				t.Errorf("%s uses %s (C4: no write verbs in CLI packages)", f, sel.Sel.Name)
			}
			return true
		})
	}
}

// ---------------------------------------------------------------------------
// 200-workload benchmark (< 2s)
// ---------------------------------------------------------------------------

func pickSecret(i int) string {
	if i%2 == 0 {
		return testSecret
	}
	return "other-secret"
}

// workloads200 builds 200 workloads: 50 Deployments, 40 StatefulSets, 30 DaemonSets,
// 40 CronJobs and 40 Jobs. Half reference the Secret, so 100 consumers are expected.
func workloads200() []client.Object {
	var objs []client.Object
	for i := 0; i < 50; i++ {
		objs = append(objs, deployment(fmt.Sprintf("deploy-%03d", i), pickSecret(i), "password"))
	}
	for i := 0; i < 40; i++ {
		objs = append(objs, statefulSet(fmt.Sprintf("sts-%03d", i), pickSecret(i), "password"))
	}
	for i := 0; i < 30; i++ {
		objs = append(objs, daemonSet(fmt.Sprintf("ds-%03d", i), pickSecret(i), "password"))
	}
	for i := 0; i < 40; i++ {
		objs = append(objs, cronJob(fmt.Sprintf("cron-%03d", i), pickSecret(i), "password"))
	}
	for i := 0; i < 40; i++ {
		objs = append(objs, job(fmt.Sprintf("job-%03d", i), pickSecret(i), "password", ""))
	}
	return objs
}

func TestScan200WorkloadsUnder2s(t *testing.T) {
	reader := fakeReader(t, workloads200()...)
	var so, se bytes.Buffer
	start := time.Now()
	code := Execute(context.Background(), baseOpts("json", false), reader, fixedNow, &so, &se)
	elapsed := time.Since(start)

	if code != ExitFindings {
		t.Fatalf("exit %d\n%s%s", code, so.String(), se.String())
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("200-workload scan took %v, budget is 2s", elapsed)
	}
	if errs := schemaErrors(t, so.String()); len(errs) != 0 {
		t.Fatalf("schema: %v", errs)
	}
	n := len(jsonPath(t, parseJSON(t, so.String()), "scan", "consumers").([]any))
	if n != 100 {
		t.Fatalf("expected 100 consumers, got %d", n)
	}
	t.Logf("200-workload scan: %v", elapsed)
}

func BenchmarkScan200Workloads(b *testing.B) {
	reader := fakeReader(b, workloads200()...)
	opts := baseOpts("json", false)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if code := Execute(context.Background(), opts, reader, fixedNow, io.Discard, io.Discard); code != ExitFindings {
			b.Fatalf("exit %d", code)
		}
	}
}
