package main

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

const (
	nsA = "team-a"
	nsB = "team-b"
)

func TestParseWatchNamespaces(t *testing.T) {
	for raw, want := range map[string][]string{
		"":               nil,
		nsA:              {nsA},
		nsA + ", " + nsB: {nsA, nsB},
		nsA + "," + nsA:  {nsA},
	} {
		got, err := parseWatchNamespaces(raw)
		if err != nil {
			t.Fatalf("%q: unexpected error: %v", raw, err)
		}
		if raw == "" && got != nil {
			t.Fatalf("an empty value must mean all namespaces (nil), got %v", got)
		}
		if names := slices.Sorted(maps.Keys(got)); !slices.Equal(names, want) {
			t.Errorf("%q: got %v, want %v", raw, names, want)
		}
	}
}

func TestParseWatchNamespacesRejectsBadEntries(t *testing.T) {
	// Each case adds one fault to the valid value nsA.
	for _, raw := range []string{nsA + ",", nsA + ",Team_B", nsA + ",*"} {
		got, err := parseWatchNamespaces(raw)
		if err == nil {
			t.Fatalf("%q: expected an error, got %v", raw, got)
		}
		if !strings.Contains(err.Error(), "invalid --watch-namespaces entry") {
			t.Errorf("%q: unexpected message: %v", raw, err)
		}
	}
}
