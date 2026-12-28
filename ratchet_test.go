package main

import "testing"

func TestCheckDeletionRatchet(t *testing.T) {
	makeApps := func(ids ...string) []catEntry {
		out := make([]catEntry, len(ids))
		for i, id := range ids {
			out[i] = catEntry{ID: id}
		}
		return out
	}

	prev := &catalogFile{Apps: makeApps("a", "b", "c", "d", "e", "f", "g", "h", "i", "j")}

	// Dropping 1/10 (10%) is within max 10%.
	nextOK := catalogFile{Apps: makeApps("a", "b", "c", "d", "e", "f", "g", "h", "i")}
	if err := checkDeletionRatchet("daemonless", prev, nextOK, 10); err != nil {
		t.Fatalf("expected 10%% drop to pass ratchet, got: %v", err)
	}

	// Dropping 2/10 (20%) exceeds max 10%.
	nextBad := catalogFile{Apps: makeApps("a", "b", "c", "d", "e", "f", "g", "h")}
	if err := checkDeletionRatchet("daemonless", prev, nextBad, 10); err == nil {
		t.Fatal("expected 20%% drop to fail ratchet")
	}

	// Passing maxDropPercent=100 overrides the ratchet.
	if err := checkDeletionRatchet("daemonless", prev, nextBad, 100); err != nil {
		t.Fatalf("expected maxDropPercent=100 override to pass, got: %v", err)
	}
}
