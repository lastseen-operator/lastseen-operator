package verdict

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var updateDocs = flag.Bool("update-docs", false, "rewrite docs/REASON_CODES.md from the Go code")

var reasonCodesDocPath = filepath.Join("..", "..", "docs", "REASON_CODES.md")

func mdCell(s string) string {
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.ReplaceAll(s, "\n", " ")
}

// renderReasonCodesDoc is the single source of docs/REASON_CODES.md.
func renderReasonCodesDoc() string {
	var b strings.Builder
	b.WriteString("# Reason codes\n\n")
	b.WriteString("> This file is generated from `internal/verdict/codes.go`. Do not edit it by hand.\n")
	b.WriteString("> Regenerate it with `go test ./internal/verdict -update-docs`.\n\n")
	b.WriteString("A blocked verdict lists one or more of these codes, highest precedence first (ADR-008). ")
	b.WriteString("Evidence text is built from counts and workload names only. It never contains Secret values, client addresses, SQL text or raw database errors.\n\n")

	b.WriteString("## Blocking reason codes\n\n")
	b.WriteString("| Precedence | Code | What it means | Evidence text | What to do next |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	for _, c := range AllReasonCodes() {
		fmt.Fprintf(&b, "| %d | `%s` | %s | `%s` | %s |\n",
			c.Precedence, c.Code, mdCell(c.Summary), mdCell(c.EvidenceTemplate), mdCell(c.NextStep))
	}

	b.WriteString("\n## Missing evidence tokens\n\n")
	b.WriteString("| Token | What it means |\n")
	b.WriteString("| --- | --- |\n")
	for _, m := range AllMissingEvidence() {
		fmt.Fprintf(&b, "| `%s` | %s |\n", m.ID, mdCell(m.Summary))
	}

	b.WriteString("\n## Blind spots\n\n")
	b.WriteString("These limits apply to every verdict.\n\n")
	for _, s := range DefaultBlindSpots {
		fmt.Fprintf(&b, "- %s\n", s)
	}
	return b.String()
}

func firstDiff(got, want string) string {
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := 0; i < len(g) || i < len(w); i++ {
		var gl, wl string
		if i < len(g) {
			gl = g[i]
		}
		if i < len(w) {
			wl = w[i]
		}
		if gl != wl {
			return fmt.Sprintf("first difference at line %d:\n  file:      %q\n  generated: %q", i+1, gl, wl)
		}
	}
	return "no line differs (check the end of the file)"
}

func TestReasonCodesDocUpToDate(t *testing.T) {
	want := renderReasonCodesDoc()
	if strings.Contains(want, "{{") {
		t.Fatal("generated reason code doc contains a {{ placeholder")
	}
	if *updateDocs {
		if err := os.MkdirAll(filepath.Dir(reasonCodesDocPath), 0o750); err != nil {
			t.Fatalf("create docs directory: %v", err)
		}
		if err := os.WriteFile(reasonCodesDocPath, []byte(want), 0o600); err != nil {
			t.Fatalf("write %s: %v", reasonCodesDocPath, err)
		}
		t.Logf("wrote %s", reasonCodesDocPath)
		return
	}
	raw, err := os.ReadFile(reasonCodesDocPath) //nolint:gosec // fixed repo doc path
	if err != nil {
		t.Fatalf("cannot read docs/REASON_CODES.md (%v). Generate it with: go test ./internal/verdict -update-docs", err)
	}
	got := string(raw)
	if strings.Contains(got, "{{") {
		t.Error("docs/REASON_CODES.md contains a {{ placeholder")
	}
	if got != want {
		t.Fatalf("docs/REASON_CODES.md is out of date with internal/verdict/codes.go.\n%s\nRegenerate it with: go test ./internal/verdict -update-docs", firstDiff(got, want))
	}
}

func TestReasonCodesDocShape(t *testing.T) {
	doc := renderReasonCodesDoc()
	for _, c := range AllReasonCodes() {
		if !strings.Contains(doc, string(c.Code)) {
			t.Errorf("doc is missing reason code %s", c.Code)
		}
	}
	for _, m := range AllMissingEvidence() {
		if !strings.Contains(doc, string(m.ID)) {
			t.Errorf("doc is missing evidence token %s", m.ID)
		}
	}
	for _, s := range DefaultBlindSpots {
		if !strings.Contains(doc, s) {
			t.Errorf("doc is missing blind spot %q", s)
		}
	}
	// docs/docs_test.go parses every YAML block in docs/*.md; this file must have none.
	for _, fence := range []string{"```yaml", "```yml"} {
		if strings.Contains(doc, fence) {
			t.Errorf("doc contains a %s block, which docs/docs_test.go would parse", fence)
		}
	}
}
