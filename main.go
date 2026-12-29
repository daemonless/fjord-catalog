// Command fjord-catalog derives x-fjord manifests + catalog.json from a
// directory of image repos -- each a compose.yaml carrying x-daemonless metadata
// plus an optional .daemonless/config.yaml. Point --repos-dir at them; nothing
// about a specific registry, path, or app set is assumed.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type catVariant struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Default bool     `json:"default,omitempty"`
	Image   string   `json:"image"`
	Version string   `json:"version,omitempty"`
	Aliases []string `json:"aliases,omitempty"`
}

type catPart struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Image string `json:"image"`
}

type catGPU struct {
	Mode    string   `json:"mode,omitempty"`
	API     []string `json:"api,omitempty"`
	Vendors []string `json:"vendors,omitempty"`
	Reason  string   `json:"reason,omitempty"`
}

type catHardware struct {
	GPU *catGPU `json:"gpu,omitempty"`
}

type catEntry struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Category       string   `json:"category"`
	Class          string   `json:"class"`
	ServiceCount   int      `json:"service_count,omitempty"`
	Icon           string   `json:"icon"`
	Description    string   `json:"description,omitempty"`
	License        string   `json:"license,omitempty"`
	RepositoryURL  string   `json:"repository_url,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	UpstreamURL    string   `json:"upstream_url,omitempty"`
	WebURL         string   `json:"web_url,omitempty"`
	Image          string   `json:"image,omitempty"`
	ManifestURL    string   `json:"manifest_url"`
	ManifestSHA256 string   `json:"manifest_sha256,omitempty"`
	Version        string   `json:"version,omitempty"`
	// Architectures the image is built for, in Go/OCI spelling (amd64,
	// arm64), from the repo's .daemonless/config.yaml `build.architectures`
	// (absent = amd64 only, dbuild's default). fjord hides or flags apps the
	// host can't run.
	Architectures []string     `json:"architectures"`
	Variants      []catVariant `json:"variants"`
	Parts         []catPart    `json:"parts,omitempty"`
	// OS the image runs on, in OCI spelling ("linux", "freebsd"): fjord
	// leaves an entry for another OS out of its store. Empty = the catalog's.
	OS []string `json:"os,omitempty"`
	// Requires names host capabilities the app needs (for example
	// "linuxulator"), allowing consumers to gate or filter entries before
	// fetching the full manifest.
	Requires []string `json:"requires,omitempty"`
	// Hardware summarizes host device intent (such as optional or required GPU
	// passthrough) for store cards and filters before fetching the manifest.
	Hardware *catHardware `json:"hardware,omitempty"`
	// MinCatalogVersion is the minimum fjord catalog schema version required
	// by this entry (omitted when 0.1).
	MinCatalogVersion string `json:"min_catalog_version,omitempty"`
}

type catalogFile struct {
	CatalogName  string      `json:"catalog_name"`
	FjordVersion string      `json:"fjord_version"`
	Kind         string      `json:"kind,omitempty"`
	Maintainer   string      `json:"maintainer"`
	Icon         string      `json:"icon,omitempty"` // catalog branding, relative to this catalog's base URL like app icons
	OS           []string    `json:"os,omitempty"`   // what every entry's image runs on, unless the entry says
	Generated    string      `json:"generated"`
	Apps         []catEntry  `json:"apps"`
	Bases        []BaseEntry `json:"bases,omitempty"`
}

// sourceIndex is <out>/sources.json: one entry per published catalog, so a
// consumer given the base URL can find every source without guessing names.
type sourceIndex struct {
	Name    string `json:"name"`
	Catalog string `json:"catalog"` // relative path to that source's catalog.json
	Apps    int    `json:"apps"`
	Bases   int    `json:"bases,omitempty"`
}

type buildOptions struct {
	Strict         bool
	VerifyTags     bool
	MaxDropPercent int
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "validate" {
		os.Exit(runValidateCLI(os.Args[2:]))
	}

	reposDir := flag.String("repos-dir", "..", "directory containing the image repos (each a compose.yaml + .daemonless/config.yaml)")
	outDir := flag.String("out", "out", "output root; each source is written to <out>/<source>/ plus <out>/sources.json")
	appsCSV := flag.String("apps", "all", "comma-separated app ids to derive, or \"all\" to scan every repo")
	versionsPath := flag.String("versions", "", "optional versions JSON; when omitted, versions come from each repo's sbom.json")
	sourcesPath := flag.String("sources", "sources.yaml", "catalog config (branding + sources); absent -> built-in daemonless default")
	sourceFilter := flag.String("source", "", "derive only these comma-separated source names from sources.yaml; keep existing <out>/<other>/ dirs if present")
	dbuildPath := flag.String("dbuild", "", "path to the dbuild checkout (PYTHONPATH) for rendering AppJail bundles; default: <repos-dir>/dbuild or /opt/dbuild if present")
	overridesDir := flag.String("overrides-dir", "", "optional directory of local *.yaml override files to overlay onto built-in overrides")
	strict := flag.Bool("strict", false, "fail the build if sources.yaml, any emitted manifest, catalog.json, or referenced icon fails v1 schema validation")
	verifyTags := flag.Bool("verify-tags", false, "verify OCI image tags exist in their registry via HEAD; drop 404 variants and skip 0-tag apps")
	maxDropPercent := flag.Int("max-drop-percent", 10, "maximum percentage of previously published apps or bases allowed to disappear before failing (0 or 100 disables)")
	flag.Parse()

	// AppJail bundles are rendered by dbuild. Use --dbuild, else the sibling
	// checkout or /opt/dbuild (container image) when present; otherwise stay disabled.
	appjailDbuildPath = *dbuildPath
	if appjailDbuildPath == "" {
		for _, cand := range []string{filepath.Join(*reposDir, "dbuild"), "/opt/dbuild"} {
			if fileExists(filepath.Join(cand, "dbuild", "__main__.py")) {
				appjailDbuildPath = cand
				break
			}
		}
	}

	if *overridesDir != "" {
		if err := mergeOverridesDir(*overridesDir); err != nil {
			fmt.Fprintln(os.Stderr, "overrides:", err)
			os.Exit(1)
		}
	}

	if fileExists(*sourcesPath) {
		if b, err := os.ReadFile(*sourcesPath); err == nil {
			if err := validateSourcesYAML(b); err != nil {
				if *strict {
					fmt.Fprintf(os.Stderr, "config %s failed schema validation: %v\n", *sourcesPath, err)
					os.Exit(1)
				}
				fmt.Fprintf(os.Stderr, "  warn config %s: schema validation: %v\n", *sourcesPath, err)
			}
		}
	}

	cfg, err := loadConfig(*sourcesPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		os.Exit(1)
	}

	opts := buildOptions{
		Strict:         *strict,
		VerifyTags:     *verifyTags,
		MaxDropPercent: *maxDropPercent,
	}
	if err := runSources(cfg, *outDir, *reposDir, *versionsPath, *appsCSV, *sourceFilter, opts); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// runSources derives all configured sources (or the comma-separated names in
// onlySource when set, keeping any other source whose <out>/<name>/catalog.json
// is already on disk) and writes <out>/sources.json.
func runSources(cfg Config, outDir, reposDir, versionsPath, appsCSV, onlySource string, opts buildOptions) error {
	var wantSource map[string]bool
	if strings.TrimSpace(onlySource) != "" {
		wantSource = make(map[string]bool)
		known := make(map[string]bool, len(cfg.Sources))
		for _, src := range cfg.Sources {
			known[src.Name] = true
		}
		for _, raw := range strings.Split(onlySource, ",") {
			name := strings.TrimSpace(raw)
			if name == "" {
				continue
			}
			if !known[name] {
				return fmt.Errorf("source %q not found in config", name)
			}
			wantSource[name] = true
		}
	}

	// One catalog per source, each under <out>/<source>/ with its own
	// catalog.json, manifests/ and icons/, so every source is independently
	// publishable and refreshable; <out>/sources.json lists them.
	var index []sourceIndex
	total, totalBases, failed := 0, 0, 0
	for _, src := range cfg.Sources {
		if len(wantSource) > 0 && !wantSource[src.Name] {
			if nApps, nBases := keptCounts(filepath.Join(outDir, src.Name, "catalog.json")); nApps > 0 || nBases > 0 {
				fmt.Printf("%-12s kept     %d apps, %d bases\n", src.Name, nApps, nBases)
				index = append(index, sourceIndex{Name: src.Name, Catalog: src.Name + "/catalog.json", Apps: nApps, Bases: nBases})
				total += nApps
				totalBases += nBases
				continue
			}
		}
		nApps, nBases, err := buildSource(src, cfg.Catalog, outDir, reposDir, versionsPath, appsCSV, opts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "source %q: %v\n", src.Name, err)
			failed++
			continue
		}
		index = append(index, sourceIndex{Name: src.Name, Catalog: src.Name + "/catalog.json", Apps: nApps, Bases: nBases})
		total += nApps
		totalBases += nBases
	}
	if failed > 0 || (total == 0 && totalBases == 0) {
		// Never publish an empty or partial catalog as if it were real: a
		// rate-limited clone or a typo'd --repos-dir must fail the run.
		return fmt.Errorf("%d apps (%d bases) across %d sources (%d sources failed) -- refusing to write an empty/partial index", total, totalBases, len(index), failed)
	}
	data, _ := json.MarshalIndent(index, "", "  ")
	if err := os.WriteFile(filepath.Join(outDir, "sources.json"), append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write sources.json: %w", err)
	}
	fmt.Printf("\n%d apps (%d bases) across %d source(s) -> %s\n", total, totalBases, len(index), outDir)
	return nil
}

// keptCounts returns the app and base counts in an already-built catalog.json,
// or 0, 0 if the file is absent or unreadable.
func keptCounts(catalogPath string) (int, int) {
	b, err := os.ReadFile(catalogPath)
	if err != nil {
		return 0, 0
	}
	var cat catalogFile
	if json.Unmarshal(b, &cat) != nil {
		return 0, 0
	}
	return len(cat.Apps), len(cat.Bases)
}

// buildSource derives one source into <out>/<name>/ and returns its app and base counts.
func buildSource(src Source, top CatalogMeta, outRoot, reposDir, versionsPath, appsCSV string, opts buildOptions) (int, int, error) {
	outDir := filepath.Join(outRoot, src.Name)
	prevCat := loadPrevCatalog(filepath.Join(outDir, "catalog.json"))
	manifestDir := filepath.Join(outDir, "manifests")
	iconDir := filepath.Join(outDir, "icons")
	for _, d := range []string{manifestDir, iconDir} {
		os.RemoveAll(d)
		if err := os.MkdirAll(d, 0o755); err != nil {
			return 0, 0, fmt.Errorf("mkdir: %w", err)
		}
	}
	meta := src.meta(top)
	cat := catalogFile{
		CatalogName:  meta.Name,
		FjordVersion: "0.1",
		Maintainer:   meta.Maintainer,
		Icon:         meta.Icon,
		OS:           src.OS,
		Generated:    time.Now().UTC().Format(time.RFC3339),
		Apps:         []catEntry{},
	}
	if len(src.Bases) > 0 {
		bases, err := loadBases(src.Bases...)
		if err != nil {
			return 0, 0, err
		}
		resolveBasesTags(context.Background(), bases)
		cat.Bases = bases
	}
	prov, err := providerFor(src, reposDir, versionsPath, appsCSV)
	if err != nil {
		return 0, 0, err
	}
	refs, err := prov.Discover()
	if err != nil {
		return 0, 0, fmt.Errorf("discover: %w", err)
	}
	var skipped []string
	var derived []*DerivedApp
	for _, ref := range refs {
		da, err := prov.Derive(ref)
		if err != nil {
			skipped = append(skipped, ref.ID+": "+err.Error())
			continue
		}
		derived = append(derived, da)
	}
	if opts.VerifyTags && len(derived) > 0 {
		var dropped []string
		derived, dropped = filterVerifiedApps(context.Background(), derived, nil)
		skipped = append(skipped, dropped...)
	}
	for _, da := range derived {
		manifestBytes := []byte(da.ManifestYAML)
		if err := os.WriteFile(filepath.Join(manifestDir, da.Entry.ID+".yaml"), manifestBytes, 0o644); err != nil {
			skipped = append(skipped, da.Entry.ID+": write "+err.Error())
			continue
		}
		sum := sha256.Sum256(manifestBytes)
		da.Entry.ManifestSHA256 = hex.EncodeToString(sum[:])
		if da.IconSrc != "" {
			if err := copyIcon(da.IconSrc, filepath.Join(iconDir, da.Entry.ID+filepath.Ext(da.IconSrc)), da.Entry.ID); err != nil {
				fmt.Fprintf(os.Stderr, "  warn %s: copy logo: %v\n", da.Entry.ID, err)
			}
		}
		cat.Apps = append(cat.Apps, da.Entry)
		fmt.Printf("%-12s derived  %-14s (%d vars, %d variants)\n", src.Name, da.Entry.ID, da.Vars, len(da.Entry.Variants))
	}
	// Stable, case-insensitive: "code-server" sorts with the Cs, not after
	// every capitalized name. Then id, so shared display names keep a fixed order.
	sort.SliceStable(cat.Apps, func(i, j int) bool {
		a, b := strings.ToLower(cat.Apps[i].Name), strings.ToLower(cat.Apps[j].Name)
		if a != b {
			return a < b
		}
		return cat.Apps[i].ID < cat.Apps[j].ID
	})
	if len(cat.Apps) == 0 && len(cat.Bases) == 0 {
		return 0, 0, fmt.Errorf("derived no apps or bases (repos dir empty or unreadable?)")
	}
	if len(cat.Apps) == 0 && len(cat.Bases) > 0 {
		cat.Kind = "bases"
	} else {
		cat.Kind = "apps"
	}
	if appsCSV == "all" {
		if err := checkDeletionRatchet(src.Name, prevCat, cat, opts.MaxDropPercent); err != nil {
			return 0, 0, err
		}
	}
	data, _ := json.MarshalIndent(cat, "", "  ")
	if err := os.WriteFile(filepath.Join(outDir, "catalog.json"), append(data, '\n'), 0o644); err != nil {
		return 0, 0, fmt.Errorf("write catalog: %w", err)
	}
	if errs := validateCatalogDir(outDir); len(errs) > 0 {
		for _, e := range errs {
			fmt.Fprintf(os.Stderr, "  schema %s: %v\n", src.Name, e)
		}
		if opts.Strict {
			return 0, 0, fmt.Errorf("strict schema validation failed with %d error(s)", len(errs))
		}
	}
	fmt.Printf("%-12s %d derived (%d bases), %d skipped\n", src.Name, len(cat.Apps), len(cat.Bases), len(skipped))
	for _, s := range skipped {
		fmt.Println("  skip", s)
	}
	return len(cat.Apps), len(cat.Bases), nil
}

const maxIconWarnBytes = 64 * 1024

// svgDoctypeRe strips legacy XML DOCTYPE declarations (with or without an
// internal subset) from copied SVG icons so strict downstream consumers do not
// reject them as unsafe XML.
var svgDoctypeRe = regexp.MustCompile(`(?is)<!DOCTYPE\s+[^>\[]*(?:\[[^\]]*\])?\s*>\s*`)

func sanitizeSVG(b []byte) []byte {
	return svgDoctypeRe.ReplaceAll(b, nil)
}

func copyIcon(src, dst, id string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if strings.EqualFold(filepath.Ext(dst), ".svg") {
		b = sanitizeSVG(b)
	}
	if len(b) > maxIconWarnBytes {
		fmt.Fprintf(os.Stderr, "  warn %s: icon %s is %d KiB (>64 KiB)\n", id, filepath.Base(dst), (len(b)+1023)/1024)
	}
	return os.WriteFile(dst, b, 0o644)
}

// scanRepos lists the app dirs under root: those with a compose.yaml, and with
// fromContainerfile those with only a Containerfile too. An unreadable root
// yields nothing, which buildSource turns into an error.
func scanRepos(root string, fromContainerfile bool) []string {
	var out []string
	entries, err := os.ReadDir(root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "  warn: read %s: %v\n", root, err)
		return nil
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if fileExists(filepath.Join(root, e.Name(), "compose.yaml")) ||
			(fromContainerfile && hasContainerfile(filepath.Join(root, e.Name()))) {
			out = append(out, e.Name())
		}
	}
	return out
}

// loadVersions parses a versions file into per-app, per-variant version data,
// handling both the simple ({pkg,pkg-latest,upstream}) and multi-version
// ({variants:{...}}) shapes. Missing/unreadable file -> empty (no versions).
func loadVersions(path string) map[string]*appVersions {
	out := map[string]*appVersions{}
	b, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var f struct {
		Services map[string]json.RawMessage `json:"services"`
	}
	if json.Unmarshal(b, &f) != nil {
		return out
	}
	for id, raw := range f.Services {
		var probe map[string]json.RawMessage
		json.Unmarshal(raw, &probe)
		if _, isMulti := probe["variants"]; isMulti {
			var m struct {
				Variants map[string]map[string]string `json:"variants"`
			}
			json.Unmarshal(raw, &m)
			out[id] = &appVersions{multi: m.Variants}
		} else {
			var s map[string]string
			json.Unmarshal(raw, &s)
			out[id] = &appVersions{simple: s}
		}
	}
	return out
}
