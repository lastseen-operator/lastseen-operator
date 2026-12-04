package redact

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

// variants returns every form of the secret that the registry removes.
// Every form is at least MinSecretLen bytes long.
func variants(secret string) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(v string) {
		if v == "" {
			return
		}
		if _, dup := seen[v]; dup {
			return
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}

	raw := []byte(secret)
	add(secret)
	add(jsonEscaped(secret, true))  // encoding/json default: escapes <, > and &
	add(jsonEscaped(secret, false)) // encoders that leave <, > and & alone
	add(trimQuotes(strconv.Quote(secret)))
	add(trimQuotes(strconv.QuoteToASCII(secret)))
	add(url.QueryEscape(secret))
	add(url.PathEscape(secret))
	h := hex.EncodeToString(raw)
	add(h)
	add(strings.ToUpper(h))
	add(decimalList(raw)) // the text fmt prints for a byte slice, for example [104 101 ...]

	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding,
	} {
		add(enc.EncodeToString(raw))
	}
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		for _, core := range base64Cores(raw, enc) {
			add(core)
		}
	}
	return out
}

func trimQuotes(s string) string { return s[1 : len(s)-1] }

func jsonEscaped(s string, escapeHTML bool) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(escapeHTML)
	if err := enc.Encode(s); err != nil {
		return ""
	}
	return trimQuotes(strings.TrimSuffix(buf.String(), "\n"))
}

// base64Cores returns the base64 text that depends only on the secret's own
// bytes, for each of the three positions the secret can have inside a larger
// buffer (an offset of 0, 1 or 2 bytes past a multiple of three).
//
// A base64 character holds six bits. For a secret of n bytes starting at byte
// offset r, only characters whose six bits all lie inside the secret's bits stay
// the same whatever surrounds it:
//
//	first stable character = ceil(8r / 6)        which is 0, 2, 3 for r = 0, 1, 2
//	end (exclusive)        = floor(8(r + n) / 6)
//
// For n >= 8 that is at least 10 characters at every offset, which is why
// MinSecretLen is 8. The few boundary characters left visible leak a few bits;
// this limit is listed in docs/THREAT_MODEL.md.
func base64Cores(secret []byte, enc *base64.Encoding) []string {
	n := len(secret)
	cores := make([]string, 0, 3)
	for r := 0; r < 3; r++ {
		buf := make([]byte, r+n)
		copy(buf[r:], secret)
		encoded := enc.EncodeToString(buf)
		start := (8*r + 5) / 6
		end := 8 * (r + n) / 6
		if start < end && end <= len(encoded) {
			cores = append(cores, encoded[start:end])
		}
	}
	return cores
}

// decimalList returns the text fmt prints for a byte slice: the decimal value of
// each byte, separated by spaces, inside square brackets. It is written out
// explicitly because that is the intended form. A fmt.Sprint call on a byte slice
// is flagged by staticcheck (QF1010), whose suggested fix would print the text.
func decimalList(b []byte) string {
	parts := make([]string, len(b))
	for i, c := range b {
		parts[i] = strconv.Itoa(int(c))
	}
	return "[" + strings.Join(parts, " ") + "]"
}
