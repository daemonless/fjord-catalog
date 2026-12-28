package main

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
)

func loadPrevCatalog(path string) *catalogFile {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var cat catalogFile
	if err := json.Unmarshal(b, &cat); err != nil {
		return nil
	}
	return &cat
}

// checkDeletionRatchet guards against accidental mass deletions (for example
// from a partial clone, rate limit, or expired artifact) by comparing the newly
// derived catalog against the previous catalog.json on disk.
func checkDeletionRatchet(sourceName string, prev *catalogFile, next catalogFile, maxDropPercent int) error {
	if prev == nil || maxDropPercent <= 0 || maxDropPercent >= 100 {
		return nil
	}
	if err := checkIDRatchet(sourceName, "apps", appIDs(prev.Apps), appIDs(next.Apps), maxDropPercent); err != nil {
		return err
	}
	if err := checkIDRatchet(sourceName, "bases", baseIDs(prev.Bases), baseIDs(next.Bases), maxDropPercent); err != nil {
		return err
	}
	return nil
}

func checkIDRatchet(sourceName, noun string, prevIDs, nextIDs []string, maxDropPercent int) error {
	if len(prevIDs) == 0 {
		return nil
	}
	nextSet := make(map[string]bool, len(nextIDs))
	for _, id := range nextIDs {
		nextSet[id] = true
	}
	var removed []string
	for _, id := range prevIDs {
		if !nextSet[id] {
			removed = append(removed, id)
		}
	}
	if len(removed) == 0 {
		return nil
	}
	sort.Strings(removed)
	fmt.Fprintf(os.Stderr, "  ratchet %s: %d previously published %s absent: %v\n", sourceName, len(removed), noun, removed)
	// Allow small single-item churn on tiny catalogs (<5 entries), while still
	// blocking wiping an entire catalog to 0 (already refused by buildSource).
	if len(prevIDs) < 5 {
		return nil
	}
	if len(removed)*100 > len(prevIDs)*maxDropPercent {
		pct := float64(len(removed)*100) / float64(len(prevIDs))
		return fmt.Errorf("ratchet: %s dropped %d/%d %s (%.1f%% > max %d%%); refusing to publish (pass --max-drop-percent=100 to override)",
			sourceName, len(removed), len(prevIDs), noun, pct, maxDropPercent)
	}
	return nil
}

func appIDs(apps []catEntry) []string {
	out := make([]string, len(apps))
	for i, a := range apps {
		out[i] = a.ID
	}
	return out
}

func baseIDs(bases []BaseEntry) []string {
	out := make([]string, len(bases))
	for i, b := range bases {
		out[i] = b.ID
	}
	return out
}
