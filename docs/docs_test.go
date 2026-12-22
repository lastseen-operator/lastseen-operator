// This test keeps the documentation honest. It starts a real API server with the
// project's CRDs, finds every tagged YAML block in docs/*.md and checks it. See
// the "Documentation examples" section of CONTRIBUTING.md for the tags.
package docs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

const (
	tagAccepted  = "lastseen-example"
	tagRejected  = "lastseen-example-rejected"
	tagStatus    = "lastseen-status-example"
	tagOther     = "lastseen-not-a-resource"
	groupVersion = "security.lastseen-operator.github.io/v1alpha1"
)

var knownTags = map[string]bool{tagAccepted: true, tagRejected: true, tagStatus: true, tagOther: true}

var testClient client.Client

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	if err != nil {
		fmt.Fprintln(os.Stderr, "docs test: cannot start the test API server. Run it with `make test`, "+
			"or set KUBEBUILDER_ASSETS (see CONTRIBUTING.md).", err)
		return 1
	}
	defer func() { _ = env.Stop() }()
	c, err := client.New(cfg, client.Options{})
	if err != nil {
		fmt.Fprintln(os.Stderr, "docs test: cannot create a client:", err)
		return 1
	}
	testClient = c
	return m.Run()
}

type block struct {
	file string
	line int
	tag  string
	body string
}

func (b block) name() string { return fmt.Sprintf("%s:%d", b.file, b.line) }

func parseBlocks(path, content string) []block {
	var out []block
	lines := strings.Split(content, "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		isYAML := strings.HasPrefix(line, "```yaml")
		isYML := strings.HasPrefix(line, "```yml")
		if !isYAML && !isYML {
			continue
		}
		tag := ""
		if isYAML {
			tag = strings.TrimSpace(strings.TrimPrefix(line, "```yaml"))
		} else {
			tag = "(a yml fence; write yaml)"
		}
		var body []string
		j := i + 1
		for ; j < len(lines) && strings.TrimSpace(lines[j]) != "```"; j++ {
			body = append(body, lines[j])
		}
		out = append(out, block{file: path, line: i + 1, tag: tag, body: strings.Join(body, "\n")})
		i = j
	}
	return out
}

func loadBlocks(t *testing.T) []block {
	t.Helper()
	var out []block
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".md" {
			return nil
		}
		data, err := os.ReadFile(path) // #nosec G304,G122 -- reads this repository's own documentation
		if err != nil {
			return err
		}
		out = append(out, parseBlocks(path, string(data))...)
		return nil
	})
	if err != nil {
		t.Fatalf("cannot read the documentation: %v", err)
	}
	return out
}

func blocksWithTag(t *testing.T, tag string) []block {
	t.Helper()
	var out []block
	for _, b := range loadBlocks(t) {
		if b.tag == tag {
			out = append(out, b)
		}
	}
	return out
}

func decode(t *testing.T, body string) []*unstructured.Unstructured {
	t.Helper()
	var objs []*unstructured.Unstructured
	dec := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(body), 4096)
	for {
		obj := &unstructured.Unstructured{}
		if err := dec.Decode(&obj.Object); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("the block is not valid YAML: %v", err)
		}
		if len(obj.Object) == 0 {
			continue
		}
		objs = append(objs, obj)
	}
	if len(objs) == 0 {
		t.Fatal("the block contains no object")
	}
	return objs
}

func newContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func requireLastseenObject(t *testing.T, obj *unstructured.Unstructured) {
	t.Helper()
	if obj.GetAPIVersion() != groupVersion {
		t.Fatalf("examples must use apiVersion %s, found %q (tag other YAML %s)", groupVersion, obj.GetAPIVersion(), tagOther)
	}
}

func ensureNamespace(t *testing.T, name string) {
	t.Helper()
	if name == "" {
		return
	}
	ns := &unstructured.Unstructured{}
	ns.SetAPIVersion("v1")
	ns.SetKind("Namespace")
	ns.SetName(name)
	if err := testClient.Create(newContext(t), ns); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatalf("cannot create namespace %q: %v", name, err)
	}
}

func TestEveryYAMLBlockIsTagged(t *testing.T) {
	for _, b := range loadBlocks(t) {
		if knownTags[b.tag] {
			continue
		}
		hint := ""
		if strings.HasPrefix(b.tag, "lastseen") {
			hint = " (this looks like a typo)"
		}
		t.Errorf("%s: the YAML block has tag %q%s; use one of %s, %s, %s or %s",
			b.name(), b.tag, hint, tagAccepted, tagRejected, tagStatus, tagOther)
	}
}

func TestDocsContainExamplesOfEveryKind(t *testing.T) {
	counts := map[string]int{}
	for _, b := range loadBlocks(t) {
		counts[b.tag]++
	}
	for _, tag := range []string{tagAccepted, tagRejected, tagStatus} {
		if counts[tag] == 0 {
			t.Errorf("no block tagged %q was found, so this test would check nothing for it", tag)
		}
	}
}

func TestAcceptedExamplesAreValid(t *testing.T) {
	for _, b := range blocksWithTag(t, tagAccepted) {
		t.Run(b.name(), func(t *testing.T) {
			for _, obj := range decode(t, b.body) {
				requireLastseenObject(t, obj)
				ensureNamespace(t, obj.GetNamespace())
				if err := testClient.Create(newContext(t), obj, client.DryRunAll); err != nil {
					t.Errorf("the API server rejected this example: %v", err)
				}
			}
		})
	}
}

var expectLine = regexp.MustCompile(`^#\s*expect:\s*(.+?)\s*$`)

func expectedText(t *testing.T, b block) string {
	t.Helper()
	for _, line := range strings.Split(b.body, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		m := expectLine.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			t.Fatalf("the first line of a %s block must be a comment such as: # expect: some text from the error", tagRejected)
		}
		return m[1]
	}
	t.Fatal("the block is empty")
	return ""
}

func TestRejectedExamplesAreRejected(t *testing.T) {
	for _, b := range blocksWithTag(t, tagRejected) {
		t.Run(b.name(), func(t *testing.T) {
			want := expectedText(t, b)
			objs := decode(t, b.body)
			if len(objs) != 1 {
				t.Fatalf("a rejected example must contain exactly one object, found %d", len(objs))
			}
			obj := objs[0]
			requireLastseenObject(t, obj)
			ensureNamespace(t, obj.GetNamespace())
			err := testClient.Create(newContext(t), obj, client.DryRunAll)
			if err == nil {
				t.Fatal("the API server accepted an example that is documented as rejected")
			}
			if !apierrors.IsInvalid(err) {
				t.Fatalf("expected a validation error (Invalid), got: %v", err)
			}
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("the rejection message does not contain %q: %v", want, err)
			}
		})
	}
}

func TestStatusExamplesAreValid(t *testing.T) {
	for i, b := range blocksWithTag(t, tagStatus) {
		t.Run(b.name(), func(t *testing.T) {
			objs := decode(t, b.body)
			if len(objs) != 1 {
				t.Fatalf("a status example must contain exactly one object, found %d", len(objs))
			}
			obj := objs[0]
			requireLastseenObject(t, obj)
			status, found, err := unstructured.NestedMap(obj.Object, "status")
			if err != nil || !found {
				t.Fatal("a status example must contain a status section")
			}
			ns := fmt.Sprintf("docs-status-%d", i)
			obj.SetNamespace(ns)
			ensureNamespace(t, ns)
			unstructured.RemoveNestedField(obj.Object, "status")
			ctx := newContext(t)
			if err := testClient.Create(ctx, obj); err != nil {
				t.Fatalf("the API server rejected the spec of this example: %v", err)
			}
			if err := unstructured.SetNestedMap(obj.Object, status, "status"); err != nil {
				t.Fatalf("cannot attach the status: %v", err)
			}
			if err := testClient.Status().Update(ctx, obj); err != nil {
				t.Errorf("the API server rejected the status of this example: %v", err)
			}
		})
	}
}

var (
	markdownLink = regexp.MustCompile(`\]\(\s*<?([^)\s>]+)`)
	inlineCode   = regexp.MustCompile("`[^`]*`")
	skippedDirs  = map[string]bool{"bin": true, "dist": true, "node_modules": true, "site": true, "vendor": true}
)

func relativeLinks(content string) []string {
	var out []string
	inFence := false
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		for _, m := range markdownLink.FindAllStringSubmatch(inlineCode.ReplaceAllString(line, ""), -1) {
			target, _, _ := strings.Cut(m[1], "#")
			if target == "" || strings.Contains(target, "://") ||
				strings.HasPrefix(target, "mailto:") || strings.HasPrefix(target, "/") {
				continue
			}
			out = append(out, target)
		}
	}
	return out
}

func TestRelativeLinksResolve(t *testing.T) {
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != ".." && (skippedDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".md" {
			return nil
		}
		data, err := os.ReadFile(path) // #nosec G304,G122
		if err != nil {
			return err
		}
		for _, target := range relativeLinks(string(data)) {
			if _, err := os.Stat(filepath.Join(filepath.Dir(path), target)); err != nil {
				t.Errorf("%s: broken link %q", path, target)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("cannot check links: %v", err)
	}
}
