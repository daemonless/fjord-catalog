package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPhase3SingleImageMetadata(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "jellyfin")
	if err := os.MkdirAll(filepath.Join(repo, ".daemonless"), 0o755); err != nil {
		t.Fatal(err)
	}
	compose := `name: jellyfin
x-daemonless:
  title: Jellyfin
  description: Media server
  category: Media Servers
  tags: [Media, Streaming, media]
  hardware:
    gpu:
      mode: optional
      api: [vaapi]
      vendors: [intel, amd]
      reason: Hardware transcoding
  resources:
    min_memory: 512M
    recommended_memory: 2G
    min_cpus: 2
    shm_size: 256M
  docs:
    env:
      TZ:
        desc: Timezone
        hint: IANA timezone name
        placeholder: America/New_York
    volumes:
      /config:
        desc: Configuration
        workload_profile: config
services:
  jellyfin:
    image: ghcr.io/daemonless/jellyfin:latest
    environment:
      - TZ=UTC
    volumes:
      - /containers/jellyfin:/config
    ports:
      - 8096:8096
`
	cfg := `cit:
  mode: health
  port: 8096
  health: /health
  wait: 90
`
	cf := `FROM ghcr.io/daemonless/base:15
LABEL org.opencontainers.image.licenses="GPL-2.0-only" \
      org.opencontainers.image.source="https://github.com/daemonless/jellyfin"
`
	if err := os.WriteFile(filepath.Join(repo, "compose.yaml"), []byte(compose), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".daemonless", "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "Containerfile"), []byte(cf), 0o644); err != nil {
		t.Fatal(err)
	}

	d, err := deriveManifest([]byte(compose), []byte(cfg), repo, "jellyfin", nil)
	if err != nil {
		t.Fatalf("deriveManifest: %v", err)
	}
	if err := validateComposeYAML([]byte(d.manifestYAML)); err != nil {
		t.Fatalf("manifest failed v1 schema: %v", err)
	}
	if d.serviceCount != 1 {
		t.Fatalf("serviceCount = %d, want 1", d.serviceCount)
	}
	if d.license != "GPL-2.0-only" {
		t.Fatalf("license = %q, want GPL-2.0-only", d.license)
	}
	if d.repoURL != "https://github.com/daemonless/jellyfin" {
		t.Fatalf("repoURL = %q", d.repoURL)
	}
	if !slices.Equal(d.tags, []string{"media", "streaming"}) {
		t.Fatalf("tags = %v, want [media streaming]", d.tags)
	}
	if d.xf.Info.WebContainerPort != 8096 {
		t.Fatalf("web_container_port = %d, want 8096", d.xf.Info.WebContainerPort)
	}
	if d.xf.Health == nil || d.xf.Health.Type != "http" || d.xf.Health.Port != 8096 || d.xf.Health.Path != "/health" || d.xf.Health.StartupSeconds != 90 {
		t.Fatalf("unexpected health: %+v", d.xf.Health)
	}
	if d.xf.Resources == nil || d.xf.Resources.MinMemory != "512M" || d.xf.Resources.RecommendedMemory != "2G" || d.xf.Resources.MinCPUs != 2 || d.xf.Resources.ShmSize != "256M" {
		t.Fatalf("unexpected resources: %+v", d.xf.Resources)
	}

	entry := catalogEntryFor(d, "jellyfin")
	if entry.ServiceCount != 1 || entry.License != "GPL-2.0-only" || entry.RepositoryURL != "https://github.com/daemonless/jellyfin" {
		t.Fatalf("unexpected catalog entry: %+v", entry)
	}
	if entry.Hardware == nil || entry.Hardware.GPU == nil || entry.Hardware.GPU.Mode != "optional" {
		t.Fatalf("expected catalog hardware.gpu summary, got %+v", entry.Hardware)
	}
	cat := catalogFile{
		CatalogName:  "Test",
		FjordVersion: "0.1",
		Kind:         "apps",
		Maintainer:   "https://example.org",
		Generated:    "2026-12-29T12:00:00Z",
		Apps:         []catEntry{entry},
	}
	b, _ := json.Marshal(cat)
	if err := validateCatalogJSON(b); err != nil {
		t.Fatalf("catalog failed v1 schema: %v", err)
	}
}

func TestPhase3StackMetadataAndTCPHealth(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "mystack")
	if err := os.MkdirAll(filepath.Join(repo, ".daemonless"), 0o755); err != nil {
		t.Fatal(err)
	}
	compose := `name: mystack
x-daemonless:
  title: MyStack
  description: Multi-service app
  category: Productivity
  license: MIT
  networking:
    app: default
    db: private
services:
  app:
    image: ghcr.io/daemonless/mystack:latest
    environment:
      - APP_NAME=${APP_NAME}
    ports:
      - "${WEB_PORT:-3000}:8080"
  db:
    image: ghcr.io/daemonless/postgres:17
`
	cfg := `cit:
  mode: port
  port: 8080
  wait: 45
`
	if err := os.WriteFile(filepath.Join(repo, "compose.yaml"), []byte(compose), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "example.env"), []byte("APP_NAME=\"Quoted Name\"\nWEB_PORT=3000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".daemonless", "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}

	d, err := deriveManifest([]byte(compose), []byte(cfg), repo, "mystack", nil)
	if err != nil {
		t.Fatalf("deriveManifest stack: %v", err)
	}
	if err := validateComposeYAML([]byte(d.manifestYAML)); err != nil {
		t.Fatalf("stack manifest failed v1 schema: %v", err)
	}
	if d.serviceCount != 2 {
		t.Fatalf("serviceCount = %d, want 2", d.serviceCount)
	}
	if d.xf.Info.WebContainerPort != 8080 {
		t.Fatalf("web_container_port = %d, want 8080", d.xf.Info.WebContainerPort)
	}
	if d.xf.Health == nil || d.xf.Health.Type != "tcp" || d.xf.Health.Port != 8080 || d.xf.Health.StartupSeconds != 45 {
		t.Fatalf("unexpected tcp health: %+v", d.xf.Health)
	}
	for _, v := range d.xf.Variables {
		if v.Name == "WEB_PORT" && v.Type != "port" {
			t.Fatalf("WEB_PORT type = %q, want port", v.Type)
		}
		if v.Name == "APP_NAME" && v.Default != "Quoted Name" {
			t.Fatalf("APP_NAME default = %q, want unquoted %q", v.Default, "Quoted Name")
		}
	}
}

func TestPhase3BasesExtraFields(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bases.yaml")
	raw := `bases:
  - id: base-rcd
    name: base-rcd
    repo: ghcr.io/daemonless/base-rcd
    architectures: [amd64, arm64]
    init: rcd
    shell: /bin/sh
    tags: ["15", "15-latest"]
`
	if err := os.WriteFile(p, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	bases, err := loadBases(p)
	if err != nil {
		t.Fatalf("loadBases: %v", err)
	}
	if len(bases) != 1 || bases[0].Init != "rcd" || bases[0].Shell != "/bin/sh" || !slices.Equal(bases[0].Architectures, []string{"amd64", "arm64"}) {
		t.Fatalf("unexpected base entry: %+v", bases)
	}
	cat := catalogFile{
		CatalogName:  "Bases",
		FjordVersion: "0.1",
		Kind:         "bases",
		Maintainer:   "https://example.org",
		Generated:    "2026-12-29T12:00:00Z",
		Apps:         []catEntry{},
		Bases:        bases,
	}
	b, _ := json.Marshal(cat)
	if err := validateCatalogJSON(b); err != nil {
		t.Fatalf("bases catalog failed v1 schema: %v", err)
	}
}
