package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestFilterReposForClone(t *testing.T) {
	var probes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probes.Add(1)
		if r.Method != http.MethodHead {
			t.Errorf("expected HEAD, got %s", r.Method)
		}
		switch r.URL.Path {
		case "/daemonless/radarr/main/compose.yaml":
			w.WriteHeader(http.StatusOK)
		case "/daemonless/dbuild/main/compose.yaml":
			w.WriteHeader(http.StatusNotFound)
		case "/daemonless/flaky/main/compose.yaml":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			t.Errorf("unexpected probe path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	prev := rawGithubBase
	rawGithubBase = srv.URL
	defer func() { rawGithubBase = prev }()

	reposDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(reposDir, "cached", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	input := []orgRepo{
		{Name: "radarr", DefaultBranch: "main"},
		{Name: "dbuild", DefaultBranch: "main"},
		{Name: "flaky", DefaultBranch: "main"},
		{Name: "secret-app", Private: true, DefaultBranch: "main"},
		{Name: "cached", DefaultBranch: "main"},
		{Name: "nobranch", DefaultBranch: ""},
	}

	got := filterReposForClone("daemonless", input, reposDir, false)
	var names []string
	for _, r := range got {
		names = append(names, r.Name)
	}
	want := []string{"radarr", "flaky", "secret-app", "cached", "nobranch"}
	if len(names) != len(want) {
		t.Fatalf("got %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("got %v, want %v", names, want)
		}
	}
	if probes.Load() != 3 {
		t.Fatalf("expected 3 HEAD probes, got %d", probes.Load())
	}

	// fromContainerfile=true bypasses compose.yaml probing altogether.
	probes.Store(0)
	all := filterReposForClone("daemonless", input, reposDir, true)
	if len(all) != len(input) {
		t.Fatalf("fromContainerfile=true dropped repos: got %d, want %d", len(all), len(input))
	}
	if probes.Load() != 0 {
		t.Fatalf("expected 0 probes when fromContainerfile=true, got %d", probes.Load())
	}
}
