package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"
)

const (
	composeSchemaID   = "https://fjord.daemonless.io/schemas/fjord-compose-v1.json"
	catalogSchemaID   = "https://fjord.daemonless.io/schemas/fjord-catalog-v1.json"
	sourcesSchemaID   = "https://fjord.daemonless.io/schemas/fjord-sources-v1.json"
	directorySchemaID = "https://fjord.daemonless.io/schemas/fjord-directory-v1.json"
)

//go:embed schemas/v1/fjord-compose-v1.json
var composeSchemaBytes []byte

//go:embed schemas/v1/fjord-catalog-v1.json
var catalogSchemaBytes []byte

//go:embed schemas/v1/fjord-sources-v1.json
var sourcesSchemaBytes []byte

//go:embed schemas/v1/fjord-directory-v1.json
var directorySchemaBytes []byte

var (
	composeSchema   *jsonschema.Schema
	catalogSchema   *jsonschema.Schema
	sourcesSchema   *jsonschema.Schema
	directorySchema *jsonschema.Schema
)

func init() {
	compiler := jsonschema.NewCompiler()
	load := func(id string, raw []byte) *jsonschema.Schema {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			panic(fmt.Sprintf("invalid embedded schema %s: %v", id, err))
		}
		if err := compiler.AddResource(id, doc); err != nil {
			panic(fmt.Sprintf("register embedded schema %s: %v", id, err))
		}
		s, err := compiler.Compile(id)
		if err != nil {
			panic(fmt.Sprintf("compile embedded schema %s: %v", id, err))
		}
		return s
	}
	composeSchema = load(composeSchemaID, composeSchemaBytes)
	catalogSchema = load(catalogSchemaID, catalogSchemaBytes)
	sourcesSchema = load(sourcesSchemaID, sourcesSchemaBytes)
	directorySchema = load(directorySchemaID, directorySchemaBytes)
}

func normalizeYAMLValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeYAMLValue(val)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[fmt.Sprint(k)] = normalizeYAMLValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = normalizeYAMLValue(val)
		}
		return out
	default:
		return v
	}
}

func yamlToJSONDoc(data []byte) (any, map[string]any, error) {
	var raw any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, nil, fmt.Errorf("invalid yaml: %w", err)
	}
	norm := normalizeYAMLValue(raw)
	jb, err := json.Marshal(norm)
	if err != nil {
		return nil, nil, fmt.Errorf("encode json: %w", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(jb))
	if err != nil {
		return nil, nil, fmt.Errorf("decode json: %w", err)
	}
	obj, _ := norm.(map[string]any)
	return doc, obj, nil
}

func validateComposeYAML(data []byte) error {
	doc, _, err := yamlToJSONDoc(data)
	if err != nil {
		return err
	}
	return composeSchema.Validate(doc)
}

func validateCatalogJSON(data []byte) error {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("invalid json: %w", err)
	}
	return catalogSchema.Validate(doc)
}

func validateSourcesYAML(data []byte) error {
	doc, _, err := yamlToJSONDoc(data)
	if err != nil {
		return err
	}
	return sourcesSchema.Validate(doc)
}

func validateDirectoryJSON(data []byte) error {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("invalid json: %w", err)
	}
	return directorySchema.Validate(doc)
}

func detectSchemaKind(path string, obj map[string]any) string {
	if obj != nil {
		if _, ok := obj["x-fjord"]; ok {
			return "compose"
		}
		if _, ok := obj["catalog_name"]; ok {
			return "catalog"
		}
		if _, ok := obj["fjord_version"]; ok {
			return "catalog"
		}
		if _, ok := obj["sources"]; ok {
			return "sources"
		}
		if _, ok := obj["catalogs"]; ok {
			return "directory"
		}
	}
	base := strings.ToLower(filepath.Base(path))
	switch {
	case base == "catalog.json":
		return "catalog"
	case base == "catalogs.json":
		return "directory"
	case base == "sources.yaml" || base == "sources.yml":
		return "sources"
	case strings.HasSuffix(base, ".yaml") || strings.HasSuffix(base, ".yml"):
		return "compose"
	default:
		return ""
	}
}

func validateFile(path, kind string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if kind == "" {
		_, obj, err := yamlToJSONDoc(data)
		if err != nil {
			return err
		}
		kind = detectSchemaKind(path, obj)
		if kind == "" {
			return fmt.Errorf("could not detect schema kind (pass --schema compose|catalog|sources|directory)")
		}
	}
	switch kind {
	case "compose", "manifest":
		return validateComposeYAML(data)
	case "catalog":
		return validateCatalogJSON(data)
	case "sources":
		return validateSourcesYAML(data)
	case "directory":
		return validateDirectoryJSON(data)
	default:
		return fmt.Errorf("unknown schema %q (want compose, catalog, sources, or directory)", kind)
	}
}

// validateCatalogDir checks a built <out>/<source>/ directory: catalog.json
// schema, every referenced manifest YAML schema, and every relative icon path.
func validateCatalogDir(dir string) []error {
	var errs []error
	catPath := filepath.Join(dir, "catalog.json")
	b, err := os.ReadFile(catPath)
	if err != nil {
		return []error{fmt.Errorf("%s: %w", catPath, err)}
	}
	if err := validateCatalogJSON(b); err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", catPath, err))
	}
	var cat catalogFile
	if err := json.Unmarshal(b, &cat); err != nil {
		return append(errs, fmt.Errorf("%s: %w", catPath, err))
	}
	for _, app := range cat.Apps {
		if app.ManifestURL != "" && !strings.Contains(app.ManifestURL, "://") {
			mp := filepath.Join(dir, filepath.FromSlash(app.ManifestURL))
			mb, err := os.ReadFile(mp)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: missing manifest %s: %w", app.ID, app.ManifestURL, err))
			} else {
				if err := validateComposeYAML(mb); err != nil {
					errs = append(errs, fmt.Errorf("%s: %w", mp, err))
				}
				if app.ManifestSHA256 != "" {
					sum := sha256.Sum256(mb)
					got := hex.EncodeToString(sum[:])
					if got != app.ManifestSHA256 {
						errs = append(errs, fmt.Errorf("%s: manifest_sha256 mismatch (got %s, catalog has %s)", app.ID, got, app.ManifestSHA256))
					}
				}
			}
		}
		if app.Icon != "" && !strings.Contains(app.Icon, "://") && !strings.HasPrefix(app.Icon, "/") {
			ip := filepath.Join(dir, filepath.FromSlash(app.Icon))
			if !fileExists(ip) {
				errs = append(errs, fmt.Errorf("%s: missing icon %s", app.ID, app.Icon))
			}
		}
	}
	return errs
}

func runValidateCLI(args []string) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	kind := fs.String("schema", "", "schema to validate against (compose, catalog, sources, directory); auto-detected when empty")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	targets := fs.Args()
	if len(targets) == 0 {
		fmt.Fprintln(os.Stderr, "usage: fjord-catalog validate [--schema compose|catalog|sources|directory] <file-or-dir...>")
		return 2
	}

	failed := 0
	checked := 0
	for _, target := range targets {
		info, err := os.Stat(target)
		if err != nil {
			fmt.Fprintf(os.Stderr, "FAIL %s: %v\n", target, err)
			failed++
			continue
		}
		if info.IsDir() {
			if fileExists(filepath.Join(target, "catalog.json")) {
				checked++
				errs := validateCatalogDir(target)
				if len(errs) > 0 {
					for _, e := range errs {
						fmt.Fprintf(os.Stderr, "FAIL %v\n", e)
					}
					failed += len(errs)
				} else {
					fmt.Printf("OK   %s\n", target)
				}
				continue
			}
			// Root output dir containing multiple source subdirectories (and optional catalogs.json).
			entries, err := os.ReadDir(target)
			if err != nil {
				fmt.Fprintf(os.Stderr, "FAIL %s: %v\n", target, err)
				failed++
				continue
			}
			foundAny := false
			if cp := filepath.Join(target, "catalogs.json"); fileExists(cp) {
				foundAny = true
				checked++
				if err := validateFile(cp, "directory"); err != nil {
					fmt.Fprintf(os.Stderr, "FAIL %s: %v\n", cp, err)
					failed++
				} else {
					fmt.Printf("OK   %s\n", cp)
				}
			}
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				sub := filepath.Join(target, e.Name())
				if !fileExists(filepath.Join(sub, "catalog.json")) {
					continue
				}
				foundAny = true
				checked++
				errs := validateCatalogDir(sub)
				if len(errs) > 0 {
					for _, err := range errs {
						fmt.Fprintf(os.Stderr, "FAIL %v\n", err)
					}
					failed += len(errs)
				} else {
					fmt.Printf("OK   %s\n", sub)
				}
			}
			if !foundAny {
				fmt.Fprintf(os.Stderr, "FAIL %s: no catalog.json found\n", target)
				failed++
			}
			continue
		}

		checked++
		if err := validateFile(target, *kind); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL %s: %v\n", target, err)
			failed++
		} else {
			fmt.Printf("OK   %s\n", target)
		}
	}
	if failed > 0 {
		fmt.Fprintf(os.Stderr, "\nvalidation failed: %d error(s) across %d target(s)\n", failed, checked)
		return 1
	}
	fmt.Printf("\nvalidated %d target(s) cleanly\n", checked)
	return 0
}
