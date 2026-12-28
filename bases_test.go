package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLoadBasesValid(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bases.yaml")
	content := `bases:
  - id: base-rcd
    name: base-rcd
    group: Daemonless
    repo: ghcr.io/daemonless/base-rcd
    description: FreeBSD base with rcd(8) service supervision.
    default_tag: "15"
    os: [freebsd]
  - id: freebsd-runtime
    name: freebsd-runtime
    group: FreeBSD Official
    repo: ghcr.io/freebsd/freebsd-runtime
    description: Official FreeBSD userland with pkg.
    os: [freebsd]
    keep_alive: true
  - id: rockylinux
    name: Rocky Linux
    group: Linux
    repo: docker.io/library/rockylinux
    description: Official Rocky Linux base with dnf.
    os: [linux]
    keep_alive: true
`
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	bases, err := loadBases(p)
	if err != nil {
		t.Fatalf("loadBases: %v", err)
	}
	if len(bases) != 3 {
		t.Fatalf("got %d bases, want 3", len(bases))
	}
	if bases[0].ID != "base-rcd" || bases[0].DefaultTag != "15" || bases[0].KeepAlive {
		t.Errorf("unexpected bases[0]: %+v", bases[0])
	}
	if bases[1].ID != "freebsd-runtime" || !bases[1].KeepAlive {
		t.Errorf("unexpected bases[1]: %+v", bases[1])
	}
	if bases[2].ID != "rockylinux" || bases[2].Repo != "docker.io/library/rockylinux" {
		t.Errorf("unexpected bases[2]: %+v", bases[2])
	}
}

func TestLoadBasesValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{"missing id", "bases:\n  - name: X\n    repo: r\n", "missing id"},
		{"missing name", "bases:\n  - id: x\n    repo: r\n", "missing name"},
		{"missing repo", "bases:\n  - id: x\n    name: X\n", "missing repo"},
		{"duplicate id", "bases:\n  - id: x\n    name: X\n    repo: r\n  - id: x\n    name: Y\n    repo: r2\n", "duplicate base id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "bases.yaml")
			if err := os.WriteFile(p, []byte(tc.yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := loadBases(p)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestCatalogJSONOmitsEmptyBases(t *testing.T) {
	cat := catalogFile{CatalogName: "Test", FjordVersion: "0.1"}
	b, err := json.Marshal(cat)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"bases"`) {
		t.Fatalf("expected bases to be omitted when empty: %s", b)
	}

	cat.Bases = []BaseEntry{{ID: "debian", Name: "Debian", Group: "Linux", Repo: "docker.io/library/debian", OS: []string{"linux"}, KeepAlive: true}}
	b, err = json.Marshal(cat)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"bases":[`) {
		t.Fatalf("expected bases array in JSON: %s", b)
	}
}

func TestBasesListInSourcesYAML(t *testing.T) {
	dir := t.TempDir()
	b1 := filepath.Join(dir, "bases-freebsd.yaml")
	b2 := filepath.Join(dir, "bases-linux.yaml")
	os.WriteFile(b1, []byte("bases:\n  - id: base-rcd\n    name: base-rcd\n    repo: ghcr.io/daemonless/base-rcd\n    os: [freebsd]\n"), 0o644)
	os.WriteFile(b2, []byte("bases:\n  - id: debian\n    name: Debian\n    repo: docker.io/library/debian\n    os: [linux]\n"), 0o644)
	srcPath := filepath.Join(dir, "sources.yaml")
	os.WriteFile(srcPath, []byte("sources:\n  - name: daemonless\n    provider: local\n    bases: [bases-freebsd.yaml, bases-linux.yaml]\n"), 0o644)

	cfg, err := loadConfig(srcPath)
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if len(cfg.Sources[0].Bases) != 2 || cfg.Sources[0].Bases[0] != b1 || cfg.Sources[0].Bases[1] != b2 {
		t.Fatalf("unexpected Bases paths: %+v", cfg.Sources[0].Bases)
	}
	bases, err := loadBases(cfg.Sources[0].Bases...)
	if err != nil {
		t.Fatalf("loadBases: %v", err)
	}
	if len(bases) != 2 || bases[0].ID != "base-rcd" || bases[1].ID != "debian" {
		t.Fatalf("unexpected combined bases: %+v", bases)
	}
}

func TestBasesOnlyProviderResolvesCleanTags(t *testing.T) {
	orig := fetchBaseTagsFn
	fetchBaseTagsFn = func(_ context.Context, image string) ([]string, error) {
		if image == "docker.io/library/alpine" {
			return []string{"20261128", "3.25", "3.24", "3", "latest", "edge", "3.25.1-amd64"}, nil
		}
		return []string{"stable-slim", "13", "13-slim", "12", "12-slim", "latest", "20261201"}, nil
	}
	defer func() { fetchBaseTagsFn = orig }()

	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	basesPath := filepath.Join(dir, "bases-linux.yaml")
	os.WriteFile(basesPath, []byte(`bases:
  - id: alpine
    name: Alpine Linux
    repo: docker.io/library/alpine
    default_tag: "3"
    os: [linux]
    keep_alive: true
  - id: debian
    name: Debian
    repo: docker.io/library/debian
    default_tag: stable-slim
    os: [linux]
    keep_alive: true
`), 0o644)

	cfg := Config{
		Catalog: CatalogMeta{Name: "Linux Bases"},
		Sources: []Source{{
			Name:     "bases-linux",
			Provider: "bases",
			OS:       []string{"linux"},
			Bases:    BasesFiles{basesPath},
		}},
	}
	if err := runSources(cfg, out, dir, "", "all", "", buildOptions{Strict: true}); err != nil {
		t.Fatalf("runSources bases-only: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(out, "bases-linux", "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cat catalogFile
	if err := json.Unmarshal(raw, &cat); err != nil {
		t.Fatal(err)
	}
	if len(cat.Apps) != 0 || len(cat.Bases) != 2 {
		t.Fatalf("got %d apps, %d bases; want 0 apps, 2 bases", len(cat.Apps), len(cat.Bases))
	}
	if cat.Kind != "bases" {
		t.Fatalf("cat.Kind = %q, want %q", cat.Kind, "bases")
	}
	if want := []string{"3", "3.25", "3.24", "latest", "edge"}; !slices.Equal(cat.Bases[0].Tags, want) {
		t.Fatalf("alpine tags = %v, want %v", cat.Bases[0].Tags, want)
	}
	if cat.Bases[1].Tags[0] != "stable-slim" {
		t.Fatalf("debian first tag = %q, want stable-slim", cat.Bases[1].Tags[0])
	}
}

func TestRunSourcesCommaSeparatedFilter(t *testing.T) {
	orig := fetchBaseTagsFn
	fetchBaseTagsFn = func(_ context.Context, _ string) ([]string, error) {
		return []string{"latest"}, nil
	}
	defer func() { fetchBaseTagsFn = orig }()

	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	fbsdPath := filepath.Join(dir, "bases-freebsd.yaml")
	linuxPath := filepath.Join(dir, "bases-linux.yaml")
	os.WriteFile(fbsdPath, []byte("bases:\n  - id: base-rcd\n    name: Base RCD\n    repo: ghcr.io/daemonless/base-rcd\n    default_tag: latest\n"), 0o644)
	os.WriteFile(linuxPath, []byte("bases:\n  - id: alpine\n    name: Alpine\n    repo: docker.io/library/alpine\n    default_tag: \"3\"\n"), 0o644)

	// Seed an existing app catalog on disk to confirm it is kept untouched.
	os.MkdirAll(filepath.Join(out, "daemonless"), 0o755)
	seeded := []byte(`{"catalog_name":"daemonless","apps":[{"id":"radarr"}],"generated":"seeded"}`)
	os.WriteFile(filepath.Join(out, "daemonless", "catalog.json"), seeded, 0o644)

	cfg := Config{
		Catalog: CatalogMeta{Name: "Catalog"},
		Sources: []Source{
			{Name: "daemonless", Provider: "daemonless"},
			{Name: "bases-freebsd", Provider: "bases", Bases: BasesFiles{fbsdPath}},
			{Name: "bases-linux", Provider: "bases", Bases: BasesFiles{linuxPath}},
		},
	}
	if err := runSources(cfg, out, dir, "", "all", "bases-freebsd,bases-linux", buildOptions{Strict: true}); err != nil {
		t.Fatalf("runSources multi-source: %v", err)
	}
	keptRaw, err := os.ReadFile(filepath.Join(out, "daemonless", "catalog.json"))
	if err != nil || string(keptRaw) != string(seeded) {
		t.Fatalf("seeded daemonless catalog was not preserved: %s (err=%v)", keptRaw, err)
	}
	for _, s := range []string{"bases-freebsd", "bases-linux"} {
		if _, err := os.Stat(filepath.Join(out, s, "catalog.json")); err != nil {
			t.Fatalf("expected %s/catalog.json to be derived: %v", s, err)
		}
	}
	if err := runSources(cfg, out, dir, "", "all", "bases-freebsd,missing", buildOptions{Strict: true}); err == nil {
		t.Fatal("expected error for unknown source in comma-separated filter")
	}
}

func TestOfficialLibraryTagsPreservesUbuntuLTSAndSkipsUnreleasedDevNumbers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ubuntu":
			w.Write([]byte(strings.Join([]string{
				"Maintainers: Canonical",
				"Tags: 22.04, jammy-20261214.1, jammy",
				"Tags: 24.04, noble-20261214, noble",
				"Tags: 26.04, resolute-20261123, resolute, latest",
				"Tags: 26.10, stonking-20261117.1, stonking, rolling",
				"Tags: 27.04, tenacious-20261214.1, tenacious, devel",
			}, "\n")))
		case "/fedora":
			w.Write([]byte(strings.Join([]string{
				"Tags: 43",
				"Tags: 44",
				"Tags: 45, latest",
				"Tags: 46, rawhide",
			}, "\n")))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origURL := officialImagesBaseURL
	officialImagesBaseURL = srv.URL
	defer func() { officialImagesBaseURL = origURL }()

	ubuntuRaw, err := fetchBaseTags(context.Background(), "docker.io/library/ubuntu")
	if err != nil {
		t.Fatalf("fetchBaseTags ubuntu: %v", err)
	}
	ubuntuTags := FilterBaseTags(ubuntuRaw, "latest")
	wantUbuntu := []string{"latest", "26.10", "26.04", "24.04", "22.04", "rolling", "devel"}
	if !slices.Equal(ubuntuTags, wantUbuntu) {
		t.Fatalf("ubuntu tags = %v, want %v", ubuntuTags, wantUbuntu)
	}

	fedoraRaw, err := fetchBaseTags(context.Background(), "quay.io/fedora/fedora")
	if err != nil {
		t.Fatalf("fetchBaseTags fedora: %v", err)
	}
	fedoraTags := FilterBaseTags(fedoraRaw, "latest")
	wantFedora := []string{"latest", "45", "44", "43", "rawhide"}
	if !slices.Equal(fedoraTags, wantFedora) {
		t.Fatalf("fedora tags = %v, want %v", fedoraTags, wantFedora)
	}
}
