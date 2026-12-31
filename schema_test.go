package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateComposeYAML(t *testing.T) {
	valid := `
services:
  app:
    image: ghcr.io/example/app:${APP_TAG:-latest}
x-fjord:
  version: "0.1"
  info:
    id: example-app
    name: Example App
    description: Example service
    notes: Optional install notes
    category: Utilities
    class: service
    own_origin: true
  requires:
    - gpu
  hardware:
    gpu:
      mode: optional
      api: [vaapi, opengl]
      vendors: [intel, amd]
      future_ext_field: allowed-in-v1
  variables:
    - name: ADMIN_PASS
      type: secret
      format: password
      level: primary
    - name: PUBLIC_URL
      type: public_url
      needs: domain
      behind_proxy: "https://app.example.com"
  login:
    user: admin
    password: "${ADMIN_PASS}"
  min_catalog_version: "0.2"
`
	if err := validateComposeYAML([]byte(valid)); err != nil {
		t.Fatalf("expected valid compose manifest, got error: %v", err)
	}

	invalidFormat := `
x-fjord:
  version: "0.1"
  info:
    id: example-app
    name: Example App
    description: Example service
    category: Utilities
    class: service
  variables:
    - name: ADMIN_PASS
      type: secret
      format: bogus
`
	if err := validateComposeYAML([]byte(invalidFormat)); err == nil {
		t.Fatal("expected invalid variable format to fail validation")
	}

	missingInfo := `
services:
  app:
    image: ghcr.io/example/app:latest
`
	if err := validateComposeYAML([]byte(missingInfo)); err == nil {
		t.Fatal("expected manifest without x-fjord to fail validation")
	}
}

func TestValidateCatalogJSON(t *testing.T) {
	appsCatalog := `{
  "catalog_name": "Example Apps",
  "fjord_version": "0.1",
  "kind": "apps",
  "maintainer": "https://example.org",
  "os": ["freebsd"],
  "generated": "2026-12-28T12:00:00Z",
  "apps": [
    {
      "id": "example-app",
      "name": "Example App",
      "category": "Utilities",
      "class": "service",
      "icon": "icons/example-app.svg",
      "manifest_url": "manifests/example-app.yaml",
      "requires": ["linuxulator"],
      "min_catalog_version": "0.2",
      "variants": [
        { "id": "latest", "label": "Latest", "image": "ghcr.io/example/app:latest" }
      ]
    }
  ]
}`
	if err := validateCatalogJSON([]byte(appsCatalog)); err != nil {
		t.Fatalf("expected valid apps catalog, got error: %v", err)
	}

	basesCatalog := `{
  "catalog_name": "FreeBSD Bases",
  "fjord_version": "0.1",
  "kind": "bases",
  "maintainer": "https://example.org",
  "os": ["freebsd"],
  "generated": "2026-12-28T12:00:00Z",
  "apps": [],
  "bases": [
    {
      "id": "base-rcd",
      "name": "base-rcd",
      "group": "Daemonless",
      "repo": "ghcr.io/daemonless/base-rcd",
      "default_tag": "15",
      "tags": ["15", "15-latest"]
    }
  ]
}`
	if err := validateCatalogJSON([]byte(basesCatalog)); err != nil {
		t.Fatalf("expected valid bases catalog, got error: %v", err)
	}

	badKind := `{
  "catalog_name": "Broken",
  "fjord_version": "0.1",
  "kind": "invalid",
  "maintainer": "https://example.org",
  "generated": "2026-12-28T12:00:00Z",
  "apps": []
}`
	if err := validateCatalogJSON([]byte(badKind)); err == nil {
		t.Fatal("expected invalid kind to fail validation")
	}
}

func TestValidateSourcesAndDirectory(t *testing.T) {
	sources := `
catalog:
  name: "Test Catalog"
  maintainer: "https://example.org"
  icon: "icon.svg"
sources:
  - name: apps
    provider: daemonless-github
    org: example
    os: [freebsd]
  - name: bases-freebsd
    provider: bases
    os: [freebsd]
    bases: bases-freebsd.yaml
`
	if err := validateSourcesYAML([]byte(sources)); err != nil {
		t.Fatalf("expected valid sources.yaml, got error: %v", err)
	}

	badSources := `
sources:
  - name: broken
    provider: unknown-provider
`
	if err := validateSourcesYAML([]byte(badSources)); err == nil {
		t.Fatal("expected invalid provider in sources.yaml to fail")
	}

	directory := `{
  "version": "1",
  "catalogs": [
    {
      "id": "bases-linux",
      "name": "Linux Bases",
      "kind": "bases",
      "url": "https://catalog.example.org/v1/bases-linux",
      "os": ["linux"],
      "linuxCompat": true,
      "engines": ["podman", "appjail"]
    }
  ]
}`
	if err := validateDirectoryJSON([]byte(directory)); err != nil {
		t.Fatalf("expected valid catalogs.json, got error: %v", err)
	}
}

func TestValidateCatalogDirAndCLI(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "example")
	if err := os.MkdirAll(filepath.Join(srcDir, "manifests"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(srcDir, "icons"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `
services:
  app:
    image: ghcr.io/example/app:latest
x-fjord:
  version: "0.1"
  info:
    id: app
    name: App
    description: Test app
    category: Utilities
    class: service
`
	if err := os.WriteFile(filepath.Join(srcDir, "manifests", "app.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "icons", "app.svg"), []byte("<svg/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	catJSON := `{
  "catalog_name": "Example",
  "fjord_version": "0.1",
  "kind": "apps",
  "maintainer": "https://example.org",
  "generated": "2026-12-28T12:00:00Z",
  "apps": [
    {
      "id": "app",
      "name": "App",
      "category": "Utilities",
      "class": "service",
      "icon": "icons/app.svg",
      "manifest_url": "manifests/app.yaml",
      "variants": [
        { "id": "latest", "label": "Latest", "image": "ghcr.io/example/app:latest" }
      ]
    }
  ]
}`
	if err := os.WriteFile(filepath.Join(srcDir, "catalog.json"), []byte(catJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	if code := runValidateCLI([]string{dir}); code != 0 {
		t.Fatalf("expected validate CLI exit 0, got %d", code)
	}

	// Mismatched manifest_sha256 must fail directory validation.
	badHashJSON := `{
  "catalog_name": "Example",
  "fjord_version": "0.1",
  "kind": "apps",
  "maintainer": "https://example.org",
  "generated": "2026-12-28T12:00:00Z",
  "apps": [
    {
      "id": "app",
      "name": "App",
      "category": "Utilities",
      "class": "service",
      "icon": "icons/app.svg",
      "manifest_url": "manifests/app.yaml",
      "manifest_sha256": "0000000000000000000000000000000000000000000000000000000000000000",
      "variants": [
        { "id": "latest", "label": "Latest", "image": "ghcr.io/example/app:latest" }
      ]
    }
  ]
}`
	if err := os.WriteFile(filepath.Join(srcDir, "catalog.json"), []byte(badHashJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if errs := validateCatalogDir(srcDir); len(errs) == 0 {
		t.Fatal("expected mismatched manifest_sha256 to fail validateCatalogDir")
	}

	// Removing a referenced relative icon must fail directory validation.
	if err := os.WriteFile(filepath.Join(srcDir, "catalog.json"), []byte(catJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(srcDir, "icons", "app.svg")); err != nil {
		t.Fatal(err)
	}
	if errs := validateCatalogDir(srcDir); len(errs) == 0 {
		t.Fatal("expected missing relative icon to fail validateCatalogDir")
	}
}
