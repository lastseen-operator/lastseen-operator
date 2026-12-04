package redact

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

// goodSecret is a fake value used only by tests.
const goodSecret = "hunter2-Passw0rd!"

func mustRegister(t *testing.T, reg *Registry, secret string) {
	t.Helper()
	if err := reg.Register(secret); err != nil {
		t.Fatalf("Register returned an error: %v", err)
	}
}

type form struct{ name, text string }

// independentForms computes common encodings with the standard library only, so a
// bug in variants() cannot hide a bug here.
func independentForms(secret string) []form {
	j, err := json.Marshal(secret)
	if err != nil {
		panic(err)
	}
	q := strconv.Quote(secret)
	h := hex.EncodeToString([]byte(secret))
	b := []byte(secret)
	return []form{
		{"raw", secret},
		{"json", string(j[1 : len(j)-1])},
		{"quote", q[1 : len(q)-1]},
		{"query", url.QueryEscape(secret)},
		{"path", url.PathEscape(secret)},
		{"hex-lower", h},
		{"hex-upper", strings.ToUpper(h)},
		{"base64-std", base64.StdEncoding.EncodeToString(b)},
		{"base64-std-raw", base64.RawStdEncoding.EncodeToString(b)},
		{"base64-url", base64.URLEncoding.EncodeToString(b)},
		{"base64-url-raw", base64.RawURLEncoding.EncodeToString(b)},
		{"decimal-bytes", decimalBytes(b)},
	}
}

func TestRegisterRejects(t *testing.T) {
	cases := []struct {
		name   string
		secret string
		want   error
	}{
		{"empty", "", ErrTooShort},
		{"seven bytes", "abc1234", ErrTooShort},
		{"one repeated byte", "aaaaaaaa", ErrLowEntropy},
		{"two alternating bytes", "abababab", ErrLowEntropy},
		{"spaces", "        ", ErrLowEntropy},
		{"whole marker body", "REDACTED", ErrCollidesWithMarker},
		{"tail of the marker", "EDACTED]", ErrCollidesWithMarker},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := NewRegistry()
			err := reg.Register(tc.secret)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if tc.secret != "" && strings.Contains(err.Error(), tc.secret) {
				t.Errorf("the error text contains the secret")
			}
			if got := reg.Sanitize(tc.secret); got != tc.secret {
				t.Errorf("a rejected secret must leave the registry unchanged")
			}
		})
	}
}

func TestRegisterAcceptsASecretThatContainsTheMarker(t *testing.T) {
	reg := NewRegistry()
	// #nosec G101 -- fake value used only by this test
	secret := "[REDACTED]-extra"
	mustRegister(t, reg, secret)
	got := reg.Sanitize("x " + secret + " y")
	if got != "x [REDACTED] y" {
		t.Fatalf("got %q", got)
	}
	if again := reg.Sanitize(got); again != got {
		t.Fatalf("not idempotent")
	}
}

func TestEveryFormIsRedacted(t *testing.T) {
	reg := NewRegistry()
	mustRegister(t, reg, goodSecret)
	for _, f := range independentForms(goodSecret) {
		t.Run(f.name, func(t *testing.T) {
			got := reg.Sanitize("before " + f.text + " after")
			if got != "before [REDACTED] after" {
				t.Errorf("form %s: got %q", f.name, got)
			}
		})
	}
}

func TestJSONFormsWithHTMLCharacters(t *testing.T) {
	// #nosec G101 -- fake value used only by this test
	secret := `pa<ss>&w"or\d`
	reg := NewRegistry()
	mustRegister(t, reg, secret)

	htmlEscaped, err := json.Marshal(secret) // escapes <, > and & by default
	if err != nil {
		t.Fatal(err)
	}
	var plain bytes.Buffer
	enc := json.NewEncoder(&plain)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(secret); err != nil {
		t.Fatal(err)
	}
	forms := map[string]string{
		"html-escaped": string(htmlEscaped[1 : len(htmlEscaped)-1]),
		"plain":        strings.TrimSuffix(plain.String(), "\n")[1 : len(strings.TrimSuffix(plain.String(), "\n"))-1],
	}
	if !strings.Contains(forms["html-escaped"], `\u003c`) {
		t.Fatal("test setup: the HTML-escaped form should contain \\u003c")
	}
	if strings.Contains(forms["plain"], `\u003c`) {
		t.Fatal("test setup: the plain form should not escape '<'")
	}
	for name, text := range forms {
		if got := reg.Sanitize("x " + text + " y"); got != "x [REDACTED] y" {
			t.Errorf("%s: got %q", name, got)
		}
	}
}

func TestLongestFormWins(t *testing.T) {
	reg := NewRegistry()
	mustRegister(t, reg, "abcdefgh12")
	mustRegister(t, reg, "abcdefgh12345678")
	got := reg.Sanitize("x abcdefgh12345678 y")
	if got != "x [REDACTED] y" {
		t.Fatalf("got %q; a shorter form must not win over a longer one", got)
	}
}

func TestRefCounting(t *testing.T) {
	reg := NewRegistry()
	mustRegister(t, reg, goodSecret)
	mustRegister(t, reg, goodSecret)

	reg.Unregister(goodSecret)
	if reg.Sanitize(goodSecret) == goodSecret {
		t.Fatal("the secret must stay registered after one of two Unregister calls")
	}
	reg.Unregister(goodSecret)
	if reg.Sanitize(goodSecret) != goodSecret {
		t.Fatal("the secret must be forgotten after the last Unregister")
	}

	reg.Unregister(goodSecret) // an extra call must not make the count negative
	reg.Unregister("never-registered-value")
	mustRegister(t, reg, goodSecret)
	reg.Unregister(goodSecret)
	if reg.Sanitize(goodSecret) != goodSecret {
		t.Fatal("the count went negative")
	}
}

func TestSharedFormsSurviveUnregister(t *testing.T) {
	a := "p@ss word!x"
	b := url.QueryEscape(a) // b's raw form equals one of a's forms
	reg := NewRegistry()
	mustRegister(t, reg, a)
	mustRegister(t, reg, b)
	reg.Unregister(a)
	if got := reg.Sanitize("t " + b + " u"); got != "t [REDACTED] u" {
		t.Fatalf("a form still needed by another secret was dropped: %q", got)
	}
	if got := reg.Sanitize("t " + a + " u"); got != "t "+a+" u" {
		t.Fatalf("an unregistered secret must no longer be redacted")
	}
}

func TestNothingRegisteredIsPassThrough(t *testing.T) {
	reg := NewRegistry()
	for _, in := range []string{"", "plain text", goodSecret} {
		if got := reg.Sanitize(in); got != in {
			t.Errorf("got %q", got)
		}
	}
}

func TestMessageRedactsBeforeClipping(t *testing.T) {
	reg := NewRegistry()
	mustRegister(t, reg, goodSecret)
	for _, filler := range []string{"x", "é"} {
		text := strings.Repeat(filler, 90) + goodSecret + strings.Repeat(filler, 50)
		for limit := 1; limit <= len(text); limit++ {
			got := reg.Message(text, limit)
			if len(got) > limit {
				t.Fatalf("limit %d: length %d", limit, len(got))
			}
			if !utf8.ValidString(got) {
				t.Fatalf("limit %d: invalid UTF-8", limit)
			}
			if strings.Contains(got, "hunter2") {
				t.Fatalf("limit %d: a piece of the secret survived", limit)
			}
		}
		if full := reg.Message(text, 0); strings.Contains(full, "hunter2") {
			t.Fatal("a limit of zero must still redact")
		}
	}
}

type typedError struct{ detail string }

func (e *typedError) Error() string { return "typed: " + e.detail }

func TestSanitizeError(t *testing.T) {
	sentinel := errors.New("sentinel")
	reg := NewRegistry()
	mustRegister(t, reg, goodSecret)

	got := reg.SanitizeError(fmt.Errorf("dial failed for %s: %w", goodSecret, sentinel))
	if strings.Contains(got.Error(), goodSecret) || !strings.Contains(got.Error(), Marker) {
		t.Errorf("the message was not redacted")
	}
	if !errors.Is(got, sentinel) {
		t.Error("errors.Is must still find the sentinel")
	}
	if errors.Unwrap(got) != nil {
		t.Error("Unwrap must return nil, or the raw error could be printed")
	}
	if !errors.Is(fmt.Errorf("outer: %w", got), sentinel) {
		t.Error("errors.Is must work through further wrapping")
	}

	var target *typedError
	if errors.As(reg.SanitizeError(fmt.Errorf("x: %w", &typedError{"d"})), &target) {
		t.Error("errors.As must not expose the original error")
	}
	if reg.SanitizeError(nil) != nil {
		t.Error("nil must stay nil")
	}
	if again := reg.SanitizeError(got); again != got {
		t.Error("wrapping twice must not nest")
	}
}

func TestSanitizeErrorChecksTheRegistryWhenTheTextIsRead(t *testing.T) {
	reg := NewRegistry()
	err := reg.SanitizeError(errors.New("failed for " + goodSecret))
	if !strings.Contains(err.Error(), goodSecret) {
		t.Fatal("test setup: nothing is registered yet")
	}
	mustRegister(t, reg, goodSecret)
	if strings.Contains(err.Error(), goodSecret) {
		t.Fatal("a secret registered after wrapping must still be removed")
	}
}

func TestVariantsAreWellFormed(t *testing.T) {
	secrets := []string{
		"abcd1234", goodSecret, "pässwörd-ünï", "\x00\x01\x02binary\xff\xfe!",
		`pa<ss>&w"or\d`, strings.Repeat("Ab1!", 10),
	}
	for _, secret := range secrets {
		seen := map[string]bool{}
		for _, v := range variants(secret) {
			if len(v) < MinSecretLen {
				t.Errorf("a form is shorter than %d bytes", MinSecretLen)
			}
			if strings.Contains(Marker, v) {
				t.Errorf("a form lies inside the marker")
			}
			if seen[v] {
				t.Errorf("duplicate form")
			}
			seen[v] = true
		}
		for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
			cores := base64Cores([]byte(secret), enc)
			if len(cores) != 3 {
				t.Errorf("expected 3 cores, got %d", len(cores))
			}
			for _, c := range cores {
				if len(c) < 10 {
					t.Errorf("a base64 core is shorter than 10 characters")
				}
			}
		}
	}
}

func randomBytes(rng *rand.Rand, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rng.IntN(256)) // #nosec G115 -- the value is below 256 by construction
	}
	return b
}

// stableChars finds, with explicit bit arithmetic, the base64 characters whose six
// bits all lie inside the secret's bits [8p, 8(p+n)). It does not use the formula in
// base64Cores, so a mistake there cannot hide itself.
func stableChars(encoded string, p, n int) string {
	dataChars := len(strings.TrimRight(encoded, "="))
	first, last := -1, -1
	for i := 0; i < dataChars; i++ {
		lo, hi := 6*i, 6*i+6
		if lo >= 8*p && hi <= 8*(p+n) {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return ""
	}
	return encoded[first : last+1]
}

func TestBase64CoresInLargerBlobs(t *testing.T) {
	const seed = 20261204
	t.Logf("seed %d", seed)
	rng := rand.New(rand.NewPCG(seed, seed*2+1)) // #nosec G404 -- deterministic test data, not security-sensitive
	encodings := []*base64.Encoding{
		base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding,
	}
	checked := 0
	for i := 0; i < 3000; i++ {
		n := 8 + rng.IntN(33)
		prefixLen := rng.IntN(10)
		suffixLen := rng.IntN(10)
		secret := randomBytes(rng, n)
		reg := NewRegistry()
		if err := reg.Register(string(secret)); err != nil {
			continue
		}
		blob := append(append(randomBytes(rng, prefixLen), secret...), randomBytes(rng, suffixLen)...)
		for _, enc := range encodings {
			encoded := enc.EncodeToString(blob)
			stable := stableChars(encoded, prefixLen, n)
			if len(stable) < 10 {
				t.Fatalf("stable run too short: n=%d prefix=%d", n, prefixLen)
			}
			if got := reg.Sanitize(encoded); strings.Contains(got, stable) {
				t.Fatalf("the stable base64 core survived: n=%d prefix=%d suffix=%d", n, prefixLen, suffixLen)
			}
			checked++
		}
	}
	if checked < 4*2900 {
		t.Fatalf("too many iterations were skipped: %d checked", checked)
	}
}

func TestConcurrentUse(t *testing.T) {
	reg := NewRegistry()
	const stable = "stable-secret-value"
	mustRegister(t, reg, stable)

	stop := make(chan struct{})
	var writers, readers sync.WaitGroup
	for w := 0; w < 4; w++ {
		writers.Add(1)
		go func(id int) {
			defer writers.Done()
			churn := fmt.Sprintf("churn-secret-%d-abcdef", id)
			for {
				select {
				case <-stop:
					return
				default:
				}
				if err := reg.Register(churn); err != nil {
					t.Errorf("Register failed: %v", err)
					return
				}
				reg.Unregister(churn)
			}
		}(w)
	}
	input := "a " + stable + " b"
	for r := 0; r < 8; r++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for i := 0; i < 5000; i++ {
				if out := reg.Sanitize(input); strings.Contains(out, stable) {
					t.Errorf("a registered secret leaked during concurrent updates")
					return
				}
			}
		}()
	}
	readers.Wait()
	close(stop)
	writers.Wait()
}

// decimalBytes is the text fmt prints for a byte slice, built without fmt, so that
// a mistake in decimalList (variants.go) cannot hide itself.
func decimalBytes(b []byte) string {
	var sb strings.Builder
	sb.WriteByte('[')
	for i, c := range b {
		if i > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteString(strconv.Itoa(int(c)))
	}
	sb.WriteByte(']')
	return sb.String()
}

// Pins both hand-written helpers to what fmt really prints for a byte slice.
func TestDecimalListMatchesFmt(t *testing.T) {
	for _, b := range [][]byte{{}, {0}, []byte("hello world"), {255, 0, 128}} {
		want := fmt.Sprintf("%d", b)
		if got := decimalList(b); got != want {
			t.Errorf("decimalList(%v) = %q, fmt prints %q", b, got, want)
		}
		if got := decimalBytes(b); got != want {
			t.Errorf("decimalBytes(%v) = %q, fmt prints %q", b, got, want)
		}
	}
}
