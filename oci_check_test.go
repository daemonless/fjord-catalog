package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestSplitImageRef(t *testing.T) {
	cases := []struct {
		ref      string
		wantHost string
		wantRepo string
		wantTag  string
		wantOK   bool
	}{
		{"ghcr.io/daemonless/radarr:latest", "ghcr.io", "daemonless/radarr", "latest", true},
		{"ghcr.io/daemonless/radarr:pkg-latest", "ghcr.io", "daemonless/radarr", "pkg-latest", true},
		{"postgres:17", "registry-1.docker.io", "library/postgres", "17", true},
		{"docker.io/library/redis:7-alpine", "registry-1.docker.io", "library/redis", "7-alpine", true},
		{"localhost:5000/org/app:v1", "localhost:5000", "org/app", "v1", true},
		{"ghcr.io/daemonless/app@sha256:abcdef", "ghcr.io", "daemonless/app", "sha256:abcdef", true},
		{"ghcr.io/daemonless/app:${TAG}", "", "", "", false},
	}
	for _, tc := range cases {
		h, r, tag, ok := splitImageRef(tc.ref)
		if ok != tc.wantOK || h != tc.wantHost || r != tc.wantRepo || tag != tc.wantTag {
			t.Errorf("splitImageRef(%q) = (%q, %q, %q, %v), want (%q, %q, %q, %v)",
				tc.ref, h, r, tag, ok, tc.wantHost, tc.wantRepo, tc.wantTag, tc.wantOK)
		}
	}
}

func TestFilterVerifiedAppsDrops404AndKeepsTransient(t *testing.T) {
	checker := &ociChecker{
		checkFn: func(ctx context.Context, ref string) ociTagResult {
			switch ref {
			case "ghcr.io/ex/ok:latest":
				return ociTagResult{Exists: true, Definite: true}
			case "ghcr.io/ex/ok:missing", "ghcr.io/ex/dead:latest", "ghcr.io/ex/stack-missing:latest":
				return ociTagResult{Exists: false, Definite: true}
			case "ghcr.io/ex/flaky:latest":
				return ociTagResult{Exists: true, Definite: false, Err: errors.New("HTTP 429")}
			default:
				return ociTagResult{Exists: true, Definite: true}
			}
		},
	}

	appPartial := &DerivedApp{
		Entry: catEntry{
			ID:    "partial",
			Image: "ghcr.io/ex/ok:missing",
			Variants: []catVariant{
				{ID: "missing", Label: "Missing", Default: true, Image: "ghcr.io/ex/ok:missing", Version: "0.0"},
				{ID: "latest", Label: "Latest", Image: "ghcr.io/ex/ok:latest", Version: "1.2.3"},
			},
		},
		ManifestYAML: `services:
  app:
    image: ghcr.io/ex/ok:${TAG:-missing}
x-fjord:
  version: "0.1"
  info:
    id: partial
    name: Partial
    description: Partial app
    category: Utilities
    class: service
  variants:
    - id: missing
      label: Missing
      default: true
    - id: latest
      label: Latest
`,
	}

	appDead := &DerivedApp{
		Entry: catEntry{
			ID:    "dead",
			Image: "ghcr.io/ex/dead:latest",
			Variants: []catVariant{
				{ID: "latest", Label: "Latest", Default: true, Image: "ghcr.io/ex/dead:latest"},
			},
		},
	}

	appFlaky := &DerivedApp{
		Entry: catEntry{
			ID:    "flaky",
			Image: "ghcr.io/ex/flaky:latest",
			Variants: []catVariant{
				{ID: "latest", Label: "Latest", Default: true, Image: "ghcr.io/ex/flaky:latest"},
			},
		},
	}

	stackDead := &DerivedApp{
		Entry: catEntry{ID: "stack-dead", Class: "stack"},
		ManifestYAML: `services:
  app:
    image: ghcr.io/ex/stack-missing:${TAG:-latest}
`,
	}

	kept, dropped := filterVerifiedApps(context.Background(), []*DerivedApp{appPartial, appDead, appFlaky, stackDead}, checker)
	if len(kept) != 2 {
		t.Fatalf("kept = %d, want 2 (dropped=%v)", len(kept), dropped)
	}
	if kept[0].Entry.ID != "partial" || len(kept[0].Entry.Variants) != 1 || kept[0].Entry.Variants[0].ID != "latest" {
		t.Fatalf("unexpected partial variants: %+v", kept[0].Entry.Variants)
	}
	if !kept[0].Entry.Variants[0].Default || kept[0].Entry.Image != "ghcr.io/ex/ok:latest" || kept[0].Entry.Version != "1.2.3" {
		t.Fatalf("expected surviving variant promoted to default: %+v", kept[0].Entry)
	}
	if strings.Contains(kept[0].ManifestYAML, "id: missing") || !strings.Contains(kept[0].ManifestYAML, "default: true") {
		t.Fatalf("expected manifest variants pruned cleanly, got:\n%s", kept[0].ManifestYAML)
	}
	if kept[1].Entry.ID != "flaky" {
		t.Fatalf("expected transient 429 app kept, got %s", kept[1].Entry.ID)
	}
	if len(dropped) != 2 {
		t.Fatalf("expected 2 dropped apps (dead + stack-dead), got %v", dropped)
	}
}
