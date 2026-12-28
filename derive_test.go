package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// A tool that runs and exits, an image only built FROM, or a part of a
// stack is not an app the store offers: the builder skips it by its
// x-daemonless class.
func TestToolsAndBaseImagesAreNotApps(t *testing.T) {
	for _, class := range []string{"cli", "base", "part"} {
		compose := "name: tool\nx-daemonless:\n  title: Tool\n  class: " + class + "\nservices:\n  tool:\n    image: ghcr.io/daemonless/tool:latest\n"
		dir := t.TempDir()
		_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644)
		_, err := deriveManifest([]byte(compose), nil, dir, "tool", nil)
		if err == nil || !strings.Contains(err.Error(), "class "+class) {
			t.Errorf("class %s: want a skip naming the class, got %v", class, err)
		}
	}
	// The same compose with no class is an ordinary service and derives.
	compose := "name: app\nx-daemonless:\n  title: App\nservices:\n  app:\n    image: ghcr.io/daemonless/app:latest\n    ports: [\"8080:8080\"]\n"
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644)
	if _, err := deriveManifest([]byte(compose), nil, dir, "app", nil); err != nil {
		t.Errorf("a service should derive, got %v", err)
	}
}

// One service plus an example.env is an image, not a stack: it keeps its
// variants. The stack path is for composes with several services.
func TestOneServiceWithExampleEnvStaysAnImage(t *testing.T) {
	compose := "name: app\nx-daemonless:\n  title: App\nservices:\n  app:\n    image: ghcr.io/daemonless/app:latest\n    environment:\n      - APP_DB=${APP_DB:-sqlite}\n    ports: [\"8080:8080\"]\n"
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "example.env"), []byte("TZ=UTC\n"), 0o644)
	d, err := deriveManifest([]byte(compose), nil, dir, "app", nil)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	if d.xf.Info.Class == "stack" {
		t.Errorf("derived as a stack; want an image with its version picker")
	}
}

// An env value with a compose fallback is optional: the service runs
// without it, so the wizard must not demand it.
func TestComposeFallbackMakesAVariableOptional(t *testing.T) {
	compose := "name: app\nx-daemonless:\n  title: App\nservices:\n  app:\n    image: ghcr.io/daemonless/app:latest\n    environment:\n      - APP_DB_HOST=${APP_DB_HOST:-}\n      - APP_DB_TYPE=${APP_DB_TYPE:-sqlite}\n      - APP_KEY=\n    ports: [\"8080:8080\"]\n"
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644)
	d, err := deriveManifest([]byte(compose), nil, dir, "app", nil)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	got := map[string]bool{}
	for _, v := range d.xf.Variables {
		got[v.Name] = v.Optional
	}
	if !got["APP_DB_HOST"] || !got["APP_DB_TYPE"] {
		t.Errorf("fallback variables should be optional, got %v", got)
	}
	if got["APP_KEY"] {
		t.Errorf("a plain empty value stays required, got %v", got)
	}
}

// A service behind a compose profile is a part on offer, not part of the
// default install: it stays out of the stack's manifest, its variables too.
func TestProfiledServicesStayOutOfTheStackManifest(t *testing.T) {
	compose := "name: photos\nx-daemonless:\n  title: Photos\n  type: stack\nservices:\n  server:\n    image: ghcr.io/daemonless/photos-server:latest\n    environment:\n      - TZ=${TZ}\n    depends_on:\n      - db\n      - proxy\n  proxy:\n    image: ghcr.io/daemonless/photos-proxy:latest\n    profiles: [proxy]\n    environment:\n      - PUBLIC_BASE_URL=${PUBLIC_BASE_URL:-}\n  db:\n    image: ghcr.io/daemonless/postgres:17\n"
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "example.env"), []byte("TZ=UTC\n"), 0o644)
	d, err := deriveManifest([]byte(compose), nil, dir, "photos", nil)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	if strings.Contains(d.manifestYAML, "photos-proxy") {
		t.Errorf("the profiled service is in the manifest:\n%s", d.manifestYAML)
	}
	if strings.Contains(d.manifestYAML, "- proxy") {
		t.Errorf("the dropped service is still a depends_on")
	}
	for _, v := range d.xf.Variables {
		if v.Name == "PUBLIC_BASE_URL" {
			t.Errorf("a variable only the dropped service reads is still asked for")
		}
	}
	if !strings.Contains(d.manifestYAML, "- db") {
		t.Errorf("the other depends_on entry went missing")
	}
}

// A ${VAR} in a comment is prose, not a variable.
func TestCommentedVariableIsNotAsked(t *testing.T) {
	compose := "name: app\nx-daemonless:\n  title: App\n  type: stack\nservices:\n  app:\n    # Tag in a ${VAR} so the wizard offers versions.\n    image: ghcr.io/daemonless/app:${APP_TAG:-latest}\n    environment:\n      - TZ=${TZ}  # or ${OTHER}\n  db:\n    image: ghcr.io/daemonless/postgres:17\n"
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644)
	d, err := deriveManifest([]byte(compose), nil, dir, "app", nil)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	got := map[string]bool{}
	for _, v := range d.xf.Variables {
		got[v.Name] = true
	}
	if got["VAR"] || got["OTHER"] {
		t.Errorf("a variable from a comment is asked for: %v", got)
	}
	if !got["APP_TAG"] || !got["TZ"] {
		t.Errorf("the compose's own variables went missing: %v", got)
	}
}

// A docs entry can mark a variable as the address the app is opened at:
// the variable becomes fjord's public_url kind.
func TestDocsPublicURL(t *testing.T) {
	compose := "name: app\nx-daemonless:\n  title: App\n  docs:\n    env:\n      APP_URL:\n        desc: Address you open it at\n        public_url: true\n        optional: true\nservices:\n  app:\n    image: ghcr.io/daemonless/app:latest\n    environment:\n      - APP_URL=\n    ports: [\"8080:8080\"]\n"
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644)
	d, err := deriveManifest([]byte(compose), nil, dir, "app", nil)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	for _, v := range d.xf.Variables {
		if v.Name == "APP_URL" && (v.Type != "public_url" || !v.Optional) {
			t.Fatalf("APP_URL = %+v, want an optional public_url", v)
		}
	}
}

// public_url: domain is an address that must be https with a domain name
// (passkeys): still the public_url type, so readers that predate it keep
// working, plus needs: domain. behind_proxy is copied as given, and the
// default stays the value that is safe without a proxy.
func TestDocsPublicURLDomainAndBehindProxy(t *testing.T) {
	compose := "name: app\nx-daemonless:\n  title: App\n  docs:\n    env:\n      APP_URL:\n        desc: Public HTTPS URL\n        public_url: domain\n        level: primary\n      TRUST_PROXY:\n        desc: Trust a reverse proxy\n        behind_proxy: \"true\"\n      OTHER_URL:\n        desc: Any address\n        public_url: true\nservices:\n  app:\n    image: ghcr.io/daemonless/app:latest\n    environment:\n      - APP_URL=\n      - TRUST_PROXY=false\n      - OTHER_URL=\n    ports: [\"8080:8080\"]\n"
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644)
	d, err := deriveManifest([]byte(compose), nil, dir, "app", nil)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	got := map[string]variable{}
	for _, v := range d.xf.Variables {
		got[v.Name] = v
	}
	if v := got["APP_URL"]; v.Type != "public_url" || v.Needs != "domain" || v.Level != "primary" {
		t.Errorf("APP_URL = %+v, want a primary public_url that needs a domain", v)
	}
	if v := got["OTHER_URL"]; v.Type != "public_url" || v.Needs != "" {
		t.Errorf("OTHER_URL = %+v, want a public_url with no needs", v)
	}
	if v := got["TRUST_PROXY"]; v.BehindProxy != "true" || v.Default != "false" {
		t.Errorf("TRUST_PROXY = %+v, want default false and behind_proxy true", v)
	}
	out, err := yaml.Marshal(d.xf.Variables)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "needs: domain") || !strings.Contains(string(out), "behind_proxy: \"true\"") {
		t.Errorf("manifest lacks the new fields:\n%s", out)
	}
}

// public_url takes true, false or domain; anything else is a mistake in the
// image's docs, said rather than read as false.
func TestDocsPublicURLBadValue(t *testing.T) {
	var d docEntry
	if err := yaml.Unmarshal([]byte("desc: x\npublic_url: https\n"), &d); err == nil {
		t.Fatalf("public_url: https was accepted: %+v", d)
	}
	if err := yaml.Unmarshal([]byte("desc: x\npublic_url: false\n"), &d); err != nil || d.PublicURL {
		t.Fatalf("public_url: false gave %+v, %v", d, err)
	}
}

// fjord makes a required secret up; `generate: false` marks one only its
// owner has (cloudflared's tunnel token). A _FILE variable is the path to a
// secret, not the secret.
func TestDocsGenerateFalse(t *testing.T) {
	compose := "name: app\nx-daemonless:\n  title: App\n  docs:\n    env:\n      TUNNEL_TOKEN:\n        desc: Your tunnel token\n        generate: false\nservices:\n  app:\n    image: ghcr.io/daemonless/app:latest\n    environment:\n      - TUNNEL_TOKEN=\n      - AGENT_SECRET=change-me\n      - JWT_SECRET_FILE=/run/secret\n    ports: [\"8080:8080\"]\n"
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644)
	d, err := deriveManifest([]byte(compose), nil, dir, "app", nil)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	got := map[string]variable{}
	for _, v := range d.xf.Variables {
		got[v.Name] = v
	}
	if v := got["TUNNEL_TOKEN"]; v.Type != "secret" || v.Generate == nil || *v.Generate {
		t.Errorf("TUNNEL_TOKEN = %+v, want a secret with generate: false", v)
	}
	if v := got["AGENT_SECRET"]; v.Type != "secret" || v.Generate != nil {
		t.Errorf("AGENT_SECRET = %+v, want a secret fjord may make up", v)
	}
	if v := got["JWT_SECRET_FILE"]; v.Type != "string" {
		t.Errorf("JWT_SECRET_FILE = %+v, want a string (a path)", v)
	}
}

// `format: base64` under x-daemonless.docs.env carries through to x-fjord on
// both single-image apps and multi-service stacks; unset secrets omit format.
func TestDocsSecretFormat(t *testing.T) {
	single := "name: app\nx-daemonless:\n  title: App\n  docs:\n    env:\n      ENCRYPTION_KEY:\n        desc: 32-byte key\n        format: base64\n      ADMIN_PASSWORD:\n        desc: Admin password\n        format: password\nservices:\n  app:\n    image: ghcr.io/daemonless/app:latest\n    environment:\n      - ENCRYPTION_KEY=\n      - ADMIN_PASSWORD=Complexpass#123\n      - OTHER_SECRET=\n    ports: [\"8080:8080\"]\n"
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(single), 0o644)
	d, err := deriveManifest([]byte(single), nil, dir, "app", nil)
	if err != nil {
		t.Fatalf("derive single: %v", err)
	}
	got := map[string]variable{}
	for _, v := range d.xf.Variables {
		got[v.Name] = v
	}
	if v := got["ENCRYPTION_KEY"]; v.Type != "secret" || v.Format != "base64" {
		t.Errorf("single ENCRYPTION_KEY = %+v, want secret with format: base64", v)
	}
	if v := got["ADMIN_PASSWORD"]; v.Type != "secret" || v.Format != "password" {
		t.Errorf("single ADMIN_PASSWORD = %+v, want secret with format: password", v)
	}
	if v := got["OTHER_SECRET"]; v.Type != "secret" || v.Format != "" {
		t.Errorf("single OTHER_SECRET = %+v, want secret with empty format", v)
	}
	if !strings.Contains(d.manifestYAML, "format: base64") || !strings.Contains(d.manifestYAML, "format: password") {
		t.Errorf("single manifestYAML missing format: base64/password:\n%s", d.manifestYAML)
	}

	stackCompose := "name: app\nx-daemonless:\n  title: App\n  type: stack\n  docs:\n    env:\n      PASSWORD_ENCRYPTION_KEY:\n        desc: Base64 32-byte key\n        format: base64\nservices:\n  api:\n    image: ghcr.io/daemonless/app:latest\n    environment:\n      - PASSWORD_ENCRYPTION_KEY=${PASSWORD_ENCRYPTION_KEY}\n      - DB_PASSWORD=${DB_PASSWORD}\n  db:\n    image: ghcr.io/daemonless/postgres:17\n"
	sdir := t.TempDir()
	_ = os.WriteFile(filepath.Join(sdir, "compose.yaml"), []byte(stackCompose), 0o644)
	_ = os.WriteFile(filepath.Join(sdir, "example.env"), []byte("PASSWORD_ENCRYPTION_KEY=changeme\nDB_PASSWORD=postgres\n"), 0o644)
	sd, err := deriveManifest([]byte(stackCompose), nil, sdir, "app", nil)
	if err != nil {
		t.Fatalf("derive stack: %v", err)
	}
	sgot := map[string]variable{}
	for _, v := range sd.xf.Variables {
		sgot[v.Name] = v
	}
	if v := sgot["PASSWORD_ENCRYPTION_KEY"]; v.Type != "secret" || v.Format != "base64" || v.Default != "" {
		t.Errorf("stack PASSWORD_ENCRYPTION_KEY = %+v, want required secret with format: base64", v)
	}
	if v := sgot["DB_PASSWORD"]; v.Type != "secret" || v.Format != "" {
		t.Errorf("stack DB_PASSWORD = %+v, want secret with empty format", v)
	}
	if !strings.Contains(sd.manifestYAML, "format: base64") {
		t.Errorf("stack manifestYAML missing format: base64:\n%s", sd.manifestYAML)
	}
}

// Two folders named alike keep two variables, so two folders on the host.
func TestDeriveVolumesNamedAlike(t *testing.T) {
	compose := []byte(`x-daemonless:
  title: SearXNG
services:
  searxng:
    image: ghcr.io/x/searxng:latest
    ports: ["8080:8080"]
    volumes:
      - /containers/searxng/etc:/usr/local/etc/searxng
      - /path/to/containers/searxng/cache:/var/cache/searxng
`)
	d, err := deriveManifest(compose, nil, t.TempDir(), "searxng", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"${SEARXNG_DATA}:/usr/local/etc/searxng"`, `"${CACHE_SEARXNG_DATA}:/var/cache/searxng"`} {
		if !strings.Contains(d.manifestYAML, want) {
			t.Errorf("manifest lacks %s:\n%s", want, d.manifestYAML)
		}
	}
}

// x-daemonless.name_env reaches the manifest as info.name_env: fjord fills
// those variables with the names it gives the app (SABnzbd's whitelist).
func TestNameEnvCarried(t *testing.T) {
	compose := "name: app\nx-daemonless:\n  title: App\n  name_env:\n    HOST_ALLOWLIST: \"{names}\"\nservices:\n  app:\n    image: ghcr.io/daemonless/app:latest\n    ports: [\"8080:8080\"]\n"
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644)
	d, err := deriveManifest([]byte(compose), nil, dir, "app", nil)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	if d.xf.Info.NameEnv["HOST_ALLOWLIST"] != "{names}" || !strings.Contains(d.manifestYAML, "name_env:") {
		t.Fatalf("got %v\n%s", d.xf.Info.NameEnv, d.manifestYAML)
	}
}

// A repo with a Containerfile.linux runs on Linux too: its entry says so, so
// a Linux fjord lists it from a FreeBSD catalog.
func TestLinuxImageWidensOS(t *testing.T) {
	compose := []byte("x-daemonless:\n  title: App\nservices:\n  app:\n    image: ghcr.io/daemonless/app:latest\n    ports: [\"8080:8080\"]\n")
	dir := t.TempDir()
	d, err := deriveManifest(compose, nil, dir, "app", nil)
	if err != nil {
		t.Fatal(err)
	}
	if e := catalogEntryFor(d, "app"); e.OS != nil {
		t.Fatalf("no Containerfile.linux: os %v, want the catalog's", e.OS)
	}
	_ = os.WriteFile(filepath.Join(dir, "Containerfile.linux"), []byte("FROM alpine\n"), 0o644)
	if d, err = deriveManifest(compose, nil, dir, "app", nil); err != nil {
		t.Fatal(err)
	}
	if e := catalogEntryFor(d, "app"); strings.Join(e.OS, ",") != "freebsd,linux" {
		t.Fatalf("os %v, want freebsd,linux", e.OS)
	}
}

// x-daemonless.provides reaches the manifest as x-fjord.provides: the reverse
// proxy is fjord's names provider only when its manifest says so.
func TestProvidesCarried(t *testing.T) {
	compose := []byte("x-daemonless:\n  title: Proxy\n  provides:\n    names:\n      port: 8443\n      key: ${RP_PAIRING_KEY}\nservices:\n  proxy:\n    image: ghcr.io/daemonless/proxy:latest\n    environment:\n      - RP_PAIRING_KEY=\n    ports: [\"8443:8443\"]\n")
	d, err := deriveManifest(compose, nil, t.TempDir(), "proxy", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"provides:", "names:", "port: 8443", "key: ${RP_PAIRING_KEY}"} {
		if !strings.Contains(d.manifestYAML, want) {
			t.Errorf("manifest lacks %q:\n%s", want, d.manifestYAML)
		}
	}
}

// A stack's example.env or ${VAR:-password} default on a secret is a
// placeholder everyone would share: clear it and keep the secret required so
// fjord makes one up, unless docs or a ${VAR:-${OTHER}} chain marks it optional.
func TestStackSecretsDropExampleDefaults(t *testing.T) {
	compose := "name: app\nx-daemonless:\n  title: App\n  type: stack\n  docs:\n    env:\n      OPT_SECRET:\n        desc: Generated on first start if unset\n        optional: true\nservices:\n  app:\n    image: ghcr.io/daemonless/app:latest\n    environment:\n      - DB_PASSWORD=${DB_PASSWORD}\n      - POSTGRES_PASSWORD=${POSTGRES_PASSWORD:-weakpass}\n      - ROOT_PASSWORD=${ROOT_PASSWORD:-${DB_PASSWORD}}\n      - OPT_SECRET=${OPT_SECRET:-}\n  db:\n    image: ghcr.io/daemonless/postgres:17\n"
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "example.env"), []byte("DB_PASSWORD=postgres\nPOSTGRES_PASSWORD=weakpass\n"), 0o644)
	d, err := deriveManifest([]byte(compose), nil, dir, "app", nil)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	got := map[string]variable{}
	for _, v := range d.xf.Variables {
		got[v.Name] = v
	}
	for _, name := range []string{"DB_PASSWORD", "POSTGRES_PASSWORD"} {
		if v := got[name]; v.Type != "secret" || v.Default != "" || v.Optional {
			t.Errorf("%s = %+v, want required secret with empty default", name, v)
		}
	}
	for _, name := range []string{"ROOT_PASSWORD", "OPT_SECRET"} {
		if v := got[name]; v.Type != "secret" || v.Default != "" || !v.Optional {
			t.Errorf("%s = %+v, want optional secret with empty default", name, v)
		}
	}
}

// A stack entry takes its parts list, image, and version from the sibling
// class: part repos its services run (not from a database listed first), and
// marks a variable on the host side of a subpath volume (${DATA_DIR}/db:/...)
// as a path.
func TestStackPartsVersionAndSubpathVolume(t *testing.T) {
	repos := t.TempDir()
	writeRepo := func(id, compose, sbom string) {
		dir := filepath.Join(repos, id)
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644)
		if sbom != "" {
			_ = os.WriteFile(filepath.Join(dir, "sbom.json"), []byte(sbom), 0o644)
		}
	}
	writeRepo("postgres", "name: postgres\nx-daemonless:\n  title: PostgreSQL\nservices:\n  postgres:\n    image: ghcr.io/daemonless/postgres:16\n", "")
	writeRepo("weavestream-api", "name: weavestream-api\nx-daemonless:\n  title: Weavestream API\n  class: part\nservices:\n  api:\n    image: ghcr.io/daemonless/weavestream-api:latest\n",
		`{"image":"weavestream-api","tags":{"latest":{"app_version":"1.11.1"}}}`)
	writeRepo("weavestream-web", "name: weavestream-web\nx-daemonless:\n  title: Weavestream Web\n  class: part\nservices:\n  web:\n    image: ghcr.io/daemonless/weavestream-web:latest\n",
		`{"image":"weavestream-web","tags":{"latest":{"app_version":"1.11.1"}}}`)

	stackCompose := `name: weavestream
x-daemonless:
  title: Weavestream
  type: stack
services:
  postgres:
    image: ghcr.io/daemonless/postgres:16
    volumes:
      - ${DATA_DIR}/postgres:/var/lib/postgresql/data
  api:
    image: ghcr.io/daemonless/weavestream-api:latest
  web:
    image: ghcr.io/daemonless/weavestream-web:latest
    ports:
      - "${WEB_HOST_PORT:-3000}:3000"
`
	stackDir := filepath.Join(repos, "weavestream")
	writeRepo("weavestream", stackCompose, "")
	_ = os.WriteFile(filepath.Join(stackDir, "example.env"), []byte("DATA_DIR=/var/db/weavestream\n"), 0o644)

	d, err := deriveManifest([]byte(stackCompose), nil, stackDir, "weavestream", nil)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	e := catalogEntryFor(d, "weavestream")
	if e.Image != "ghcr.io/daemonless/weavestream-api" {
		t.Errorf("stack image = %q, want first part's image", e.Image)
	}
	if e.Version != "1.11.1" {
		t.Errorf("stack version = %q, want 1.11.1 from first part", e.Version)
	}
	if len(e.Parts) != 2 || e.Parts[0].ID != "weavestream-api" || e.Parts[0].Name != "Weavestream API" || e.Parts[1].ID != "weavestream-web" {
		t.Errorf("stack parts = %+v, want [weavestream-api, weavestream-web]", e.Parts)
	}
	if strings.Contains(d.manifestYAML, "1.11.1") {
		t.Errorf("manifest YAML should stay version-free:\n%s", d.manifestYAML)
	}
	var dataDir variable
	for _, v := range d.xf.Variables {
		if v.Name == "DATA_DIR" {
			dataDir = v
		}
	}
	if dataDir.Type != "path" {
		t.Errorf("DATA_DIR = %+v, want type: path for ${DATA_DIR}/postgres:/...", dataDir)
	}
}

func TestTypedVariablesDerived(t *testing.T) {
	compose := `name: pkg-cache
x-daemonless:
  title: pkg-cache
  docs:
    env:
      SKIP_CHOWN: "Skip ownership fixes"
      LEGACY_BOOL:
        desc: "Legacy flag"
        type: bool
        on: "yes"
        off: "no"
      WORKERS:
        desc: "Worker count"
        type: int
        min: 1
        max: 16
      LOG_LEVEL:
        desc: "Log level"
        type: choice
        options:
          - debug
          - value: info
            label: Info
      PKG_CACHE_SIZE: "Maximum disk cache size"
services:
  pkg-cache:
    image: ghcr.io/daemonless/pkg-cache:latest
    environment:
      - SKIP_CHOWN=false
      - LEGACY_BOOL=yes
      - WORKERS=4
      - LOG_LEVEL=info
      - PKG_CACHE_SIZE=50g
    ports: ["8080:8080"]
`
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644)
	d, err := deriveManifest([]byte(compose), nil, dir, "pkg-cache", nil)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	got := map[string]variable{}
	for _, v := range d.xf.Variables {
		got[v.Name] = v
	}
	if v := got["SKIP_CHOWN"]; v.Type != "bool" || v.Default != "false" {
		t.Errorf("SKIP_CHOWN = %+v, want bool default false", v)
	}
	if v := got["LEGACY_BOOL"]; v.Type != "bool" || v.On != "yes" || v.Off != "no" {
		t.Errorf("LEGACY_BOOL = %+v, want bool on=yes off=no", v)
	}
	if v := got["WORKERS"]; v.Type != "int" || v.Min == nil || *v.Min != 1 || v.Max == nil || *v.Max != 16 {
		t.Errorf("WORKERS = %+v, want int [1..16]", v)
	}
	if v := got["LOG_LEVEL"]; v.Type != "choice" || len(v.Options) != 2 || v.Options[0].Value != "debug" || v.Options[1].Label != "Info" {
		t.Errorf("LOG_LEVEL = %+v, want choice with 2 options", v)
	}
	if v := got["PKG_CACHE_SIZE"]; v.Type != "size" || v.Default != "50g" {
		t.Errorf("PKG_CACHE_SIZE = %+v, want size default 50g", v)
	}
}

// Secret-looking names with boolean defaults become toggles rather than secrets
// unless docs say otherwise, and explicit docs types win before defaults are
// cleared or generate: false is computed (both image and stack paths).
func TestSecretTypePrecedenceAndBoolDefaults(t *testing.T) {
	imgCompose := `name: sshd
x-daemonless:
  title: SSH
  docs:
    env:
      ACCESS_KEY:
        desc: "Login name"
        type: string
      TS_AUTHKEY:
        desc: "Auth key from provider"
        type: secret
        generate: false
      FORCED_SECRET_FLAG:
        desc: "Explicitly marked secret"
        type: secret
services:
  sshd:
    image: ghcr.io/daemonless/sshd:latest
    environment:
      - PASSWORD_ACCESS=false
      - ACCESS_KEY=${ACCESS_KEY:-admin}
      - TS_AUTHKEY=tskey-auth-xxxx
      - FORCED_SECRET_FLAG=false
    ports: ["2222:2222"]
`
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(imgCompose), 0o644)
	d, err := deriveManifest([]byte(imgCompose), nil, dir, "sshd", nil)
	if err != nil {
		t.Fatalf("derive image: %v", err)
	}
	got := map[string]variable{}
	for _, v := range d.xf.Variables {
		got[v.Name] = v
	}
	if v := got["PASSWORD_ACCESS"]; v.Type != "bool" || v.Default != "false" {
		t.Errorf("PASSWORD_ACCESS = %+v, want bool default false", v)
	}
	if v := got["ACCESS_KEY"]; v.Type != "string" || v.Default != "admin" {
		t.Errorf("ACCESS_KEY = %+v, want string keeping default admin", v)
	}
	if v := got["TS_AUTHKEY"]; v.Type != "secret" || v.Default != "" || v.Generate == nil || *v.Generate {
		t.Errorf("TS_AUTHKEY = %+v, want secret with empty default and generate: false", v)
	}
	if v := got["FORCED_SECRET_FLAG"]; v.Type != "secret" || v.Default != "" {
		t.Errorf("FORCED_SECRET_FLAG = %+v, want explicit secret with empty default", v)
	}

	stackCompose := `name: portal
x-daemonless:
  title: Portal
  type: stack
  docs:
    env:
      ACCESS_KEY:
        desc: "Login name"
        type: string
      CORE_MACHINEKEY:
        desc: "Signing key"
        type: secret
      GIVEN_AUTHKEY:
        desc: "Provider key"
        type: secret
        generate: false
        optional: true
services:
  app:
    image: ghcr.io/daemonless/portal:latest
    environment:
      - PASSWORD_ACCESS=${PASSWORD_ACCESS:-false}
      - ACCESS_KEY=${ACCESS_KEY:-admin}
      - CORE_MACHINEKEY=${CORE_MACHINEKEY:-weakkey}
      - GIVEN_AUTHKEY=${GIVEN_AUTHKEY:-placeholder}
  db:
    image: ghcr.io/daemonless/postgres:17
`
	sdir := t.TempDir()
	_ = os.WriteFile(filepath.Join(sdir, "compose.yaml"), []byte(stackCompose), 0o644)
	_ = os.WriteFile(filepath.Join(sdir, "example.env"), []byte(""), 0o644)
	sd, err := deriveManifest([]byte(stackCompose), nil, sdir, "portal", nil)
	if err != nil {
		t.Fatalf("derive stack: %v", err)
	}
	sgot := map[string]variable{}
	for _, v := range sd.xf.Variables {
		sgot[v.Name] = v
	}
	if v := sgot["PASSWORD_ACCESS"]; v.Type != "bool" || v.Default != "false" {
		t.Errorf("stack PASSWORD_ACCESS = %+v, want bool default false", v)
	}
	if v := sgot["ACCESS_KEY"]; v.Type != "string" || v.Default != "admin" || !v.Optional {
		t.Errorf("stack ACCESS_KEY = %+v, want optional string keeping default admin", v)
	}
	if v := sgot["CORE_MACHINEKEY"]; v.Type != "secret" || v.Default != "" || v.Optional {
		t.Errorf("stack CORE_MACHINEKEY = %+v, want required secret with empty default", v)
	}
	if v := sgot["GIVEN_AUTHKEY"]; v.Type != "secret" || v.Default != "" || !v.Optional || v.Generate == nil || *v.Generate {
		t.Errorf("stack GIVEN_AUTHKEY = %+v, want optional secret with generate: false", v)
	}
}

// An image repo (`type != "stack"`) that bundles a backing sidecar alongside
// an example.env stays a `service` with its own build variants (and normalizes
// a legacy `${APP_TAG}` placeholder on its own image so the wizard offers one
// version picker), while a `type: stack` repo keeps `class: "stack"` with no
// top-level variants and preserves per-component `image_tag` variables.
func TestPrimaryImageWithSidecarsKeepsVariants(t *testing.T) {
	repos := t.TempDir()
	appDir := filepath.Join(repos, "board")
	_ = os.MkdirAll(filepath.Join(appDir, ".daemonless"), 0o755)

	compose := `name: board
x-daemonless:
  title: Board
  name_env:
    HOST_ALLOWLIST: "{names}"
  networking:
    board: default
    "*": private
  hostnames:
    postgres: POSTGRES_HOST
services:
  postgres:
    image: ghcr.io/daemonless/postgres:18
    environment:
      - POSTGRES_PASSWORD=${POSTGRES_PASSWORD}
    volumes:
      - ${DB_DATA_LOCATION}:/var/lib/postgresql/data
  board:
    image: ghcr.io/daemonless/board:${BOARD_TAG:-latest}
    environment:
      - POSTGRES_HOST=${POSTGRES_HOST:-127.0.0.1}
      - POSTGRES_PASSWORD=${POSTGRES_PASSWORD}
    volumes:
      - ${BOARD_CONFIG_PATH}:/config
`
	cfg := `build:
  architectures: [amd64, arm64]
  variants:
    - tag: latest
      default: true
    - tag: pkg
`
	sbom := `{"image":"board","tags":{"latest":{"app_version":"2.4.0"},"pkg":{"app_version":"2.3.1"}}}`
	_ = os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte(compose), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, ".daemonless", "config.yaml"), []byte(cfg), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "example.env"), []byte("BOARD_CONFIG_PATH=/containers/board/config\nDB_DATA_LOCATION=/containers/board/db\nPOSTGRES_PASSWORD=board\n"), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "sbom.json"), []byte(sbom), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "Containerfile.linux"), []byte("FROM alpine\n"), 0o644)

	d, err := deriveManifest([]byte(compose), []byte(cfg), appDir, "board", nil)
	if err != nil {
		t.Fatalf("derive image with sidecar: %v", err)
	}
	e := catalogEntryFor(d, "board")
	if e.Class != "service" {
		t.Fatalf("class = %q, want service", e.Class)
	}
	if e.Image != "ghcr.io/daemonless/board" {
		t.Errorf("image = %q, want ghcr.io/daemonless/board (not first-listed postgres)", e.Image)
	}
	if e.Version != "2.4.0" {
		t.Errorf("version = %q, want 2.4.0", e.Version)
	}
	if len(e.Variants) != 2 || e.Variants[0].ID != "latest" || e.Variants[0].Image != "ghcr.io/daemonless/board:latest" || e.Variants[0].Version != "2.4.0" || !e.Variants[0].Default || e.Variants[1].ID != "pkg" || e.Variants[1].Version != "2.3.1" {
		t.Errorf("variants = %+v, want [latest@2.4.0 (default), pkg@2.3.1]", e.Variants)
	}
	if strings.Join(e.OS, ",") != "freebsd,linux" {
		t.Errorf("os = %v, want [freebsd linux]", e.OS)
	}
	for _, v := range d.xf.Variables {
		if v.Name == "BOARD_TAG" {
			t.Errorf("BOARD_TAG should be replaced by top-level variants, still present: %+v", v)
		}
	}
	for _, want := range []string{
		"image: ghcr.io/daemonless/board:latest",
		"image: ghcr.io/daemonless/postgres:18",
		"class: service",
		"variants:",
		"name_env:",
		"only_for_archs:",
	} {
		if !strings.Contains(d.manifestYAML, want) {
			t.Errorf("manifest missing %q:\n%s", want, d.manifestYAML)
		}
	}
	for _, unwanted := range []string{"BOARD_TAG", "2.4.0", "2.3.1"} {
		if strings.Contains(d.manifestYAML, unwanted) {
			t.Errorf("manifest should not contain %q:\n%s", unwanted, d.manifestYAML)
		}
	}

	// A pure multi-repo stack (`type: stack`) stays `class: stack` with no
	// top-level variants and keeps its per-component image_tag variables.
	stackDir := filepath.Join(repos, "suite")
	_ = os.MkdirAll(stackDir, 0o755)
	stackCompose := `name: suite
x-daemonless:
  title: Suite
  type: stack
services:
  server:
    image: ghcr.io/daemonless/suite-server:${SUITE_TAG:-latest}
  db:
    image: ghcr.io/daemonless/postgres:18
`
	_ = os.WriteFile(filepath.Join(stackDir, "compose.yaml"), []byte(stackCompose), 0o644)
	_ = os.WriteFile(filepath.Join(stackDir, "example.env"), []byte(""), 0o644)
	sd, err := deriveManifest([]byte(stackCompose), nil, stackDir, "suite", nil)
	if err != nil {
		t.Fatalf("derive stack: %v", err)
	}
	se := catalogEntryFor(sd, "suite")
	if se.Class != "stack" || len(se.Variants) != 0 {
		t.Errorf("type: stack entry = (class=%q, variants=%+v), want stack with 0 variants", se.Class, se.Variants)
	}
	hasTagVar := false
	for _, v := range sd.xf.Variables {
		if v.Name == "SUITE_TAG" && v.Type == "image_tag" {
			hasTagVar = true
		}
	}
	if !hasTagVar {
		t.Errorf("type: stack lost SUITE_TAG image_tag variable: %+v", sd.xf.Variables)
	}
}

func TestDeriveRequires(t *testing.T) {
	// Single-service app with x-daemonless.requires carries normalized
	// requirements into both x-fjord.requires and catalog.json.
	appDir := t.TempDir()
	appCompose := `name: hybrid
x-daemonless:
  title: Hybrid App
  requires:
    - " linuxulator "
    - ""
    - linuxulator
services:
  hybrid:
    image: ghcr.io/daemonless/hybrid:latest
`
	d, err := deriveManifest([]byte(appCompose), nil, appDir, "hybrid", nil)
	if err != nil {
		t.Fatalf("derive app: %v", err)
	}
	if strings.Join(d.xf.Requires, ",") != "linuxulator" {
		t.Fatalf("x-fjord.requires = %v, want [linuxulator]", d.xf.Requires)
	}
	if e := catalogEntryFor(d, "hybrid"); strings.Join(e.Requires, ",") != "linuxulator" {
		t.Fatalf("catalog entry requires = %v, want [linuxulator]", e.Requires)
	}

	// Stack with x-daemonless.requires carries it through identically.
	stackDir := t.TempDir()
	stackCompose := `name: hybrid-stack
x-daemonless:
  title: Hybrid Stack
  type: stack
  requires: [linuxulator]
services:
  app:
    image: ghcr.io/daemonless/hybrid:latest
  db:
    image: ghcr.io/daemonless/postgres:18
`
	_ = os.WriteFile(filepath.Join(stackDir, "compose.yaml"), []byte(stackCompose), 0o644)
	_ = os.WriteFile(filepath.Join(stackDir, "example.env"), []byte(""), 0o644)
	sd, err := deriveManifest([]byte(stackCompose), nil, stackDir, "hybrid-stack", nil)
	if err != nil {
		t.Fatalf("derive stack: %v", err)
	}
	if strings.Join(sd.xf.Requires, ",") != "linuxulator" {
		t.Fatalf("stack x-fjord.requires = %v, want [linuxulator]", sd.xf.Requires)
	}
	if se := catalogEntryFor(sd, "hybrid-stack"); strings.Join(se.Requires, ",") != "linuxulator" {
		t.Fatalf("stack catalog entry requires = %v, want [linuxulator]", se.Requires)
	}

	// Apps without requires omit the field (nil).
	plainCompose := `name: plain
x-daemonless:
  title: Plain
services:
  plain:
    image: ghcr.io/daemonless/plain:latest
`
	pd, err := deriveManifest([]byte(plainCompose), nil, t.TempDir(), "plain", nil)
	if err != nil {
		t.Fatalf("derive plain: %v", err)
	}
	if pd.xf.Requires != nil || catalogEntryFor(pd, "plain").Requires != nil {
		t.Fatalf("plain app unexpectedly set requires: xf=%v entry=%v", pd.xf.Requires, catalogEntryFor(pd, "plain").Requires)
	}
	if pd.xf.MinCatalogVersion != "" || catalogEntryFor(pd, "plain").MinCatalogVersion != "" {
		t.Fatalf("plain app unexpectedly set min_catalog_version: xf=%q entry=%q", pd.xf.MinCatalogVersion, catalogEntryFor(pd, "plain").MinCatalogVersion)
	}
	if d.xf.MinCatalogVersion != "0.2" || catalogEntryFor(d, "hybrid").MinCatalogVersion != "0.2" {
		t.Fatalf("requires app min_catalog_version: xf=%q entry=%q, want 0.2", d.xf.MinCatalogVersion, catalogEntryFor(d, "hybrid").MinCatalogVersion)
	}
	if sd.xf.MinCatalogVersion != "0.2" || catalogEntryFor(sd, "hybrid-stack").MinCatalogVersion != "0.2" {
		t.Fatalf("requires stack min_catalog_version: xf=%q entry=%q, want 0.2", sd.xf.MinCatalogVersion, catalogEntryFor(sd, "hybrid-stack").MinCatalogVersion)
	}

	// Explicit x-daemonless.fjord.min_catalog_version raises the floor and
	// never lowers an auto-derived requirement.
	explicitCompose := `name: future
x-daemonless:
  title: Future App
  requires: [linuxulator]
  fjord:
    min_catalog_version: "0.3"
services:
  future:
    image: ghcr.io/daemonless/future:latest
`
	fd, err := deriveManifest([]byte(explicitCompose), nil, t.TempDir(), "future", nil)
	if err != nil {
		t.Fatalf("derive future: %v", err)
	}
	if fd.xf.MinCatalogVersion != "0.3" || catalogEntryFor(fd, "future").MinCatalogVersion != "0.3" {
		t.Fatalf("explicit min_catalog_version: xf=%q entry=%q, want 0.3", fd.xf.MinCatalogVersion, catalogEntryFor(fd, "future").MinCatalogVersion)
	}

	lowerCompose := `name: lower
x-daemonless:
  title: Lower Floor
  requires: [linuxulator]
  fjord:
    min_catalog_version: "0.1"
services:
  lower:
    image: ghcr.io/daemonless/lower:latest
`
	ld, err := deriveManifest([]byte(lowerCompose), nil, t.TempDir(), "lower", nil)
	if err != nil {
		t.Fatalf("derive lower: %v", err)
	}
	if ld.xf.MinCatalogVersion != "0.2" || catalogEntryFor(ld, "lower").MinCatalogVersion != "0.2" {
		t.Fatalf("lower explicit min_catalog_version should keep 0.2: xf=%q entry=%q", ld.xf.MinCatalogVersion, catalogEntryFor(ld, "lower").MinCatalogVersion)
	}
}

func TestDeriveCarriesFjordNotesOnly(t *testing.T) {
	repos := t.TempDir()

	// README-oriented x-daemonless.notes must not leak into x-fjord.info.notes.
	readmeOnlyDir := filepath.Join(repos, "caddy")
	_ = os.MkdirAll(readmeOnlyDir, 0o755)
	readmeOnlyCompose := `x-daemonless:
  title: Caddy
  description: Web server
  notes: |
    ## Containerfile builder

    FROM ghcr.io/daemonless/caddy:builder AS builder
services:
  caddy:
    image: ghcr.io/daemonless/caddy:latest
    ports:
      - 80:80
`
	_ = os.WriteFile(filepath.Join(readmeOnlyDir, "compose.yaml"), []byte(readmeOnlyCompose), 0o644)
	rd, err := deriveManifest([]byte(readmeOnlyCompose), nil, readmeOnlyDir, "caddy", nil)
	if err != nil {
		t.Fatalf("derive readme-only app: %v", err)
	}
	if rd.xf.Info.Notes != "" {
		t.Fatalf("x-daemonless.notes leaked into info.notes: %q", rd.xf.Info.Notes)
	}

	// Opt-in x-daemonless.fjord.notes carries through for single-image apps.
	appDir := filepath.Join(repos, "element-web")
	_ = os.MkdirAll(appDir, 0o755)
	appCompose := `x-daemonless:
  title: Element Web
  description: Matrix web client
  fjord:
    notes: |
      ## Networking

      Use host networking when running over localhost without TLS.
services:
  element-web:
    image: ghcr.io/daemonless/element-web:latest
    ports:
      - 8080:80
`
	_ = os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte(appCompose), 0o644)
	ad, err := deriveManifest([]byte(appCompose), nil, appDir, "element-web", nil)
	if err != nil {
		t.Fatalf("derive single-image app: %v", err)
	}
	wantApp := "## Networking\n\nUse host networking when running over localhost without TLS."
	if ad.xf.Info.Notes != wantApp {
		t.Fatalf("single-image info.notes = %q, want %q", ad.xf.Info.Notes, wantApp)
	}
	if !strings.Contains(ad.manifestYAML, "notes:") {
		t.Fatalf("manifest YAML missing info.notes:\n%s", ad.manifestYAML)
	}

	// Opt-in x-daemonless.fjord.notes also carries through for stacks.
	stackDir := filepath.Join(repos, "suite")
	_ = os.MkdirAll(stackDir, 0o755)
	stackCompose := `x-daemonless:
  title: Suite
  type: stack
  fjord:
    notes: |
      First start runs migrations.
services:
  app:
    image: ghcr.io/daemonless/suite:latest
  db:
    image: ghcr.io/daemonless/postgres:18
`
	_ = os.WriteFile(filepath.Join(stackDir, "compose.yaml"), []byte(stackCompose), 0o644)
	_ = os.WriteFile(filepath.Join(stackDir, "example.env"), []byte(""), 0o644)
	sd, err := deriveManifest([]byte(stackCompose), nil, stackDir, "suite", nil)
	if err != nil {
		t.Fatalf("derive stack: %v", err)
	}
	if sd.xf.Info.Notes != "First start runs migrations." {
		t.Fatalf("stack info.notes = %q, want %q", sd.xf.Info.Notes, "First start runs migrations.")
	}
}

func TestStackWebPortPrefersPublishedPort(t *testing.T) {
	cases := []struct {
		name    string
		citYAML string
		compose string
		want    string
	}{
		{
			name:    "literal port overrides cit.port (netbox)",
			citYAML: "cit:\n  mode: screenshot\n  port: 18080\n",
			compose: `x-daemonless:
  title: NetBox
  networking:
    netbox: default
    "*": private
services:
  db:
    image: ghcr.io/daemonless/postgres:18
    ports: ["5432:5432"]
  netbox:
    image: ghcr.io/daemonless/netbox:latest
    ports: ["8080:8080"]
`,
			want: "8080",
		},
		{
			name:    "published port sets web_port even when cit.mode is port (onlyoffice)",
			citYAML: "cit:\n  mode: port\n  port: 80\n",
			compose: `x-daemonless:
  title: OnlyOffice
  networking:
    onlyoffice: default
    "*": private
services:
  onlyoffice:
    image: ghcr.io/daemonless/onlyoffice:pkg
    ports: ["8080:8080"]
  db:
    image: ghcr.io/daemonless/postgres:latest
`,
			want: "8080",
		},
		{
			name:    "variable host port normalizes to ${VAR} (weavestream)",
			citYAML: "cit:\n  mode: health\n  port: 3000\n",
			compose: `x-daemonless:
  title: WeaveStream
  type: stack
  networking:
    web: default
    "*": private
services:
  web:
    image: ghcr.io/daemonless/weavestream-web:latest
    ports: ["${WEB_HOST_PORT:-3000}:3000"]
  db:
    image: ghcr.io/daemonless/postgres:18
`,
			want: "${WEB_HOST_PORT}",
		},
		{
			name:    "long-form port mapping (outline)",
			citYAML: "cit:\n  mode: health\n  port: 3000\n",
			compose: `x-daemonless:
  title: Outline
  networking:
    outline: default
    "*": private
services:
  outline:
    image: ghcr.io/daemonless/outline:latest
    ports:
      - target: 3000
        published: "${WEB_HOST_PORT:-3000}"
  db:
    image: ghcr.io/daemonless/postgres:18
`,
			want: "${WEB_HOST_PORT}",
		},
		{
			name:    "host-net stack with no ports falls back to cit.port (immich)",
			citYAML: "cit:\n  mode: screenshot\n  port: 2283\n",
			compose: `x-daemonless:
  title: Immich
  type: stack
  networking:
    immich-server: default
    "*": private
services:
  immich-server:
    image: ghcr.io/daemonless/immich-server:latest
    network_mode: host
  db:
    image: ghcr.io/daemonless/postgres:18
    network_mode: host
`,
			want: "2283",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "app")
			_ = os.MkdirAll(filepath.Join(dir, ".daemonless"), 0o755)
			_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(tc.compose), 0o644)
			_ = os.WriteFile(filepath.Join(dir, "example.env"), []byte(""), 0o644)
			_ = os.WriteFile(filepath.Join(dir, ".daemonless", "config.yaml"), []byte(tc.citYAML), 0o644)
			d, err := deriveManifest([]byte(tc.compose), []byte(tc.citYAML), dir, "app", nil)
			if err != nil {
				t.Fatalf("deriveManifest: %v", err)
			}
			if d.xf.Info.WebPort != tc.want {
				t.Errorf("info.web_port = %q, want %q", d.xf.Info.WebPort, tc.want)
			}
		})
	}
}

func TestDeriveHardwareGPU(t *testing.T) {
	compose := `name: birdnet-go
x-daemonless:
  title: BirdNET-Go
  hardware:
    gpu:
      api: [openvino, opencl, openvino]
      vendors: [Intel, intel]
      reason: "  Hardware-accelerated OpenVINO inference  "
      hint: "Enable OpenVINO GPU in Settings."
      env:
        BIRDNET_OPENVINO_GPU: "true"
      services: [birdnet-go]
services:
  birdnet-go:
    image: ghcr.io/daemonless/birdnet-go:latest
    ports:
      - 8080:8080
`
	d, err := deriveManifest([]byte(compose), nil, t.TempDir(), "birdnet-go", nil)
	if err != nil {
		t.Fatalf("derive birdnet-go: %v", err)
	}
	if d.xf.Hardware == nil || d.xf.Hardware.GPU == nil {
		t.Fatalf("expected x-fjord.hardware.gpu to be carried through")
	}
	g := d.xf.Hardware.GPU
	if g.Mode != "optional" {
		t.Fatalf("mode = %q, want optional", g.Mode)
	}
	if strings.Join(g.API, ",") != "openvino,opencl" {
		t.Fatalf("api = %v, want [openvino opencl]", g.API)
	}
	if strings.Join(g.Vendors, ",") != "intel" {
		t.Fatalf("vendors = %v, want [intel]", g.Vendors)
	}
	if g.Reason != "Hardware-accelerated OpenVINO inference" {
		t.Fatalf("reason = %q", g.Reason)
	}
	if g.Env["BIRDNET_OPENVINO_GPU"] != "true" {
		t.Fatalf("env = %v", g.Env)
	}
	if strings.Join(g.Services, ",") != "birdnet-go" {
		t.Fatalf("services = %v", g.Services)
	}
	if d.xf.MinCatalogVersion != "" || catalogEntryFor(d, "birdnet-go").MinCatalogVersion != "" {
		t.Fatalf("optional GPU app unexpectedly bumped min_catalog_version: xf=%q entry=%q", d.xf.MinCatalogVersion, catalogEntryFor(d, "birdnet-go").MinCatalogVersion)
	}
	if strings.Contains(d.manifestYAML, "min_catalog_version") {
		t.Fatalf("optional GPU manifest YAML should omit min_catalog_version:\n%s", d.manifestYAML)
	}

	reqCompose := `name: gpu-app
x-daemonless:
  title: GPU App
  hardware:
    gpu:
      mode: required
      env:
        _VALID_1: "yes"
services:
  gpu-app:
    image: ghcr.io/daemonless/gpu-app:latest
`
	rd, err := deriveManifest([]byte(reqCompose), nil, t.TempDir(), "gpu-app", nil)
	if err != nil {
		t.Fatalf("derive gpu-app: %v", err)
	}
	if rd.xf.MinCatalogVersion != "0.2" || catalogEntryFor(rd, "gpu-app").MinCatalogVersion != "0.2" {
		t.Fatalf("required GPU app min_catalog_version: xf=%q entry=%q, want 0.2", rd.xf.MinCatalogVersion, catalogEntryFor(rd, "gpu-app").MinCatalogVersion)
	}

	reqLowerCompose := `name: gpu-app-lower
x-daemonless:
  title: GPU App Lower
  fjord:
    min_catalog_version: "0.1"
  hardware:
    gpu:
      mode: required
services:
  gpu-app-lower:
    image: ghcr.io/daemonless/gpu-app-lower:latest
`
	rld, err := deriveManifest([]byte(reqLowerCompose), nil, t.TempDir(), "gpu-app-lower", nil)
	if err != nil {
		t.Fatalf("derive gpu-app-lower: %v", err)
	}
	if rld.xf.MinCatalogVersion != "0.2" || catalogEntryFor(rld, "gpu-app-lower").MinCatalogVersion != "0.2" {
		t.Fatalf("required GPU with explicit 0.1 min_catalog_version: xf=%q entry=%q, want 0.2", rld.xf.MinCatalogVersion, catalogEntryFor(rld, "gpu-app-lower").MinCatalogVersion)
	}

	reqHigherCompose := `name: gpu-app-higher
x-daemonless:
  title: GPU App Higher
  fjord:
    min_catalog_version: "0.3"
  hardware:
    gpu:
      mode: required
services:
  gpu-app-higher:
    image: ghcr.io/daemonless/gpu-app-higher:latest
`
	rhd, err := deriveManifest([]byte(reqHigherCompose), nil, t.TempDir(), "gpu-app-higher", nil)
	if err != nil {
		t.Fatalf("derive gpu-app-higher: %v", err)
	}
	if rhd.xf.MinCatalogVersion != "0.3" || catalogEntryFor(rhd, "gpu-app-higher").MinCatalogVersion != "0.3" {
		t.Fatalf("required GPU with explicit 0.3 min_catalog_version: xf=%q entry=%q, want 0.3", rhd.xf.MinCatalogVersion, catalogEntryFor(rhd, "gpu-app-higher").MinCatalogVersion)
	}

	stackCompose := `name: gpu-stack
x-daemonless:
  type: stack
  title: GPU Stack
  hardware:
    gpu:
      mode: required
      vendors: [AMD, amd]
services:
  app:
    image: ghcr.io/daemonless/app:latest
`
	sd, err := deriveManifest([]byte(stackCompose), nil, t.TempDir(), "gpu-stack", nil)
	if err != nil {
		t.Fatalf("derive gpu-stack: %v", err)
	}
	if sd.xf.Hardware == nil || sd.xf.Hardware.GPU == nil || sd.xf.Hardware.GPU.Mode != "required" {
		t.Fatalf("stack hardware.gpu = %+v, want mode=required", sd.xf.Hardware)
	}
	if strings.Join(sd.xf.Hardware.GPU.Vendors, ",") != "amd" {
		t.Fatalf("stack vendors = %v, want [amd]", sd.xf.Hardware.GPU.Vendors)
	}
	if sd.xf.MinCatalogVersion != "0.2" || catalogEntryFor(sd, "gpu-stack").MinCatalogVersion != "0.2" {
		t.Fatalf("required GPU stack min_catalog_version: xf=%q entry=%q, want 0.2", sd.xf.MinCatalogVersion, catalogEntryFor(sd, "gpu-stack").MinCatalogVersion)
	}

	optStackCompose := `name: gpu-opt-stack
x-daemonless:
  type: stack
  title: GPU Optional Stack
  hardware:
    gpu:
      mode: optional
services:
  app:
    image: ghcr.io/daemonless/app:latest
`
	osd, err := deriveManifest([]byte(optStackCompose), nil, t.TempDir(), "gpu-opt-stack", nil)
	if err != nil {
		t.Fatalf("derive gpu-opt-stack: %v", err)
	}
	if osd.xf.MinCatalogVersion != "" || catalogEntryFor(osd, "gpu-opt-stack").MinCatalogVersion != "" {
		t.Fatalf("optional GPU stack unexpectedly bumped min_catalog_version: xf=%q entry=%q", osd.xf.MinCatalogVersion, catalogEntryFor(osd, "gpu-opt-stack").MinCatalogVersion)
	}

	plainCompose := `name: plain
x-daemonless:
  title: Plain
services:
  plain:
    image: ghcr.io/daemonless/plain:latest
`
	pd, err := deriveManifest([]byte(plainCompose), nil, t.TempDir(), "plain", nil)
	if err != nil {
		t.Fatalf("derive plain: %v", err)
	}
	if pd.xf.Hardware != nil {
		t.Fatalf("plain app unexpectedly set hardware: %+v", pd.xf.Hardware)
	}
	if pd.xf.MinCatalogVersion != "" || catalogEntryFor(pd, "plain").MinCatalogVersion != "" {
		t.Fatalf("plain app unexpectedly set min_catalog_version: xf=%q entry=%q", pd.xf.MinCatalogVersion, catalogEntryFor(pd, "plain").MinCatalogVersion)
	}
}

func TestDeriveHardwareGPUValidationErrors(t *testing.T) {
	cases := []struct {
		name    string
		compose string
		wantErr string
	}{
		{
			name: "invalid gpu mode on single service",
			compose: `name: bad-mode
x-daemonless:
  title: Bad Mode
  hardware:
    gpu:
      mode: mandatory
services:
  bad-mode:
    image: ghcr.io/daemonless/bad-mode:latest
`,
			wantErr: "hardware.gpu.mode",
		},
		{
			name: "invalid gpu mode on stack",
			compose: `name: bad-mode-stack
x-daemonless:
  type: stack
  title: Bad Mode Stack
  hardware:
    gpu:
      mode: always
services:
  app:
    image: ghcr.io/daemonless/app:latest
`,
			wantErr: "hardware.gpu.mode",
		},
		{
			name: "invalid gpu env name starting with digit",
			compose: `name: bad-env-digit
x-daemonless:
  title: Bad Env
  hardware:
    gpu:
      mode: optional
      env:
        123BAD: "1"
services:
  bad-env-digit:
    image: ghcr.io/daemonless/bad-env-digit:latest
`,
			wantErr: "hardware.gpu.env",
		},
		{
			name: "invalid gpu env name with hyphen on stack",
			compose: `name: bad-env-hyphen
x-daemonless:
  type: stack
  title: Bad Env Stack
  hardware:
    gpu:
      mode: required
      env:
        GPU-ENABLE: "true"
services:
  app:
    image: ghcr.io/daemonless/app:latest
`,
			wantErr: "hardware.gpu.env",
		},
		{
			name: "empty gpu env name",
			compose: `name: bad-env-empty
x-daemonless:
  title: Bad Env Empty
  hardware:
    gpu:
      env:
        "": "true"
services:
  bad-env-empty:
    image: ghcr.io/daemonless/bad-env-empty:latest
`,
			wantErr: "hardware.gpu.env",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := deriveManifest([]byte(tc.compose), nil, t.TempDir(), "test-app", nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("deriveManifest err = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestSBOMVersionsExactVariantLookup(t *testing.T) {
	repos := t.TempDir()
	appDir := filepath.Join(repos, "sample")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sbom := `{
  "tags": {
    "latest": {"app_version": "5.1.0"},
    "latest-amd64": {"app_version": "5.0.0-old"},
    "develop": {"app_version": "5.2.0-dev"},
    "nightly": {"app_version": "5.3.0-nightly"},
    "15-latest": "15.2",
    "3.4-lua-pkg-latest": {"app_version": "3.4.1"},
    "pkg-hpn-amd64": {"app_version": "9.9p1"},
    "beta-amd64": {"app_version": "6.0.0-beta1"},
    "arm-only-arm64": {"app_version": "1.0.0"},
    "broken": {"app_version": "unknown"}
  }
}`
	if err := os.WriteFile(filepath.Join(appDir, "sbom.json"), []byte(sbom), 0o644); err != nil {
		t.Fatal(err)
	}
	vers := loadSbomVersions(repos, []string{"sample"})
	av := vers["sample"]
	if av == nil {
		t.Fatal("expected sbom versions for sample")
	}
	wants := map[string]string{
		"latest":             "5.1.0",
		"develop":            "5.2.0-dev",
		"nightly":            "5.3.0-nightly",
		"15-latest":          "15.2",
		"3.4-lua-pkg-latest": "3.4.1",
		"pkg-hpn":            "9.9p1",
		"beta":               "6.0.0-beta1",
		"arm-only":           "",
		"broken":             "",
	}
	for tag, want := range wants {
		if got := av.forVariant(tag); got != want {
			t.Errorf("forVariant(%q) = %q, want %q", tag, got, want)
		}
	}
}

func TestPhase0Hygiene(t *testing.T) {
	// Single-service app: canonicalCategory + own_origin passthrough.
	compose := `name: net-tool
x-daemonless:
  title: Net Tool
  category: Networking
  own_origin: true
  deprecated: "false"
services:
  net-tool:
    image: ghcr.io/daemonless/net-tool:latest
`
	d, err := deriveManifest([]byte(compose), nil, t.TempDir(), "net-tool", nil)
	if err != nil {
		t.Fatalf("derive net-tool: %v", err)
	}
	if d.xf.Info.Category != "Network" {
		t.Errorf("category = %q, want Network", d.xf.Info.Category)
	}
	if !d.xf.Info.OwnOrigin {
		t.Errorf("expected own_origin=true on single-service manifest")
	}

	// Deprecated apps (bool or string reason) are skipped for both single-service and stack.
	for _, dep := range []string{"true", `"replaced by successor"`} {
		c := "name: old\nx-daemonless:\n  title: Old\n  deprecated: " + dep + "\nservices:\n  old:\n    image: ghcr.io/daemonless/old:latest\n"
		if _, err := deriveManifest([]byte(c), nil, t.TempDir(), "old", nil); err == nil || !strings.Contains(err.Error(), "deprecated") {
			t.Errorf("deprecated=%s: err = %v, want deprecated error", dep, err)
		}
	}

	// Pure stack: canonicalCategory, own_origin, and build.architectures -> only_for_archs.
	stackDir := t.TempDir()
	stackCompose := `name: media-stack
x-daemonless:
  type: stack
  title: Media Stack
  category: Media & Photos
  own_origin: true
services:
  app:
    image: ghcr.io/example/app:latest
  db:
    image: ghcr.io/daemonless/postgres:latest
`
	stackCfg := `build:
  architectures:
    - amd64
`
	sd, err := deriveManifest([]byte(stackCompose), []byte(stackCfg), stackDir, "media-stack", nil)
	if err != nil {
		t.Fatalf("derive media-stack: %v", err)
	}
	if sd.xf.Info.Category != "Photos & Media" {
		t.Errorf("stack category = %q, want Photos & Media", sd.xf.Info.Category)
	}
	if !sd.xf.Info.OwnOrigin {
		t.Errorf("expected own_origin=true on stack manifest")
	}
	if len(sd.xf.Info.OnlyForArchs) != 1 || sd.xf.Info.OnlyForArchs[0] != "amd64" {
		t.Errorf("stack only_for_archs = %v, want [amd64]", sd.xf.Info.OnlyForArchs)
	}
}
