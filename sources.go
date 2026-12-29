package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config is the builder's single knob (sources.yaml): catalog branding plus the
// sources to derive. An absent file falls back to defaultConfig() (the
// daemonless catalog), so the tool still works with zero config.
type Config struct {
	Catalog CatalogMeta `yaml:"catalog"`
	Sources []Source    `yaml:"sources"`
}

// CatalogMeta is the per-catalog branding emitted into catalog.json -- what was
// previously hardcoded in main().
type CatalogMeta struct {
	Name       string `yaml:"name"`
	Maintainer string `yaml:"maintainer"`
	Icon       string `yaml:"icon"`
}

// Source describes one place apps come from. `provider` selects how apps are
// discovered; `include`/`exclude` are regexps over app ids (empty = no filter).
type Source struct {
	Name     string      `yaml:"name"`
	Provider string      `yaml:"provider"` // local | daemonless-github
	Path     string      `yaml:"path"`     // local: subdir under --repos-dir to scan ("." = root)
	Org      string      `yaml:"org"`      // daemonless-github: the org to list + clone
	Include  string      `yaml:"include"`  // regexp; app id must match (empty = all)
	Exclude  string      `yaml:"exclude"`  // regexp; app id must NOT match (empty = none)
	Catalog  CatalogMeta `yaml:"catalog"`  // per-source branding; empty fields fall back to the top-level catalog:
	// FromContainerfile: a repo with no compose.yaml is derived from its
	// Containerfile (labels, EXPOSE, VOLUME) instead of skipped.
	FromContainerfile bool `yaml:"from_containerfile"`
	// Registry: explicit OCI registry/namespace prefix (for example
	// "ghcr.io/myorg" or "registry.example.com/team") used when deriving from
	// Containerfiles in non-GitHub or self-hosted repositories.
	Registry string `yaml:"registry"`
	// OS the source's images run on ("linux", "freebsd"), written into its
	// catalog.json so fjord offers them only where they run.
	OS []string `yaml:"os"`
	// API: linuxserver-api: the image list URL (default: linuxserver's).
	API string `yaml:"api"`
	// Tested: a JSON file {"app": "pass" | why not}, relative to sources.yaml;
	// when set, only the apps that passed an install test are published.
	Tested string `yaml:"tested"`
	// Bases: optional YAML file (or list of YAML files) listing base OCI image
	// repos for persistent jails/containers (emitted into catalog.json as bases[]).
	Bases BasesFiles `yaml:"bases"`
}

// BasesFiles accepts either a single YAML string (`bases: bases-freebsd.yaml`)
// or a YAML sequence (`bases: [bases-freebsd.yaml, bases-linux.yaml]`).
type BasesFiles []string

func (b *BasesFiles) UnmarshalYAML(unmarshal func(any) error) error {
	var single string
	if err := unmarshal(&single); err == nil {
		if strings.TrimSpace(single) != "" {
			*b = BasesFiles{strings.TrimSpace(single)}
		} else {
			*b = nil
		}
		return nil
	}
	var list []string
	if err := unmarshal(&list); err != nil {
		return err
	}
	var clean BasesFiles
	for _, s := range list {
		if s = strings.TrimSpace(s); s != "" {
			clean = append(clean, s)
		}
	}
	*b = clean
	return nil
}

// BaseEntry describes one base OCI image repo a catalog offers for creating
// persistent jails or containers. Versions/tags are queried live from the
// registry by consumers rather than hardcoded here.
type BaseEntry struct {
	ID            string   `yaml:"id" json:"id"`
	Name          string   `yaml:"name" json:"name"`
	Group         string   `yaml:"group,omitempty" json:"group,omitempty"`
	Repo          string   `yaml:"repo" json:"repo"`
	Description   string   `yaml:"description,omitempty" json:"description,omitempty"`
	Recommended   bool     `yaml:"recommended,omitempty" json:"recommended,omitempty"`
	DefaultTag    string   `yaml:"default_tag,omitempty" json:"default_tag,omitempty"`
	Tags          []string `yaml:"tags,omitempty" json:"tags,omitempty"`
	OS            []string `yaml:"os,omitempty" json:"os,omitempty"`
	Architectures []string `yaml:"architectures,omitempty" json:"architectures,omitempty"`
	Init          string   `yaml:"init,omitempty" json:"init,omitempty"`
	Shell         string   `yaml:"shell,omitempty" json:"shell,omitempty"`
	KeepAlive     bool     `yaml:"keep_alive,omitempty" json:"keep_alive,omitempty"`
}

type basesOnlyProvider struct{}

func (basesOnlyProvider) Discover() ([]AppRef, error)        { return nil, nil }
func (basesOnlyProvider) Derive(AppRef) (*DerivedApp, error) { return nil, nil }

// loadBases reads one or more bases.yaml files (`bases: [...]`) and validates
// each entry across the combined list.
func loadBases(paths ...string) ([]BaseEntry, error) {
	var all []BaseEntry
	seen := map[string]bool{}
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read bases %s: %w", path, err)
		}
		var doc struct {
			Bases []BaseEntry `yaml:"bases"`
		}
		if err := yaml.Unmarshal(b, &doc); err != nil {
			return nil, fmt.Errorf("parse bases %s: %w", path, err)
		}
		for i, e := range doc.Bases {
			if strings.TrimSpace(e.ID) == "" {
				return nil, fmt.Errorf("%s: bases[%d] missing id", path, i)
			}
			if strings.TrimSpace(e.Name) == "" {
				return nil, fmt.Errorf("%s: base %q missing name", path, e.ID)
			}
			if strings.TrimSpace(e.Repo) == "" {
				return nil, fmt.Errorf("%s: base %q missing repo", path, e.ID)
			}
			if seen[e.ID] {
				return nil, fmt.Errorf("%s: duplicate base id %q", path, e.ID)
			}
			seen[e.ID] = true
			all = append(all, e)
		}
	}
	return all, nil
}

// meta is the branding this source publishes: its own, backfilled from the
// top-level catalog block.
func (s Source) meta(top CatalogMeta) CatalogMeta {
	m := s.Catalog
	if m.Name == "" {
		m.Name = top.Name
	}
	if m.Maintainer == "" {
		m.Maintainer = top.Maintainer
	}
	if m.Icon == "" && s.Provider != "bases" {
		m.Icon = top.Icon
	}
	if m.Name == "" {
		m.Name = s.Name
	}
	return m
}

// defaultConfig is what an absent sources.yaml means: derive the local repo
// dir as one unbranded source. Nothing daemonless-specific lives here -- a
// catalog's branding is its own data.
func defaultConfig() Config {
	return Config{
		Catalog: CatalogMeta{Name: "Apps"},
		Sources: []Source{{Name: "local", Provider: "local", Path: "."}},
	}
}

// loadConfig reads sources.yaml. A missing file yields defaultConfig(); a
// present one must name at least one source.
func loadConfig(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return defaultConfig(), nil
		}
		return Config{}, err
	}
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return Config{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if len(c.Sources) == 0 {
		return Config{}, fmt.Errorf("%s: no sources defined", path)
	}
	seen := map[string]bool{}
	for i, s := range c.Sources {
		if s.Name == "" || strings.ContainsAny(s.Name, "/\\ ") {
			return Config{}, fmt.Errorf("%s: every source needs a name usable as a directory (got %q)", path, s.Name)
		}
		if seen[s.Name] {
			return Config{}, fmt.Errorf("%s: duplicate source name %q", path, s.Name)
		}
		seen[s.Name] = true
		// tested: and bases: are relative to the sources file, wherever the build runs.
		if s.Tested != "" && !filepath.IsAbs(s.Tested) {
			c.Sources[i].Tested = filepath.Join(filepath.Dir(path), s.Tested)
		}
		for j, bp := range s.Bases {
			if bp != "" && !filepath.IsAbs(bp) {
				c.Sources[i].Bases[j] = filepath.Join(filepath.Dir(path), bp)
			}
		}
	}
	return c, nil
}

// providerFor builds the Provider for one source. reposDir/versionsPath/appsCSV
// are runtime paths (flags) shared across sources. Unknown providers return an
// error the caller logs and skips.
func providerFor(src Source, reposDir, versionsPath, appsCSV string) (Provider, error) {
	inc, err := compileFilter(src.Include)
	if err != nil {
		return nil, fmt.Errorf("include: %w", err)
	}
	exc, err := compileFilter(src.Exclude)
	if err != nil {
		return nil, fmt.Errorf("exclude: %w", err)
	}
	var apps []string
	if appsCSV != "all" {
		apps = strings.Split(appsCSV, ",")
	}
	switch src.Provider {
	case "bases":
		if len(src.Bases) == 0 {
			return nil, fmt.Errorf("provider bases needs bases:")
		}
		return basesOnlyProvider{}, nil
	case "", "local":
		// A directory of app repos already on disk (a monorepo checkout, or
		// clones made by something else).
		scanDir := reposDir
		if src.Path != "" && src.Path != "." {
			scanDir = filepath.Join(reposDir, src.Path)
		}
		return &daemonlessProvider{reposDir: scanDir, apps: apps, versionsPath: versionsPath, include: inc, exclude: exc, fromContainerfile: src.FromContainerfile, registry: src.Registry}, nil
	case "daemonless-github":
		if src.Org == "" {
			return nil, fmt.Errorf("provider daemonless-github needs org:")
		}
		// Clones land in <repos-dir>/<org>/ so two org sources can't collide.
		inner := &daemonlessProvider{reposDir: filepath.Join(reposDir, src.Org), versionsPath: versionsPath, fromContainerfile: src.FromContainerfile, registry: src.Registry}
		return &githubProvider{org: src.Org, include: inc, exclude: exc, apps: apps, inner: inner}, nil
	case "linuxserver-api":
		p := &linuxserverProvider{apiURL: firstNonEmpty(src.API, "https://api.linuxserver.io/api/v1/images"),
			rawURL: "https://raw.githubusercontent.com/linuxserver", cacheDir: filepath.Join(reposDir, "linuxserver"),
			include: inc, exclude: exc, apps: apps}
		if src.Tested != "" {
			b, err := os.ReadFile(src.Tested)
			if err != nil {
				return nil, fmt.Errorf("tested: %w", err)
			}
			if err := json.Unmarshal(b, &p.tested); err != nil {
				return nil, fmt.Errorf("tested %s: %w", src.Tested, err)
			}
		}
		return p, nil
	default:
		return nil, fmt.Errorf("unknown provider %q", src.Provider)
	}
}

// compileFilter compiles a regexp, treating "" as nil (no filter).
func compileFilter(pat string) (*regexp.Regexp, error) {
	if pat == "" {
		return nil, nil
	}
	return regexp.Compile(pat)
}
