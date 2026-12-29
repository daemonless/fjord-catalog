package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// --- source shapes (subset we read) ---

// docEntry is one x-daemonless docs entry (env or volume): a bare string
// ("Movie library") or a mapping ({desc: ..., optional: true, level: primary}).
// optional = may be left empty; level = where the wizard shows it
// (primary = up front, options, advanced), independent of optional;
// public_url = the address the app is opened at (fjord suggests and checks it);
// public_url: domain = only an https:// address with a domain name will do.
// behind_proxy = the value the variable takes when a reverse proxy serves the app.
// generate: false = a secret only its owner has (a tunnel token): fjord makes
// required secrets up unless told so.
type docEntry struct {
	Desc            string
	Hint            string
	Placeholder     string
	WorkloadProfile string
	Optional        bool
	Level           string
	PublicURL       bool
	Needs           string // public_url: domain -> "domain"
	BehindProxy     string
	Given           bool
	Format          string
	Type            string
	On              string
	Off             string
	Min             *int
	Max             *int
	Options         []varOption
}

type varOption struct {
	Value string `yaml:"value"`
	Label string `yaml:"label,omitempty"`
}

func (o *varOption) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		o.Value = n.Value
		return nil
	}
	var m struct {
		Value string `yaml:"value"`
		Label string `yaml:"label"`
	}
	if err := n.Decode(&m); err != nil {
		return err
	}
	o.Value = m.Value
	o.Label = m.Label
	return nil
}

func (o varOption) MarshalYAML() (any, error) {
	if o.Label == "" || o.Label == o.Value {
		return o.Value, nil
	}
	return struct {
		Value string `yaml:"value"`
		Label string `yaml:"label"`
	}{Value: o.Value, Label: o.Label}, nil
}

var (
	validLevels           = map[string]bool{"primary": true, "options": true, "advanced": true}
	validTypes            = map[string]bool{"string": true, "port": true, "path": true, "zfs_dataset": true, "secret": true, "image_tag": true, "public_url": true, "bool": true, "int": true, "choice": true, "size": true}
	validFormats          = map[string]bool{"hex": true, "base64": true, "password": true}
	validWorkloadProfiles = map[string]bool{"database": true, "media": true, "cache": true, "config": true}
	sizeDefaultRe         = regexp.MustCompile(`^[1-9][0-9]*[kmgtKMGT][bB]?$`)
)

type volDoc = docEntry

func (v *docEntry) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		v.Desc = n.Value
		return nil
	}
	var m struct {
		Desc            string       `yaml:"desc"`
		Hint            string       `yaml:"hint"`
		Placeholder     string       `yaml:"placeholder"`
		WorkloadProfile string       `yaml:"workload_profile"`
		Optional        bool         `yaml:"optional"`
		Level           string       `yaml:"level"`
		PublicURL       publicURLDoc `yaml:"public_url"`
		BehindProxy     string       `yaml:"behind_proxy"`
		Generate        *bool        `yaml:"generate"`
		Format          string       `yaml:"format"`
		Type            string       `yaml:"type"`
		On              string       `yaml:"on"`
		Off             string       `yaml:"off"`
		Min             *int         `yaml:"min"`
		Max             *int         `yaml:"max"`
		Options         []varOption  `yaml:"options"`
	}
	if err := n.Decode(&m); err != nil {
		return err
	}
	if m.Level != "" && !validLevels[m.Level] {
		return fmt.Errorf("level %q: want primary, options or advanced", m.Level)
	}
	if m.Type != "" && !validTypes[m.Type] {
		return fmt.Errorf("type %q: invalid variable type", m.Type)
	}
	if m.Format != "" && !validFormats[m.Format] {
		return fmt.Errorf("format %q: want hex, base64, or password", m.Format)
	}
	if m.WorkloadProfile != "" && !validWorkloadProfiles[m.WorkloadProfile] {
		return fmt.Errorf("workload_profile %q: want database, media, cache, or config", m.WorkloadProfile)
	}
	v.Desc, v.Hint, v.Placeholder, v.WorkloadProfile = m.Desc, m.Hint, m.Placeholder, m.WorkloadProfile
	v.Optional, v.Level = m.Optional, m.Level
	v.PublicURL, v.Needs, v.BehindProxy = m.PublicURL.on, m.PublicURL.needs, m.BehindProxy
	v.Given = m.Generate != nil && !*m.Generate
	v.Format = m.Format
	v.Type, v.On, v.Off, v.Min, v.Max, v.Options = m.Type, m.On, m.Off, m.Min, m.Max, m.Options
	return nil
}

// publicURLDoc is docs' public_url: true (any address) or domain (https and
// a domain name only).
type publicURLDoc struct {
	on    bool
	needs string
}

func (p *publicURLDoc) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode && n.Value == "domain" {
		p.on, p.needs = true, "domain"
		return nil
	}
	if err := n.Decode(&p.on); err != nil {
		return fmt.Errorf("public_url %q: want true, false or domain", n.Value)
	}
	return nil
}

// xDaemonless is the typed metadata. docs are read separately from the node
// (parseDocs) because their shapes vary wildly across repos and a strict typed
// parse of docs would fail the whole app.
type xDaemonless struct {
	Title       string   `yaml:"title"`
	Icon        string   `yaml:"icon"`
	Category    string   `yaml:"category"`
	Description string   `yaml:"description"`
	License     string   `yaml:"license"`
	RepoURL     string   `yaml:"repo_url"`
	Tags        []string `yaml:"tags"`
	UpstreamURL string   `yaml:"upstream_url"`
	WebURL      string   `yaml:"web_url"`
	Class       string   `yaml:"class"`
	PartOf      string   `yaml:"part_of"`
	Type        string   `yaml:"type"` // "stack" = authored multi-service compose
	OwnOrigin   bool     `yaml:"own_origin"`
	Deprecated  any      `yaml:"deprecated"`
	// Fjord holds opt-in Fjord-specific metadata (such as install wizard notes)
	// kept separate from README-oriented x-daemonless.notes.
	Fjord struct {
		Notes             string `yaml:"notes"`
		MinCatalogVersion string `yaml:"min_catalog_version"`
	} `yaml:"fjord"`
	// Networking is the app's own answer to which of its services is the one
	// people open: service name -> network spec, "*" for the rest. Carried
	// through to x-fjord verbatim; fjord resolves "default" and "private".
	Networking map[string]string `yaml:"networking"`
	Hostnames  map[string]string `yaml:"hostnames"`
	// NameEnv: variables the image takes the names fjord gives the app in
	// ({name}, {names}); SABnzbd's HOST_ALLOWLIST. Carried through as is.
	NameEnv map[string]string `yaml:"name_env"`
	// Provides is what the app serves the others (names, for the reverse
	// proxy): fjord's x-fjord.provides, carried through as is.
	Provides map[string]any `yaml:"provides"`
	// Requires names host capabilities the app needs (for example
	// "linuxulator"), carried through to x-fjord.requires and catalog.json.
	Requires []string `yaml:"requires"`
	// Hardware declares optional or required host device intent (for example
	// hardware.gpu render nodes), carried through to x-fjord.hardware.
	Hardware *hardware `yaml:"hardware"`
	// Resources declares optional memory/CPU hints for consumers (Sylve rctl,
	// pre-install warnings), carried through to x-fjord.resources.
	Resources *xfResources `yaml:"resources"`
	// Login, WebPort, and WebHTTPS declare compose-first login credentials and
	// web endpoint overrides directly in compose.yaml.
	Login    *composeLogin `yaml:"login"`
	WebPort  any           `yaml:"web_port"`
	WebHTTPS *bool         `yaml:"web_https"`
}

// parseDocs reads x-daemonless.docs tolerantly from the node, returning
// env/volume/port label maps. Anything it can't read is simply omitted (labels
// are nice-to-have). Keys come from node .Value, so "67/udp" and 7878 both work.
func parseDocs(docsNode *yaml.Node, id string) (env map[string]docEntry, vols map[string]volDoc, ports map[string]string) {
	env, vols, ports = map[string]docEntry{}, map[string]volDoc{}, map[string]string{}
	if docsNode == nil || docsNode.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(docsNode.Content); i += 2 {
		section := docsNode.Content[i].Value
		val := docsNode.Content[i+1]
		if val.Kind != yaml.MappingNode {
			continue
		}
		for j := 0; j+1 < len(val.Content); j += 2 {
			key, v := val.Content[j].Value, val.Content[j+1]
			switch section {
			case "env":
				var ed docEntry
				if err := v.Decode(&ed); err != nil {
					fmt.Fprintf(os.Stderr, "warning: %s: docs.env.%s: %v\n", id, key, err)
					continue
				}
				env[key] = ed
			case "ports":
				if v.Kind == yaml.ScalarNode {
					ports[key] = v.Value
				}
			case "volumes":
				var vd volDoc
				if err := v.Decode(&vd); err != nil {
					fmt.Fprintf(os.Stderr, "warning: %s: docs.volumes.%s: %v\n", id, key, err)
					continue
				}
				vols[key] = vd
			}
		}
	}
	return
}

type imageConfig struct {
	Cit struct {
		Mode   string `yaml:"mode"`
		Port   int    `yaml:"port"`
		Health string `yaml:"health"`
		Https  bool   `yaml:"https"`
		Wait   int    `yaml:"wait"`
	} `yaml:"cit"`
	Build struct {
		Architectures []string `yaml:"architectures"`
		Variants      []struct {
			Tag           string   `yaml:"tag"`
			Containerfile string   `yaml:"containerfile"`
			Default       bool     `yaml:"default"`
			TagDesc       string   `yaml:"tag_desc"`
			Aliases       []string `yaml:"aliases"`
		} `yaml:"variants"`
	} `yaml:"build"`
	Fjord struct {
		Exclude bool `yaml:"exclude"`
	} `yaml:"fjord"`
}

// --- x-fjord output shapes ---

type hostPerms struct {
	Uid  int    `yaml:"uid"`
	Gid  int    `yaml:"gid"`
	Mode string `yaml:"mode"`
}

type variable struct {
	Name            string      `yaml:"name"`
	Label           string      `yaml:"label,omitempty"`
	Hint            string      `yaml:"hint,omitempty"`
	Placeholder     string      `yaml:"placeholder,omitempty"`
	WorkloadProfile string      `yaml:"workload_profile,omitempty"`
	Type            string      `yaml:"type"`
	Default         string      `yaml:"default"`
	Optional        bool        `yaml:"optional,omitempty"`
	Level           string      `yaml:"level,omitempty"` // wizard placement: primary | options | advanced
	HostPermissions *hostPerms  `yaml:"host_permissions,omitempty"`
	Image           string      `yaml:"image,omitempty"`    // image_tag vars: the repo this tag selects for
	Generate        *bool       `yaml:"generate,omitempty"` // false: a secret fjord must not make up
	Format          string      `yaml:"format,omitempty"`   // secret encoding: "hex" (default) or "base64"
	On              string      `yaml:"on,omitempty"`
	Off             string      `yaml:"off,omitempty"`
	Min             *int        `yaml:"min,omitempty"`
	Max             *int        `yaml:"max,omitempty"`
	Options         []varOption `yaml:"options,omitempty"`
	Needs           string      `yaml:"needs,omitempty"`        // public_url: "domain" = https and a domain only
	BehindProxy     string      `yaml:"behind_proxy,omitempty"` // the value behind a reverse proxy
}

func isBoolDefault(s string) bool {
	return strings.EqualFold(s, "true") || strings.EqualFold(s, "false")
}

func applyDocType(v *variable, d docEntry) {
	v.Hint = d.Hint
	v.Placeholder = d.Placeholder
	v.WorkloadProfile = d.WorkloadProfile
	v.BehindProxy = d.BehindProxy
	if d.PublicURL {
		v.Type = "public_url"
		v.Needs = d.Needs
	} else if d.Type != "" {
		v.Type = d.Type
	} else if v.Type == "string" {
		switch {
		case isBoolDefault(v.Default):
			v.Type = "bool"
		case sizeDefaultRe.MatchString(v.Default) && strings.Contains(strings.ToUpper(v.Name), "SIZE"):
			v.Type = "size"
		}
	}
	v.On = d.On
	v.Off = d.Off
	v.Min = d.Min
	v.Max = d.Max
	v.Options = d.Options
}

// givenFlag is a secret's `generate: false`, nil for anything else.
func givenFlag(typ string, d docEntry) *bool {
	if typ != "secret" || !d.Given {
		return nil
	}
	f := false
	return &f
}

// secretFormat is a secret's explicit encoding ("hex" or "base64"), "" otherwise.
func secretFormat(typ string, d docEntry) string {
	if typ != "secret" {
		return ""
	}
	return d.Format
}

type variant struct {
	ID      string   `yaml:"id"`
	Label   string   `yaml:"label"`
	Default bool     `yaml:"default,omitempty"`
	Version string   `yaml:"version,omitempty"`
	Aliases []string `yaml:"aliases,omitempty"`
}

type info struct {
	ID               string   `yaml:"id"`
	Name             string   `yaml:"name"`
	Description      string   `yaml:"description,omitempty"`
	Notes            string   `yaml:"notes,omitempty"`
	Category         string   `yaml:"category,omitempty"`
	Class            string   `yaml:"class"`
	Icon             string   `yaml:"icon,omitempty"`
	WebPort          string   `yaml:"web_port,omitempty"`
	WebContainerPort int      `yaml:"web_container_port,omitempty"`
	WebHTTPS         bool     `yaml:"web_https,omitempty"`
	OwnOrigin        bool     `yaml:"own_origin,omitempty"`
	UpstreamURL      string   `yaml:"upstream_url,omitempty"`
	WebURL           string   `yaml:"web_url,omitempty"`
	Version          string   `yaml:"version,omitempty"`
	OnlyForArchs     []string `yaml:"only_for_archs,omitempty"`
	// NameEnv is x-daemonless.name_env: what fjord fills with the app's
	// names when a names provider gives it some.
	NameEnv map[string]string `yaml:"name_env,omitempty"`
}

type xfHealth struct {
	Type           string `yaml:"type"`
	Port           int    `yaml:"port"`
	Path           string `yaml:"path,omitempty"`
	HTTPS          bool   `yaml:"https,omitempty"`
	StartupSeconds int    `yaml:"startup_seconds,omitempty"`
}

type xfResources struct {
	MinMemory         string `yaml:"min_memory,omitempty"`
	RecommendedMemory string `yaml:"recommended_memory,omitempty"`
	MinCPUs           int    `yaml:"min_cpus,omitempty"`
	ShmSize           string `yaml:"shm_size,omitempty"`
}

type xFjord struct {
	Version   string         `yaml:"version"`
	Info      info           `yaml:"info"`
	Variables []variable     `yaml:"variables"`
	Variants  []variant      `yaml:"variants,omitempty"`
	Appjail   *appjailBundle `yaml:"appjail,omitempty"` // dbuild-rendered director bundle; nil when appjail: false
	// Networking is x-daemonless.networking, unchanged. An app knows which of
	// its services serves and which are its database; whoever installs it does
	// not, and should not have to say.
	Networking map[string]string `yaml:"networking,omitempty"`
	Hostnames  map[string]string `yaml:"hostnames,omitempty"`
	// Choices are the stack's x-daemonless.choices as dbuild resolves them;
	// the compose above is the default answer, and each option says what to
	// add, drop, set and ask for.
	Choices []choice `yaml:"choices,omitempty"`
	// Login is how to sign in to the app, for the stack page to show.
	Login *login `yaml:"login,omitempty"`
	// Provides is x-daemonless.provides, unchanged.
	Provides map[string]any `yaml:"provides,omitempty"`
	// Requires is x-daemonless.requires, normalized.
	Requires []string `yaml:"requires,omitempty"`
	// Hardware is x-daemonless.hardware, normalized.
	Hardware *hardware `yaml:"hardware,omitempty"`
	// Health is the structured readiness probe derived from cit.*.
	Health *xfHealth `yaml:"health,omitempty"`
	// Resources is x-daemonless.resources, normalized.
	Resources *xfResources `yaml:"resources,omitempty"`
	// MinCatalogVersion is the minimum fjord catalog schema version required
	// to consume this manifest (omitted when 0.1).
	MinCatalogVersion string `yaml:"min_catalog_version,omitempty"`
}

// hardware declares optional or required host device intent (x-fjord.hardware).
type hardware struct {
	GPU *gpuConfig `yaml:"gpu,omitempty"`
}

// gpuConfig declares how an app uses a host GPU (render nodes only).
type gpuConfig struct {
	Mode     string            `yaml:"mode,omitempty"`
	API      []string          `yaml:"api,omitempty"`
	Vendors  []string          `yaml:"vendors,omitempty"`
	Reason   string            `yaml:"reason,omitempty"`
	Hint     string            `yaml:"hint,omitempty"`
	Env      map[string]string `yaml:"env,omitempty"`
	Services []string          `yaml:"services,omitempty"`
}

var validEnvNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func validEnvName(s string) bool {
	return validEnvNameRe.MatchString(s)
}

func cleanHardware(h *hardware) (*hardware, error) {
	if h == nil || h.GPU == nil {
		return nil, nil
	}
	g := *h.GPU
	g.Mode = strings.ToLower(strings.TrimSpace(g.Mode))
	if g.Mode == "" {
		g.Mode = "optional"
	}
	switch g.Mode {
	case "optional", "required":
	default:
		return nil, fmt.Errorf("hardware.gpu.mode: %q must be optional or required", g.Mode)
	}
	if len(g.Env) == 0 {
		g.Env = nil
	} else {
		keys := make([]string, 0, len(g.Env))
		for k := range g.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !validEnvName(k) {
				return nil, fmt.Errorf("hardware.gpu.env: %q is not a valid environment variable name", k)
			}
		}
	}
	g.Reason = strings.TrimSpace(g.Reason)
	g.Hint = strings.TrimSpace(g.Hint)
	g.Services = cleanRequires(g.Services)
	g.API = cleanRequires(g.API)
	lowerVendors := make([]string, len(g.Vendors))
	for i, v := range g.Vendors {
		lowerVendors[i] = strings.ToLower(v)
	}
	g.Vendors = cleanRequires(lowerVendors)
	return &hardware{GPU: &g}, nil
}

func parseCatalogVersion(v string) (int, int, bool) {
	parts := strings.Split(strings.TrimSpace(v), ".")
	if len(parts) != 2 {
		return 0, 0, false
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || maj < 0 || min < 0 {
		return 0, 0, false
	}
	return maj, min, true
}

func compareCatalogVersion(a, b string) int {
	aMaj, aMin, aOK := parseCatalogVersion(a)
	bMaj, bMin, bOK := parseCatalogVersion(b)
	if !aOK && !bOK {
		return 0
	}
	if !aOK {
		return -1
	}
	if !bOK {
		return 1
	}
	if aMaj != bMaj {
		if aMaj < bMaj {
			return -1
		}
		return 1
	}
	if aMin != bMin {
		if aMin < bMin {
			return -1
		}
		return 1
	}
	return 0
}

func minCatalogVersion(explicit string, requires []string, hw *hardware) string {
	ver := ""
	if len(requires) > 0 || (hw != nil && hw.GPU != nil && hw.GPU.Mode == "required") {
		ver = "0.2"
	}
	if s := strings.TrimSpace(explicit); s != "" {
		if _, _, ok := parseCatalogVersion(s); ok {
			if ver == "" || compareCatalogVersion(s, ver) > 0 {
				ver = s
			}
		}
	}
	if ver == "0.1" {
		return ""
	}
	return ver
}

func cleanRequires(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	var out []string
	for _, item := range raw {
		s := strings.TrimSpace(item)
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// login is x-fjord.login. User and Password are each a ${VAR} fjord fills
// from the stack's .env (a password fjord made up at install) or a literal:
// the app's own default, which the page says to change.
type login struct {
	User     string `yaml:"user,omitempty"`
	Password string `yaml:"password,omitempty"`
	Note     string `yaml:"note,omitempty"`
}

// appVersions holds an app's per-variant versions from a versions file, in
// either the simple channel form ({pkg, pkg-latest, upstream}) or the
// multi-version form ({variants: {<ver>: {pkg, pkg-latest}}}).
type appVersions struct {
	simple map[string]string
	multi  map[string]map[string]string
	exact  map[string]string
}

// forVariant resolves a build variant tag to its version ("" if unknown). The
// channel/version scheme is the only place that knows the versions-file layout.
func (av *appVersions) forVariant(tag string) string {
	if av == nil {
		return ""
	}
	if av.exact != nil {
		if v := av.exact[tag]; v != "" {
			return v
		}
	}
	if av.simple != nil {
		if tag == "latest" {
			return av.simple["upstream"]
		}
		return av.simple[tag] // "pkg" / "pkg-latest" match directly
	}
	ver, channel := tag, "pkg"
	for _, suf := range []string{"-pkg-latest", "-pkg"} {
		if strings.HasSuffix(tag, suf) {
			ver, channel = strings.TrimSuffix(tag, suf), strings.TrimPrefix(suf, "-")
			break
		}
	}
	if m, ok := av.multi[ver]; ok {
		return m[channel]
	}
	return ""
}

// canonicalCategory collapses known duplicate category names so consumers
// see a consistent taxonomy across catalogs.
func canonicalCategory(cat string) string {
	switch strings.TrimSpace(cat) {
	case "Networking":
		return "Network"
	case "Media & Photos":
		return "Photos & Media"
	case "Productivity & Docs":
		return "Productivity"
	default:
		return strings.TrimSpace(cat)
	}
}

func isDeprecated(v any) bool {
	if v == nil {
		return false
	}
	switch x := v.(type) {
	case bool:
		return x
	case string:
		s := strings.TrimSpace(x)
		return s != "" && !strings.EqualFold(s, "false")
	default:
		return true
	}
}

var secretRe = regexp.MustCompile(`(?i)(password|secret|token|_key$|apikey)`)

// isSecret names a secret by its variable's name. A _FILE variable is the
// path to one (lldap's LLDAP_JWT_SECRET_FILE), typed as a string.
func isSecret(name string) bool {
	return secretRe.MatchString(name) && !strings.HasSuffix(strings.ToUpper(name), "_FILE")
}

// derived is what one app yields: the rendered manifest YAML plus the fields
// the catalog.json entry needs. logoSrc, if set, is a repo logo file the caller
// should copy into the catalog icons dir.
type derived struct {
	manifestYAML string
	xf           xFjord
	arches       []string  // OCI arch names the image is built for
	os           []string  // OS the image runs on, when more than its catalog's
	parts        []catPart // stack parts (repos with class: part)
	logoSrc      string
	imageRepo    string // the service image without its tag, e.g. ghcr.io/x/radarr
	serviceCount int
	license      string
	repoURL      string
	tags         []string
}

var (
	ociLicenseLabelRe = regexp.MustCompile(`org\.opencontainers\.image\.licenses="([^"]+)"`)
	ociSourceLabelRe  = regexp.MustCompile(`org\.opencontainers\.image\.source="([^"]+)"`)
)

func resolveRepoLicense(repoDir, explicit string) string {
	s := strings.TrimSpace(explicit)
	if s != "" && !strings.EqualFold(s, "UNKNOWN") && !strings.Contains(s, "{{") {
		return s
	}
	for _, name := range []string{"Containerfile", "Containerfile.pkg", "Containerfile.j2", "Containerfile.pkg.j2"} {
		b, err := os.ReadFile(filepath.Join(repoDir, name))
		if err != nil {
			continue
		}
		if m := ociLicenseLabelRe.FindSubmatch(b); m != nil {
			cand := strings.TrimSpace(string(m[1]))
			if cand != "" && !strings.EqualFold(cand, "UNKNOWN") && !strings.Contains(cand, "{{") {
				return cand
			}
		}
	}
	return ""
}

func resolveRepoURL(repoDir, explicit string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	for _, name := range []string{"Containerfile", "Containerfile.pkg", "Containerfile.j2", "Containerfile.pkg.j2"} {
		b, err := os.ReadFile(filepath.Join(repoDir, name))
		if err != nil {
			continue
		}
		if m := ociSourceLabelRe.FindSubmatch(b); m != nil {
			if cand := strings.TrimSpace(string(m[1])); cand != "" && !strings.Contains(cand, "{{") {
				return cand
			}
		}
	}
	return ""
}

func cleanTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, t := range tags {
		t = strings.ToLower(strings.TrimSpace(t))
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

func cleanResources(r *xfResources) *xfResources {
	if r == nil {
		return nil
	}
	out := xfResources{
		MinMemory:         strings.TrimSpace(r.MinMemory),
		RecommendedMemory: strings.TrimSpace(r.RecommendedMemory),
		MinCPUs:           r.MinCPUs,
		ShmSize:           strings.TrimSpace(r.ShmSize),
	}
	if out.MinCPUs < 0 {
		out.MinCPUs = 0
	}
	if out.MinMemory == "" && out.RecommendedMemory == "" && out.MinCPUs == 0 && out.ShmSize == "" {
		return nil
	}
	return &out
}

func deriveHealth(cfg imageConfig, hasWeb bool) *xfHealth {
	if cfg.Cit.Port <= 0 || cfg.Cit.Port > 65535 {
		return nil
	}
	mode := strings.ToLower(strings.TrimSpace(cfg.Cit.Mode))
	switch mode {
	case "shell", "command", "none":
		return nil
	}
	h := &xfHealth{Port: cfg.Cit.Port}
	if cfg.Cit.Wait > 0 {
		h.StartupSeconds = cfg.Cit.Wait
	}
	if mode == "port" && cfg.Cit.Health == "" && !cfg.Cit.Https {
		h.Type = "tcp"
		return h
	}
	if mode == "health" || mode == "screenshot" || cfg.Cit.Health != "" || cfg.Cit.Https || hasWeb {
		h.Type = "http"
		h.Path = firstNonEmpty(strings.TrimSpace(cfg.Cit.Health), "/")
		h.HTTPS = cfg.Cit.Https
		return h
	}
	h.Type = "tcp"
	return h
}

func parsePortInt(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 1 || n > 65535 {
		return 0
	}
	return n
}

// setWebEndpoint stamps info.web_port/web_https from the image's cit config --
// the same port + https flag dbuild tests against, never guessed from port
// numbers. "Has a web UI" mirrors dbuild's _resolve_mode: an explicit
// screenshot/health mode, the https flag, or (mode unset) auto-detect via a
// committed baseline screenshot or an HTTP health path. Bare port mode is a
// TCP check (databases), not a web UI. A WEB_PORT variable wins over cit.port
// so the wizard's choice is reflected.
func setWebEndpoint(xf *xFjord, cfg imageConfig, repoDir string) {
	webby := cfg.Cit.Https || cfg.Cit.Mode == "screenshot" || cfg.Cit.Mode == "health"
	if !webby && cfg.Cit.Mode == "" {
		baselines, _ := filepath.Glob(filepath.Join(repoDir, ".daemonless", "baseline*.png"))
		webby = len(baselines) > 0 || cfg.Cit.Health != ""
	}
	if !webby {
		return
	}
	if hasVar(xf.Variables, "WEB_PORT") {
		xf.Info.WebPort = "${WEB_PORT}"
	} else if cfg.Cit.Port > 0 {
		xf.Info.WebPort = fmt.Sprint(cfg.Cit.Port)
	}
	xf.Info.WebHTTPS = cfg.Cit.Https
}

// resolveIcon prefers the app's own .daemonless/logo.svg|png (real logo, self
// hosted), falling back to an Iconify URL for the :material-*: / :simple-*:
// token. Returns the icon URL and, if a repo logo was found, its source path.
func resolveIcon(repoDir, id, token string) (url, logoSrc string) {
	for _, ext := range []string{"svg", "png"} {
		p := filepath.Join(repoDir, ".daemonless", "logo."+ext)
		if _, err := os.Stat(p); err == nil {
			return "icons/" + id + "." + ext, p
		}
	}
	return iconifyURL(token), ""
}

// iconifyURL maps a mkdocs-material icon token to an Iconify SVG URL, tinted
// light for the dark UI. ":material-movie:" -> mdi:movie, ":simple-x:" ->
// simple-icons:x. Unknown prefixes yield "" (UI shows a letter placeholder).
func iconifyURL(token string) string {
	t := strings.Trim(token, ": ")
	set, name, ok := strings.Cut(t, "-")
	if !ok {
		return ""
	}
	prefix := map[string]string{"material": "mdi", "simple": "simple-icons"}[set]
	if prefix == "" {
		return ""
	}
	return fmt.Sprintf("https://api.iconify.design/%s:%s.svg?color=%%23cbd5e1", prefix, name)
}

// archesOf is the OCI architecture list an image is built for, from the repo
// config's `build.architectures` (dbuild's FreeBSD spelling "aarch64" mapped
// to OCI "arm64"). Absent means amd64 only, which is dbuild's own default.
func archesOf(cfg imageConfig) []string {
	if len(cfg.Build.Architectures) == 0 {
		return []string{"amd64"}
	}
	out := make([]string, 0, len(cfg.Build.Architectures))
	for _, a := range cfg.Build.Architectures {
		switch a {
		case "aarch64":
			a = "arm64"
		case "x86_64":
			a = "amd64"
		}
		out = append(out, a)
	}
	return out
}

// deriveManifest turns an app's compose.yaml + config.yaml into an x-fjord
// manifest. It returns an error (for log-and-skip) on anything it won't handle:
// missing services, multi-service, excluded, etc.
func deriveManifest(composeBytes, configBytes []byte, repoDir, id string, av *appVersions) (*derived, error) {
	var cfg imageConfig
	_ = yaml.Unmarshal(configBytes, &cfg) // config is optional/best-effort
	if cfg.Fjord.Exclude {
		return nil, fmt.Errorf("fjord.exclude=true")
	}

	// Typed metadata pass.
	var meta struct {
		Name        string         `yaml:"name"`
		XDaemonless xDaemonless    `yaml:"x-daemonless"`
		Services    map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(composeBytes, &meta); err != nil {
		return nil, fmt.Errorf("parse compose: %w", err)
	}
	if len(meta.Services) == 0 {
		return nil, fmt.Errorf("no services")
	}
	// A tool that runs and exits (jellyfin-ffmpeg) or an image only built
	// FROM (base, node) is not something to install from a store: no port,
	// nothing to keep running, nothing to open. Nor is a part of a stack
	// (immich-server): alone it crash-loops looking for the rest.
	if isDeprecated(meta.XDaemonless.Deprecated) {
		return nil, fmt.Errorf("deprecated")
	}
	if c := meta.XDaemonless.Class; c == "cli" || c == "base" || c == "part" {
		return nil, fmt.Errorf("class %s: a tool, a base image or a part of a stack, not an app", c)
	}
	// Multi-service composes are derived by collecting their ${VARS}, never
	// rewriting -- which needs the author to have variabilized them and
	// shipped an example.env with the defaults. That file is the signal; NOT
	// x-daemonless `type: stack`, which is dbuild's "this repo builds no image"
	// flag (immich) and must not be set on an image repo that happens to
	// ship a sidecar.
	// A one-service compose with an example.env still takes the single-image
	// variabilizing path below (vikunja ships one for its database choice).
	if meta.XDaemonless.Type == "stack" || (len(meta.Services) > 1 && fileExists(filepath.Join(repoDir, "example.env"))) {
		return deriveStackManifest(composeBytes, meta.XDaemonless, cfg, repoDir, id, av)
	}
	if len(meta.Services) > 1 {
		// The example.env is the signal (above); naming type: stack here sent
		// erpnext's fix the wrong way.
		return nil, fmt.Errorf("multi-service (%d) without an example.env: put the stack's variables in ${VARS} and ship their defaults there", len(meta.Services))
	}

	// Node pass for the ${VAR} rewrite.
	var doc yaml.Node
	if err := yaml.Unmarshal(composeBytes, &doc); err != nil {
		return nil, fmt.Errorf("parse compose node: %w", err)
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("compose is not a mapping")
	}
	root := doc.Content[0]

	// Read docs labels tolerantly, then strip x-daemonless from the output.
	envDocs, volDocs, portDocs := parseDocs(mapGet(mapGet(root, "x-daemonless"), "docs"), id)
	root.Content = dropKey(root.Content, "x-daemonless")

	services := mapGet(root, "services")
	svcName, svcNode := firstChild(services)
	if svcNode == nil {
		return nil, fmt.Errorf("service node missing")
	}
	_ = svcName

	xd := meta.XDaemonless
	if xd.Title == "" {
		return nil, fmt.Errorf("no x-daemonless.title (not a catalog app)")
	}
	webPort, webDisabled, webHTTPS, err := parseComposeWeb(xd.WebPort, xd.WebHTTPS)
	if err != nil {
		return nil, err
	}
	webContainerPort := ""
	if !webDisabled && webPort != "" && !strings.HasPrefix(webPort, "${") {
		webContainerPort = webPort
	} else if cfg.Cit.Port > 0 {
		webContainerPort = fmt.Sprint(cfg.Cit.Port)
	}
	// Image repo comes from the compose itself -- no registry is assumed.
	imageRepo := ""
	if img := mapGet(svcNode, "image"); img != nil && img.Kind == yaml.ScalarNode {
		imageRepo = repoOf(img.Value)
	}
	var vars []variable

	// ports -> WEB_PORT / PORT_<c>
	matchedWebContPort := 0
	if ports := mapGet(svcNode, "ports"); ports != nil && ports.Kind == yaml.SequenceNode {
		for i, item := range ports.Content {
			// Only short-form scalar ports ("15630:15630") are variabilized.
			// Long-form ({published, target}) entries have no scalar Value --
			// leave them literal rather than stamping !!str on a mapping node,
			// which produces invalid YAML.
			if item.Kind != yaml.ScalarNode {
				continue
			}
			host, cont := splitColon2(item.Value)
			if cont == "" {
				cont = host // "7878" form -> same
			}
			// Split the protocol off the container port: a variable name can't
			// contain '/' ("${PORT_53/udp}" is bash substitution syntax, not a
			// lookup), and the protocol belongs only on the container side of the
			// mapping (once). "3478/udp" -> num 3478, proto udp -> PORT_3478_UDP.
			num, proto := cont, ""
			if s := strings.IndexByte(cont, '/'); s >= 0 {
				num, proto = cont[:s], cont[s+1:]
			}
			name := "PORT_" + num
			if proto != "" && proto != "tcp" {
				name += "_" + strings.ToUpper(proto)
			}
			if (webContainerPort != "" && num == webContainerPort) || (webContainerPort == "" && i == 0) {
				name = "WEB_PORT"
				if matchedWebContPort == 0 {
					matchedWebContPort = parsePortInt(num)
				}
			}
			label := "Port"
			if d, ok := portDocs[cont]; ok { // docs keyed "67/udp"
				label = d
			} else if d, ok := portDocs[num]; ok {
				label = d
			}
			def := host // host-side port number, without any protocol
			if s := strings.IndexByte(def, '/'); s >= 0 {
				def = def[:s]
			}
			// A port the image documents as "(optional)" (an HTTPS listener
			// nobody configured, a stats page) may be left blank: fjord then
			// drops that publish line instead of failing on "${VAR}:443".
			optional := strings.Contains(strings.ToLower(label), "(optional)")
			vars = append(vars, variable{Name: name, Label: label, Type: "port", Default: def, Optional: optional})
			setScalar(item, fmt.Sprintf("${%s}:%s", name, cont), true)
		}
	}

	// volumes -> managed datasets (auto-provisioned by fjord) or host paths.
	// A volume is "managed storage" when its host side is relative or under the
	// /containers convention -- fjord owns the location, so it becomes a
	// zfs_dataset the user never has to fill. A host side that points at a real
	// system path (/etc/resolv.conf, /mnt/media, ...) stays a user-supplied
	// path. /config keeps its canonical CONFIG_DATA name for continuity.
	if vols := mapGet(svcNode, "volumes"); vols != nil && vols.Kind == yaml.SequenceNode {
		used := map[string]bool{}
		for _, item := range vols.Content {
			host, cont, opts := splitVolume(item.Value)
			if cont == "" {
				continue
			}
			// Fixed host system files stay literal binds: they're not user
			// config, and their names ("resolv.conf") don't form valid env vars.
			// The engines mount (podman) or skip (appjail) them directly.
			if cont == "/etc/resolv.conf" || cont == "/etc/localtime" {
				continue
			}
			base := envName(filepath.Base(cont))
			managed := host == "" || !filepath.IsAbs(host) || strings.HasPrefix(host, "/containers/") || strings.HasPrefix(host, "/path/to/containers/")
			v := variable{Default: host}
			switch {
			case cont == "/config":
				v.Name = "CONFIG_DATA"
				v.Type = "zfs_dataset"
				v.Default = "config"
				v.HostPermissions = &hostPerms{Uid: 1000, Gid: 1000, Mode: "755"}
			case managed:
				v.Name = base + "_DATA"
				v.Type = "zfs_dataset"
				v.Default = strings.ToLower(base)
				v.HostPermissions = &hostPerms{Uid: 1000, Gid: 1000, Mode: "755"}
			default:
				v.Name = base + "_PATH"
				v.Type = "path"
				v.Default = ""
			}
			// Two folders named alike (searxng's /var/cache/searxng and
			// /usr/local/etc/searxng) would share one variable, and so one
			// folder: the second takes its parent's name too.
			if used[v.Name] {
				parent := envName(filepath.Base(filepath.Dir(cont)))
				v.Name = parent + "_" + v.Name
				if v.Default != "" {
					v.Default = strings.ToLower(parent) + "-" + v.Default
				}
			}
			used[v.Name] = true
			if d, ok := volDocs[cont]; ok {
				v.Label = d.Desc
				v.Hint = d.Hint
				v.Placeholder = d.Placeholder
				v.WorkloadProfile = d.WorkloadProfile
				v.Optional = d.Optional
				v.Level = d.Level
			}
			vars = append(vars, v)
			target := "${" + v.Name + "}:" + cont
			if opts != "" {
				target += ":" + opts
			}
			setScalar(item, target, true)
		}
	}

	// environment -> KEY=${KEY}. Compose allows both the array form
	// ("- KEY=val") and the mapping form ("KEY: val"); variabilize either.
	if env := mapGet(svcNode, "environment"); env != nil {
		addEnvVar := func(key, val string) {
			d := envDocs[key]
			// A compose fallback (${VAR:-x}) means the service runs without a
			// value, so the wizard must not demand one -- the same reading the
			// stack path gives it. vikunja's database variables are all of
			// this kind, and read as required they blocked every install.
			optional := d.Optional || strings.Contains(val, ":-")
			dflt := composeDefault(val)
			typ := "string"
			if isSecret(key) && !isBoolDefault(dflt) {
				typ = "secret"
			}
			v := variable{Name: key, Label: d.Desc, Type: typ, Default: dflt, Optional: optional, Level: d.Level}
			applyDocType(&v, d)
			if v.Type == "secret" {
				// An example everyone would share ("changeme", n8n's
				// "your-encryption-key-here"): fjord makes the secret up, or
				// asks for one only its owner has.
				v.Default = ""
			}
			v.Generate = givenFlag(v.Type, d)
			v.Format = secretFormat(v.Type, d)
			vars = append(vars, v)
		}
		switch env.Kind {
		case yaml.SequenceNode:
			for _, item := range env.Content {
				key, val := splitEq(item.Value)
				if key == "" {
					continue
				}
				addEnvVar(key, val)
				setScalar(item, key+"=${"+key+"}", false)
			}
		case yaml.MappingNode:
			for i := 0; i+1 < len(env.Content); i += 2 {
				keyNode, valNode := env.Content[i], env.Content[i+1]
				if valNode.Kind != yaml.ScalarNode || keyNode.Value == "" {
					continue
				}
				addEnvVar(keyNode.Value, valNode.Value)
				setScalar(valNode, "${"+keyNode.Value+"}", true)
			}
		}
	}

	// Assemble x-fjord. Each variant carries its own version; the app-level
	// version is just the default variant's, for the store card.
	variants := deriveVariants(cfg, av)
	appVer := ""
	for _, v := range variants {
		if v.Default {
			appVer = v.Version
			break
		}
	}
	if appVer == "" && len(variants) > 0 {
		appVer = variants[0].Version
	}

	iconURL, logoSrc := resolveIcon(repoDir, id, xd.Icon)
	reqs := cleanRequires(xd.Requires)
	hw, err := cleanHardware(xd.Hardware)
	if err != nil {
		return nil, err
	}
	xf := xFjord{
		Version: "0.1",
		// Straight through: fjord resolves "default" and "private" at install,
		// because only it knows which network the install was told to use.
		Networking:        xd.Networking,
		Hostnames:         xd.Hostnames,
		Provides:          xd.Provides,
		Requires:          reqs,
		Hardware:          hw,
		Resources:         cleanResources(xd.Resources),
		MinCatalogVersion: minCatalogVersion(xd.Fjord.MinCatalogVersion, reqs, hw),
		Info: info{
			// The id is the repo dir: it names the manifest + icon files and is
			// what consumers dedupe on. A compose `name:` that differs (opencloud-
			// radicale's "radicale") must not leak into it.
			ID:          id,
			Name:        firstNonEmpty(xd.Title, id),
			Description: xd.Description,
			Notes:       strings.TrimSpace(xd.Fjord.Notes),
			Category:    canonicalCategory(xd.Category),
			UpstreamURL: xd.UpstreamURL,
			WebURL:      xd.WebURL,
			OwnOrigin:   xd.OwnOrigin,
			Class:       "service",
			Icon:        iconURL,
			Version:     appVer,
			NameEnv:     xd.NameEnv,
		},
		Variables: vars,
		Variants:  variants,
	}
	setWebEndpoint(&xf, cfg, repoDir)
	if webDisabled || webPort != "" || webHTTPS != nil {
		applyComposeWeb(&xf, webPort, webDisabled, webHTTPS)
	}
	if xf.Info.WebPort != "" {
		if matchedWebContPort > 0 {
			xf.Info.WebContainerPort = matchedWebContPort
		} else if p := parsePortInt(webContainerPort); p > 0 {
			xf.Info.WebContainerPort = p
		}
	}
	xf.Health = deriveHealth(cfg, xf.Info.WebPort != "")
	if cs, err := renderChoices(repoDir); err != nil {
		fmt.Fprintf(os.Stderr, "warning: %s: choices skipped: %v\n", id, err)
	} else if len(cs) > 0 {
		xf.Choices = cs
	}
	if xd.Login != nil {
		if err := applyComposeLogin(&xf, xd.Login); err != nil {
			fmt.Fprintf(os.Stderr, "warning: %s: %v\n", id, err)
		}
	}
	if len(cfg.Build.Architectures) > 0 {
		xf.Info.OnlyForArchs = cfg.Build.Architectures
	}

	// AppJail deploy bundle (dbuild-rendered). Fail-soft: a bundle hiccup on
	// one app must not drop the app from the catalog.
	if bundle, err := renderAppjailBundle(repoDir); err != nil {
		fmt.Fprintf(os.Stderr, "warning: %s: appjail bundle skipped: %v\n", id, err)
	} else if bundle != nil {
		xf.Appjail = bundle
	}

	// Attach x-fjord to the compose root and marshal. The MANIFEST copy drops
	// version fields (catalog.json carries them): versions bump on every
	// release, and version-free manifests stay byte-stable across bumps --
	// smaller diffs, better caching.
	mxf := xf
	mxf.Info.Version = ""
	mxf.Variants = make([]variant, len(xf.Variants))
	for i, v := range xf.Variants {
		v.Version = ""
		mxf.Variants[i] = v
	}
	xfNode, err := toNode(mxf)
	if err != nil {
		return nil, err
	}
	root.Content = append(root.Content, scalarNode("x-fjord"), xfNode)

	out, err := marshalNode(root)
	if err != nil {
		return nil, err
	}
	return &derived{
		manifestYAML: out,
		xf:           xf,
		arches:       archesOf(cfg),
		os:           osOf(repoDir),
		logoSrc:      logoSrc,
		imageRepo:    imageRepo,
		serviceCount: 1,
		license:      resolveRepoLicense(repoDir, xd.License),
		repoURL:      resolveRepoURL(repoDir, xd.RepoURL),
		tags:         cleanTags(xd.Tags),
	}, nil
}

// osOf is ["freebsd", "linux"] for a repo with a Containerfile.linux: dbuild's
// build-linux job puts a Linux image under the same tag. nil = the catalog's.
func osOf(repoDir string) []string {
	if fileExists(filepath.Join(repoDir, "Containerfile.linux")) {
		return []string{"freebsd", "linux"}
	}
	return nil
}

func deriveVariants(cfg imageConfig, av *appVersions) []variant {
	canned := map[string]string{
		"latest":     "Latest",
		"pkg":        "FreeBSD quarterly packages",
		"pkg-latest": "FreeBSD latest packages",
	}
	var out []variant
	for _, v := range cfg.Build.Variants {
		// Prefer a clean channel name: the canned label for known tags, then
		// the tag itself. tag_desc is a README blurb (often Markdown), so it's
		// only a last resort for custom tags, with its markup stripped.
		label := v.Tag
		if c, ok := canned[v.Tag]; ok {
			label = c
		} else if v.TagDesc != "" {
			label = stripMarkdown(firstSentence(v.TagDesc))
		}
		out = append(out, variant{ID: v.Tag, Label: label, Default: v.Default, Version: av.forVariant(v.Tag), Aliases: v.Aliases})
	}
	// No declared variants: the image implicitly publishes "latest". Synthesize
	// it so the app still gets a variant (and a version) in the catalog.
	if len(out) == 0 {
		out = append(out, variant{ID: "latest", Label: canned["latest"], Default: true, Version: av.forVariant("latest")})
	}
	// Config listed variants but marked none default: the first one is treated
	// as default everywhere else (app version, wizard pick) -- say so.
	hasDefault := false
	for _, v := range out {
		if v.Default {
			hasDefault = true
			break
		}
	}
	if !hasDefault {
		out[0].Default = true
	}
	return out
}
