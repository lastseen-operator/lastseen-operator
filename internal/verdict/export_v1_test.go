package verdict

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var updateGolden = flag.Bool("update", false, "rewrite golden files")

func exportCases() map[string]ExportInput {
	at := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	first := at.Add(-time.Hour)
	rot := ExportRotation{Name: "db-rotation", Namespace: "payments"}
	web := ExportConsumer{Kind: "Deployment", Name: "web", Edge: EdgeObserved, Rolled: true}
	return map[string]ExportInput{
		"export_blocked": {
			Rotation: rot, Phase: "Observing", Decision: DecisionBlocked, Confidence: ConfidenceLow,
			FirstEligibleAt: &first, EvaluatedAt: &at, Consumers: []ExportConsumer{web},
			Reasons: []Reason{{Code: CodeOldCredentialActive, Evidence: "1 active session(s) were still using the old credential."}},
		},
		"export_unblocked": {
			Rotation: rot, Phase: "Observing", Decision: DecisionSafeToRevoke, Confidence: ConfidenceHigh,
			FirstEligibleAt: &first, EvaluatedAt: &at, Consumers: []ExportConsumer{web},
		},
		"export_never_evaluated": {Rotation: rot},
	}
}

func TestExportV1GoldenAndSchema(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "schemas", "lastseen.verdict.v1.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	for name, in := range exportCases() {
		t.Run(name, func(t *testing.T) {
			got, err := ExportV1(in)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, '\n')
			path := filepath.Join("testdata", name+".golden.json")
			if *updateGolden {
				if err := os.MkdirAll("testdata", 0o750); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, got, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path) //nolint:gosec // fixed test fixture path
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("golden mismatch:\n%s", got)
			}
			var doc any
			if err := json.Unmarshal(got, &doc); err != nil {
				t.Fatal(err)
			}
			for _, e := range checkSchema(schema, schema, doc, "$") {
				t.Error(e)
			}
		})
	}
}

func TestExportV1Sanitizes(t *testing.T) {
	at := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	got, err := ExportV1(ExportInput{
		Rotation:    ExportRotation{Name: "safe-rotation", Namespace: "ns"},
		Decision:    DecisionSafeToRevoke,
		Phase:       "Revoked",
		EvaluatedAt: &at,
		Reasons: []Reason{
			{Code: CodeWindowNotElapsed, Evidence: "from 10.1.2.3:5432 and fd00::1. ends 2026-01-02T10:00:00Z"},
			{Code: "LS-MADE-UP", Evidence: "SELECT canary"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	out := string(got)
	for _, bad := range []string{"10.1.2.3", "fd00::1", "canary", "Revoked", "LS-MADE-UP"} {
		if strings.Contains(out, bad) {
			t.Errorf("output contains %q:\n%s", bad, out)
		}
	}
	if strings.Contains(strings.ToLower(out), "safe") {
		t.Errorf("forbidden word:\n%s", out)
	}
	if !strings.Contains(out, "2026-01-02T10:00:00Z") || !strings.Contains(out, `"decision": "Blocked"`) {
		t.Errorf("timestamp lost or not Blocked:\n%s", out)
	}
}

// checkSchema covers only the JSON Schema keywords the committed file uses.
func checkSchema(root, s map[string]any, v any, at string) []string {
	if ref, ok := s["$ref"].(string); ok {
		defs, _ := root["$defs"].(map[string]any)
		target, ok := defs[strings.TrimPrefix(ref, "#/$defs/")].(map[string]any)
		if !ok {
			return []string{at + ": unresolved " + ref}
		}
		return checkSchema(root, target, v, at)
	}
	var errs []string
	fail := func(format string, a ...any) { errs = append(errs, at+": "+fmt.Sprintf(format, a...)) }
	if c, ok := s["const"]; ok && c != v {
		fail("want const %v, got %v", c, v)
	}
	if enum, ok := s["enum"].([]any); ok && !slices.Contains(enum, v) {
		fail("%v is not in %v", v, enum)
	}
	if want, ok := s["type"]; ok {
		types, isList := want.([]any)
		if !isList {
			types = []any{want}
		}
		got := map[string]string{
			"string": "string", "bool": "boolean", "<nil>": "null",
			"map[string]interface {}": "object", "[]interface {}": "array",
		}[fmt.Sprintf("%T", v)]
		if !slices.Contains(types, any(got)) {
			fail("type %q is not in %v", got, types)
		}
	}
	switch val := v.(type) {
	case string:
		if n, ok := s["minLength"].(float64); ok && len(val) < int(n) {
			fail("too short")
		}
		if p, ok := s["pattern"].(string); ok && !regexp.MustCompile(p).MatchString(val) {
			fail("%q does not match %s", val, p)
		}
		if s["format"] == "date-time" {
			if _, err := time.Parse(time.RFC3339, val); err != nil {
				fail("%q is not RFC3339", val)
			}
		}
	case []any:
		if items, ok := s["items"].(map[string]any); ok {
			for i, e := range val {
				errs = append(errs, checkSchema(root, items, e, fmt.Sprintf("%s[%d]", at, i))...)
			}
		}
	case map[string]any:
		props, _ := s["properties"].(map[string]any)
		req, _ := s["required"].([]any)
		for _, r := range req {
			if _, ok := val[fmt.Sprint(r)]; !ok {
				fail("missing %v", r)
			}
		}
		for k, e := range val {
			p, ok := props[k].(map[string]any)
			if ok {
				errs = append(errs, checkSchema(root, p, e, at+"."+k)...)
			} else if s["additionalProperties"] == false {
				fail("unexpected property %q", k)
			}
		}
	}
	return errs
}
