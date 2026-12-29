package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComposeFromContainerfileExplicitRegistrySkipsGit(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "myapp")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "HUGE"), []byte("should-not-copy"), 0o644); err != nil {
		t.Fatal(err)
	}
	cf := `FROM ghcr.io/daemonless/base:15
LABEL org.opencontainers.image.title="MyApp" \
      org.opencontainers.image.description="Self-hosted Forgejo app"
EXPOSE 8080
VOLUME /config
`
	if err := os.WriteFile(filepath.Join(repo, "Containerfile"), []byte(cf), 0o644); err != nil {
		t.Fatal(err)
	}

	copiedDir, parent, compose, err := containerfileRepoWithRegistry(repo, "myapp", "registry.example.com/team/")
	if err != nil {
		t.Fatalf("containerfileRepoWithRegistry: %v", err)
	}
	defer os.RemoveAll(parent)

	if !strings.Contains(string(compose), "image: registry.example.com/team/myapp:latest") {
		t.Fatalf("expected explicit registry in compose, got:\n%s", compose)
	}
	if fileExists(filepath.Join(copiedDir, ".git")) {
		t.Fatal("expected .git directory to be skipped when explicit registry is provided")
	}
}

func TestMergeOverridesDir(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "linuxserver")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	raw := `source: https://example.org/app
why: "Custom third-party web port override"
web_port: "9090"
`
	if err := os.WriteFile(filepath.Join(sub, "test-third-party-app.yaml"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	defer delete(lsOverrides, "test-third-party-app")

	if err := mergeOverridesDir(dir); err != nil {
		t.Fatalf("mergeOverridesDir: %v", err)
	}
	got, ok := lsOverrides["test-third-party-app"]
	if !ok || got.WebPort != "9090" {
		t.Fatalf("expected merged override web_port=9090, got %+v (ok=%v)", got, ok)
	}
}
