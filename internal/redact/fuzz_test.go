package redact

import (
	"strings"
	"testing"
)

// FuzzSanitize checks, for any secret and any surrounding text, that Sanitize
// never panics, leaves no form of a registered secret in its output, is
// idempotent, and does not grow its input without bound. Failure messages avoid
// printing the input.
func FuzzSanitize(f *testing.F) {
	f.Add("hunter2-Passw0rd!", "prefix ", " suffix", 0)
	f.Add("s3cr3t/with spaces & <tags>", "", "", 4)
	f.Add("AKIAIOSFODNN7EXAMPLE", "key=", "&next=1", 7)
	f.Add("\x00\x01binary\xffsecret", "\n", "\n", 9)
	f.Add("[REDACTED]-extra-text", "x", "y", 1)

	f.Fuzz(func(t *testing.T, secret, prefix, suffix string, mode int) {
		reg := NewRegistry()
		if err := reg.Register(secret); err != nil {
			t.Skip()
		}
		forms := independentForms(secret)
		n := len(forms)
		embedded := forms[((mode%n)+n)%n].text
		in := prefix + embedded + suffix

		out := reg.Sanitize(in)
		for _, fm := range forms {
			if strings.Contains(out, fm.text) {
				t.Fatalf("the output still contains the %s form (input length %d)", fm.name, len(in))
			}
		}
		if again := reg.Sanitize(out); again != out {
			t.Fatalf("Sanitize is not idempotent (input length %d)", len(in))
		}
		if len(out) > 3*len(in)+64 {
			t.Fatalf("output length %d from input length %d", len(out), len(in))
		}
	})
}
