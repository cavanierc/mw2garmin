package uuid

import (
	"strings"
	"testing"
)

func TestNew(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		id := New()
		if !Valid(id) {
			t.Fatalf("New() = %q, not a valid UUID", id)
		}
		if id[14] != '4' {
			t.Fatalf("%q is not a version 4 UUID", id)
		}
		if !strings.ContainsRune("89ab", rune(id[19])) {
			t.Fatalf("%q does not carry the RFC variant", id)
		}
		if seen[id] {
			t.Fatalf("%q came out twice", id)
		}
		seen[id] = true
	}
}

func TestValid(t *testing.T) {
	const ok = "123e4567-e89b-42d3-a456-426614174000"
	if !Valid(ok) {
		t.Errorf("%q refused", ok)
	}
	for name, s := range map[string]string{
		"empty":          "",
		"upper case":     strings.ToUpper(ok),
		"no dashes":      strings.ReplaceAll(ok, "-", ""),
		"too short":      ok[:len(ok)-1],
		"too long":       ok + "0",
		"not hex":        "g" + ok[1:],
		"braces":         "{" + ok + "}",
		"trailing line":  ok + "\n",
		"path traversal": "../" + ok,
	} {
		if Valid(s) {
			t.Errorf("%s: %q accepted", name, s)
		}
	}
}
