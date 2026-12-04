// Package redact removes registered secret values, and common encodings of them,
// from text before it reaches logs, Events or status.
//
// It is defence in depth. The primary control is that the operator never stores
// or reads secrets it does not need (docs/adr/001, docs/adr/005).
package redact

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

const (
	// Marker replaces every redacted value.
	Marker = "[REDACTED]"

	// MinSecretLen is the shortest secret that can be registered, in bytes.
	// With 8 bytes, the shortest base64 text that depends only on the secret is
	// 10 characters at every position inside a larger blob (see base64Cores).
	// Shorter values would also redact ordinary words.
	MinSecretLen = 8

	// MinDistinctBytes is the fewest different byte values a secret may contain.
	// Values such as all spaces or all zeros would erase ordinary log output.
	MinDistinctBytes = 4

	// maxPasses bounds the repeat-until-stable replacement loop.
	maxPasses = 4
)

var (
	// ErrTooShort means the secret is shorter than MinSecretLen bytes. The caller
	// must report a Blocked reason. It must never carry on without redaction.
	ErrTooShort = errors.New("redact: secret is shorter than 8 bytes, so it cannot be redacted safely")

	// ErrLowEntropy means the secret has fewer than MinDistinctBytes different bytes.
	ErrLowEntropy = errors.New("redact: secret has fewer than 4 distinct bytes, so redacting it would damage ordinary text")

	// ErrCollidesWithMarker means a form of the secret lies inside Marker, so
	// replacing it could never finish.
	ErrCollidesWithMarker = errors.New("redact: a form of the secret appears inside the redaction marker, so redaction could not finish")
)

type entry struct {
	refs     int
	variants []string
}

// snapshot is immutable once published. Readers use it without any lock.
type snapshot struct {
	entries  map[string]*entry
	variants []string // every form of every secret, longest first
	replacer *strings.Replacer
}

// Registry holds the secrets to remove. Writers copy and swap the snapshot;
// Sanitize never takes a lock.
type Registry struct {
	mu   sync.Mutex // serialises Register and Unregister only
	snap atomic.Pointer[snapshot]
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	r := &Registry{}
	r.snap.Store(&snapshot{entries: map[string]*entry{}})
	return r
}

func buildSnapshot(entries map[string]*entry) *snapshot {
	seen := make(map[string]struct{})
	var all []string
	for _, e := range entries {
		for _, v := range e.variants {
			if _, dup := seen[v]; dup {
				continue
			}
			seen[v] = struct{}{}
			all = append(all, v)
		}
	}
	// Longest first: strings.Replacer tries old strings in argument order at each
	// position, so the longest form wins. Ties break lexically for determinism.
	slices.SortFunc(all, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	s := &snapshot{entries: entries, variants: all}
	if len(all) > 0 {
		pairs := make([]string, 0, 2*len(all))
		for _, v := range all {
			pairs = append(pairs, v, Marker)
		}
		s.replacer = strings.NewReplacer(pairs...)
	}
	return s
}

func distinctBytes(s string) int {
	var seen [256]bool
	n := 0
	for i := 0; i < len(s); i++ {
		if !seen[s[i]] {
			seen[s[i]] = true
			n++
		}
	}
	return n
}

// Register adds a secret. Registering the same value again increments a
// reference count. Errors never contain the secret.
func (r *Registry) Register(secret string) error {
	if len(secret) < MinSecretLen {
		return ErrTooShort
	}
	if distinctBytes(secret) < MinDistinctBytes {
		return ErrLowEntropy
	}
	vs := variants(secret)
	for _, v := range vs {
		if strings.Contains(Marker, v) {
			return ErrCollidesWithMarker
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	cur := r.snap.Load()
	next := make(map[string]*entry, len(cur.entries)+1)
	for k, e := range cur.entries {
		next[k] = e
	}
	if e, ok := cur.entries[secret]; ok {
		next[secret] = &entry{refs: e.refs + 1, variants: e.variants}
	} else {
		next[secret] = &entry{refs: 1, variants: vs}
	}
	r.snap.Store(buildSnapshot(next))
	return nil
}

// Unregister drops one reference to a secret. Unknown values are ignored.
func (r *Registry) Unregister(secret string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur := r.snap.Load()
	e, ok := cur.entries[secret]
	if !ok {
		return
	}
	next := make(map[string]*entry, len(cur.entries))
	for k, v := range cur.entries {
		if k != secret {
			next[k] = v
		}
	}
	if e.refs > 1 {
		next[secret] = &entry{refs: e.refs - 1, variants: e.variants}
	}
	r.snap.Store(buildSnapshot(next))
}

// Sanitize replaces every registered secret, in every supported form, with
// Marker. Replacement repeats until nothing changes, up to maxPasses. If it has
// not settled by then and a form is still present, only Marker is returned.
func (r *Registry) Sanitize(input string) string {
	s := r.snap.Load()
	if s.replacer == nil || input == "" {
		return input
	}
	out := input
	for range maxPasses {
		next := s.replacer.Replace(out)
		if next == out {
			return out
		}
		out = next
	}
	for _, v := range s.variants {
		if strings.Contains(out, v) {
			return Marker
		}
	}
	return out
}

// Message returns text that is safe to use as an Event message or a status
// reason. It redacts first and clips second, so a secret cut by the limit cannot
// survive as a prefix. A limit of zero or less means no clipping.
func (r *Registry) Message(s string, limit int) string {
	out := r.Sanitize(s)
	if limit <= 0 || len(out) <= limit {
		return out
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(out[cut]) {
		cut--
	}
	return out[:cut]
}

// sanitizedError hides the wrapped error's text. It supports errors.Is only: it
// has no Unwrap and no As, because the original error would print the secret.
// Map typed errors to sentinel errors before wrapping (docs/adr/004).
type sanitizedError struct {
	reg  *Registry
	orig error
}

// Error sanitizes at call time, so secrets registered after wrapping are removed.
func (e *sanitizedError) Error() string { return e.reg.Sanitize(e.orig.Error()) }

// Is lets errors.Is match sentinel errors inside the original error.
func (e *sanitizedError) Is(target error) bool { return errors.Is(e.orig, target) }

// SanitizeError returns an error whose text is redacted. A nil error stays nil.
func (r *Registry) SanitizeError(err error) error {
	if err == nil {
		return nil
	}
	if se, ok := err.(*sanitizedError); ok && se.reg == r {
		return err
	}
	return &sanitizedError{reg: r, orig: err}
}
