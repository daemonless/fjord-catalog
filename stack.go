package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// varRefRe matches ${VAR} and ${VAR:-default} references in an authored compose.
var varRefRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)

// imageTagVarRe matches an image ref whose TAG is a variable:
// "ghcr.io/x/app:${APP_TAG}" or "...:${APP_TAG:-latest}".
var imageTagVarRe = regexp.MustCompile(`^([^$\s]+):\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-[^}]*)?\}$`)

// deriveStackManifest handles authored multi-service composes: pure multi-repo
// stacks (`x-daemonless.type: stack`) and image repos that bundle backing
// sidecars alongside an `example.env`. Unlike single-service composes, these
// are already variabilized with ${VARS} and an example.env -- so the compose
// passes through untouched (minus x-daemonless) and variables are collected,
// not invented:
//   - default: inline ${VAR:-def} wins, else the (uncommented) example.env value
//   - label:   x-daemonless docs.env, when present
//   - type:    secret by name; path when the var is a volume's host side; else string
//
// Pure stacks (`type: stack`) omit top-level variants because they span
// independent image repos. An image repo (`type != "stack"`) whose compose
// includes its own image alongside sidecars keeps `class: "service"` and its
// own build variants; fjord scopes tag selection strictly to that primary image
// repo so sidecars keep their pinned tags.
func deriveStackManifest(composeBytes []byte, xd xDaemonless, cfg imageConfig, repoDir, id string, av *appVersions) (*derived, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(composeBytes, &doc); err != nil {
		return nil, fmt.Errorf("parse compose node: %w", err)
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("compose is not a mapping")
	}
	root := doc.Content[0]
	envDocs, _, _ := parseDocs(mapGet(mapGet(root, "x-daemonless"), "docs"), id)
	root.Content = dropKey(root.Content, "x-daemonless")
	// A service behind a compose profile is a part the stack offers, not
	// part of the default install (immich's public proxy); fjord cannot
	// pick it yet, so it stays out of the manifest, variables included.
	dropProfiledServices(root)

	exampleEnv := parseExampleEnv(filepath.Join(repoDir, "example.env"))

	// Collect host-side volume variables (`${VAR}:/...` and `${VAR}/subpath:/...`),
	// locate the repo's own image (`ownRepo`) and any `class: part` sibling repos,
	// and inspect image tag variables (`image: repo:${VAR...}`).
	tagVarRepo := map[string]string{}
	pathVar := map[string]bool{}
	var parts []catPart
	seenPart := map[string]bool{}
	firstRepo, ownRepo := "", ""
	reposDir := filepath.Dir(repoDir)
	var imgNodes []*yaml.Node
	serviceCount := 0
	if services := mapGet(root, "services"); services != nil {
		for i := 1; i < len(services.Content); i += 2 {
			svc := services.Content[i]
			if svc.Kind != yaml.MappingNode {
				continue
			}
			serviceCount++
			if vols := mapGet(svc, "volumes"); vols != nil && vols.Kind == yaml.SequenceNode {
				for _, v := range vols.Content {
					if host, _, ok := strings.Cut(v.Value, ":/"); ok {
						for _, m := range varRefRe.FindAllStringSubmatch(host, -1) {
							pathVar[m[1]] = true
						}
					}
				}
			}
			img := mapGet(svc, "image")
			if img == nil || img.Kind != yaml.ScalarNode {
				continue
			}
			imgNodes = append(imgNodes, img)
			repo := repoOf(varRefRe.ReplaceAllString(img.Value, ""))
			if repo == "" {
				continue
			}
			if firstRepo == "" {
				firstRepo = repo
			}
			partID := filepath.Base(repo)
			if partID == id && ownRepo == "" {
				ownRepo = repo
			}
			if partID != id && !seenPart[partID] {
				if p, ok := readStackPart(reposDir, id, partID, repo); ok {
					seenPart[partID] = true
					parts = append(parts, p)
				}
			}
		}
	}

	primaryImage := xd.Type != "stack" && ownRepo != ""
	var variants []variant
	defaultTag := "latest"
	if primaryImage {
		if av == nil {
			av = loadSbomVersions(reposDir, []string{id})[id]
		}
		variants = deriveVariants(cfg, av)
		for _, v := range variants {
			if v.Default {
				defaultTag = v.ID
				break
			}
		}
	}
	for _, img := range imgNodes {
		if m := imageTagVarRe.FindStringSubmatch(img.Value); m != nil {
			if primaryImage && m[1] == ownRepo {
				// The primary app's version picker already drives ownRepo on
				// both Podman and AppJail; replace a hand-authored ${APP_TAG}
				// placeholder with the default variant tag so the wizard does
				// not show two version controls and AppJail's Makejail tag
				// sync matches ownRepo cleanly.
				img.Value = ownRepo + ":" + defaultTag
				img.Style = 0
				continue
			}
			tagVarRepo[m[2]] = m[1]
		}
	}

	// Variables come from the compose, not its comments: sparkyfitness's
	// "Tag in a ${VAR} so ..." became a required variable named VAR.
	scanText, err := marshalNode(withoutComments(root))
	if err != nil {
		return nil, err
	}

	// Collect ${VAR} refs in order of first appearance.
	seen := map[string]bool{}
	var vars []variable
	for _, m := range varRefRe.FindAllStringSubmatch(scanText, -1) {
		name, inlineDef := m[1], m[2]
		if seen[name] {
			continue
		}
		seen[name] = true
		d := envDocs[name]
		// An inline ${VAR:-fallback} means the compose works without a value --
		// the variable is optional by construction.
		optional := strings.Contains(m[0], ":-") || d.Optional
		def := inlineDef
		if strings.Contains(def, "${") {
			// Nested fallback like ${A:-${B:-x}} -- leave the default empty so
			// the compose's own chain resolves at runtime (fjord's .env writer
			// skips empty values).
			def = ""
		}
		if def == "" {
			def = exampleEnv[name]
		}
		typ, imgRepo := "string", ""
		switch {
		case tagVarRepo[name] != "":
			typ, imgRepo = "image_tag", tagVarRepo[name]
		case name == "WEB_PORT":
			typ = "port"
		case isSecret(name) && !isBoolDefault(def):
			typ = "secret"
		case pathVar[name] || strings.Contains(scanText, "${"+name+"}:/"):
			typ = "path" // host side of a bind mount
		}
		v := variable{Name: name, Label: d.Desc, Type: typ, Default: def, Optional: optional, Level: d.Level, Image: imgRepo}
		applyDocType(&v, d)
		if v.Type == "secret" {
			// An example password in example.env or ${VAR:-password} is a
			// placeholder everyone would share; clear it and require one so
			// fjord makes a secret up, unless docs or a ${VAR:-${OTHER}} chain
			// says it is genuinely optional.
			v.Default = ""
			v.Optional = d.Optional || strings.Contains(inlineDef, "${")
		}
		v.Generate = givenFlag(v.Type, d)
		v.Format = secretFormat(v.Type, d)
		vars = append(vars, v)
	}

	// A stack's image and version come from its first part (weavestream-api,
	// immich-server) or its own service when the repo builds the app image
	// alongside sidecars (erpnext, sparkyfitness), never a database listed
	// ahead of the app.
	imageRepo := firstRepo
	appVer := stackVersion(reposDir, id, av)
	class := "stack"
	var appOS []string
	if primaryImage {
		class = "service"
		imageRepo = ownRepo
		appOS = osOf(repoDir)
		for _, v := range variants {
			if v.Default && v.Version != "" {
				appVer = v.Version
				break
			}
		}
		if appVer == "" && len(variants) > 0 && variants[0].Version != "" {
			appVer = variants[0].Version
		}
	} else if len(parts) > 0 {
		imageRepo = parts[0].Image
		if appVer == "" {
			appVer = stackVersion(reposDir, parts[0].ID, nil)
		}
	} else if ownRepo != "" {
		imageRepo = ownRepo
	}

	iconURL, logoSrc := resolveIcon(repoDir, id, xd.Icon)
	reqs := cleanRequires(xd.Requires)
	hw, err := cleanHardware(xd.Hardware)
	if err != nil {
		return nil, err
	}
	xf := xFjord{
		Version: "0.1",
		// A multi-service stack is exactly the case this exists for: it has a
		// service people open and several that are its plumbing, and only the
		// app knows which is which.
		Networking:        xd.Networking,
		Hostnames:         xd.Hostnames,
		Provides:          xd.Provides,
		Requires:          reqs,
		Hardware:          hw,
		Resources:         cleanResources(xd.Resources),
		MinCatalogVersion: minCatalogVersion(xd.Fjord.MinCatalogVersion, reqs, hw),
		Info: info{
			ID:          id,
			Name:        firstNonEmpty(xd.Title, id),
			Description: xd.Description,
			Notes:       strings.TrimSpace(xd.Fjord.Notes),
			Category:    canonicalCategory(xd.Category),
			UpstreamURL: xd.UpstreamURL,
			WebURL:      xd.WebURL,
			OwnOrigin:   xd.OwnOrigin,
			Class:       class,
			Icon:        iconURL,
			Version:     appVer,
			NameEnv:     xd.NameEnv,
		},
		Variables: vars,
		Variants:  variants,
	}
	webPort, webDisabled, webHTTPS, err := parseComposeWeb(xd.WebPort, xd.WebHTTPS)
	if err != nil {
		return nil, err
	}
	// Same web-endpoint rule as single-image apps, except when the stack's
	// public service explicitly declares ports: the compose is the source of
	// truth (a CIT test compose may use a different port, e.g. netbox 18080).
	setWebEndpoint(&xf, cfg, repoDir)
	if xf.Info.WebPort == "" || !hasVar(xf.Variables, "WEB_PORT") {
		if pub := stackPublishedPort(root, xd.Networking); pub != "" {
			xf.Info.WebPort = pub
		}
	}
	if webDisabled || webPort != "" || webHTTPS != nil {
		applyComposeWeb(&xf, webPort, webDisabled, webHTTPS)
	}
	if xf.Info.WebPort != "" {
		xf.Info.WebContainerPort = stackWebContainerPort(root, xd.Networking, webPort, cfg.Cit.Port)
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

	// AppJail bundle for multi-service stacks: an app that authored a full
	// appjail.director (immich) gets it emitted verbatim by dbuild. Fail-soft.
	if bundle, err := renderAppjailBundle(repoDir); err != nil {
		fmt.Fprintf(os.Stderr, "warning: %s: appjail bundle skipped: %v\n", id, err)
	} else if bundle != nil {
		xf.Appjail = bundle
	}

	mxf := xf
	mxf.Info.Version = ""
	if len(xf.Variants) > 0 {
		mxf.Variants = make([]variant, len(xf.Variants))
		for i, v := range xf.Variants {
			v.Version = ""
			mxf.Variants[i] = v
		}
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
	lic := resolveRepoLicense(repoDir, xd.License)
	if lic == "" && len(parts) > 0 {
		lic = resolveRepoLicense(filepath.Join(reposDir, parts[0].ID), "")
	}
	return &derived{
		manifestYAML: out,
		xf:           xf,
		arches:       archesOf(cfg),
		os:           appOS,
		parts:        parts,
		logoSrc:      logoSrc,
		imageRepo:    imageRepo,
		serviceCount: serviceCount,
		license:      lic,
		repoURL:      resolveRepoURL(repoDir, xd.RepoURL),
		tags:         cleanTags(xd.Tags),
	}, nil
}

// readStackPart inspects the sibling repo for a service's image and returns a
// catPart when that repo is a stack part (x-daemonless class: part, or
// part_of naming this stack).
func readStackPart(reposDir, stackID, partID, imageRepo string) (catPart, bool) {
	b, err := os.ReadFile(filepath.Join(reposDir, partID, "compose.yaml"))
	if err != nil {
		return catPart{}, false
	}
	var meta struct {
		XDaemonless xDaemonless `yaml:"x-daemonless"`
	}
	if yaml.Unmarshal(b, &meta) != nil {
		return catPart{}, false
	}
	xd := meta.XDaemonless
	if xd.PartOf != "" && xd.PartOf != stackID {
		return catPart{}, false
	}
	if xd.Class != "part" && xd.PartOf != stackID {
		return catPart{}, false
	}
	return catPart{
		ID:    partID,
		Name:  firstNonEmpty(xd.Title, partID),
		Image: imageRepo,
	}, true
}

// stackVersion resolves the default version for a stack's image repo from av
// or from the repo's own sbom.json.
func stackVersion(reposDir, id string, av *appVersions) string {
	if av == nil {
		av = loadSbomVersions(reposDir, []string{id})[id]
	}
	if av == nil {
		return ""
	}
	return firstNonEmpty(av.forVariant("latest"), av.forVariant("pkg"), av.forVariant("pkg-latest"))
}

// stackPublishedPort returns the host-side port declared on the stack's public
// service (the first service mapped to "default" in x-daemonless.networking,
// or the first service with ports when networking uses "*" or is unset).
// A ${VAR:-default} host port is normalized to ${VAR} to match WEB_PORT.
func stackPublishedPort(root *yaml.Node, networking map[string]string) string {
	services := mapGet(root, "services")
	if services == nil || services.Kind != yaml.MappingNode {
		return ""
	}
	var firstAny string
	for i := 0; i+1 < len(services.Content); i += 2 {
		name := services.Content[i].Value
		svc := services.Content[i+1]
		if svc.Kind != yaml.MappingNode {
			continue
		}
		ports := mapGet(svc, "ports")
		if ports == nil || ports.Kind != yaml.SequenceNode || len(ports.Content) == 0 {
			continue
		}
		p := parsePublishedPort(ports.Content[0])
		if p == "" {
			continue
		}
		if networking[name] == "default" {
			return p
		}
		if firstAny == "" {
			firstAny = p
		}
	}
	return firstAny
}

func parsePublishedPort(item *yaml.Node) string {
	var raw string
	switch item.Kind {
	case yaml.MappingNode:
		if pub := mapGet(item, "published"); pub != nil && pub.Kind == yaml.ScalarNode && strings.TrimSpace(pub.Value) != "" {
			raw = strings.TrimSpace(pub.Value)
		} else if tgt := mapGet(item, "target"); tgt != nil && tgt.Kind == yaml.ScalarNode {
			raw = strings.TrimSpace(tgt.Value)
		}
	case yaml.ScalarNode:
		s := strings.TrimSpace(item.Value)
		if idx := strings.IndexByte(s, '/'); idx >= 0 {
			s = s[:idx]
		}
		parts := splitPortColons(s)
		switch len(parts) {
		case 1:
			raw = parts[0]
		case 2:
			raw = parts[0]
		case 3:
			raw = parts[1]
		}
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if m := varRefRe.FindStringSubmatch(raw); m != nil && m[0] == raw {
		return "${" + m[1] + "}"
	}
	for _, r := range raw {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return raw
}

// splitPortColons splits a short-form port string on ':' outside ${...}.
func splitPortColons(s string) []string {
	var parts []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '$' && i+1 < len(s) && s[i+1] == '{' {
			depth++
			i++
			continue
		}
		if s[i] == '}' && depth > 0 {
			depth--
			continue
		}
		if s[i] == ':' && depth == 0 {
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func parseContainerPort(item *yaml.Node) int {
	var raw string
	switch item.Kind {
	case yaml.MappingNode:
		if tgt := mapGet(item, "target"); tgt != nil && tgt.Kind == yaml.ScalarNode {
			raw = strings.TrimSpace(tgt.Value)
		}
	case yaml.ScalarNode:
		s := strings.TrimSpace(item.Value)
		if idx := strings.IndexByte(s, '/'); idx >= 0 {
			s = s[:idx]
		}
		parts := splitPortColons(s)
		switch len(parts) {
		case 1:
			raw = parts[0]
		case 2:
			raw = parts[1]
		case 3:
			raw = parts[2]
		}
	}
	return parsePortInt(raw)
}

func stackWebContainerPort(root *yaml.Node, networking map[string]string, explicitWebPort string, citPort int) int {
	if p := parsePortInt(explicitWebPort); p > 0 {
		return p
	}
	services := mapGet(root, "services")
	if services != nil && services.Kind == yaml.MappingNode {
		firstAny := 0
		for i := 0; i+1 < len(services.Content); i += 2 {
			name := services.Content[i].Value
			svc := services.Content[i+1]
			if svc.Kind != yaml.MappingNode {
				continue
			}
			ports := mapGet(svc, "ports")
			if ports == nil || ports.Kind != yaml.SequenceNode || len(ports.Content) == 0 {
				continue
			}
			p := parseContainerPort(ports.Content[0])
			if p == 0 {
				continue
			}
			if networking[name] == "default" {
				return p
			}
			if firstAny == 0 {
				firstAny = p
			}
		}
		if firstAny > 0 {
			return firstAny
		}
	}
	if citPort > 0 && citPort <= 65535 {
		return citPort
	}
	return 0
}

// parseExampleEnv reads uncommented KEY=VALUE lines from an example.env.
// Missing file -> empty map.
func parseExampleEnv(path string) map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if eq := strings.IndexByte(line, '='); eq > 0 {
			val := strings.TrimSpace(line[eq+1:])
			if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
				val = val[1 : len(val)-1]
			}
			out[strings.TrimSpace(line[:eq])] = val
		}
	}
	return out
}

// dropProfiledServices removes every service that carries `profiles:` from
// the compose node, and the mentions of it in the others' depends_on lists.
func dropProfiledServices(root *yaml.Node) {
	services := mapGet(root, "services")
	if services == nil || services.Kind != yaml.MappingNode {
		return
	}
	gone := map[string]bool{}
	kept := make([]*yaml.Node, 0, len(services.Content))
	for i := 0; i+1 < len(services.Content); i += 2 {
		name, svc := services.Content[i], services.Content[i+1]
		if p := mapGet(svc, "profiles"); p != nil && (p.Kind == yaml.SequenceNode && len(p.Content) > 0) {
			gone[name.Value] = true
			continue
		}
		kept = append(kept, name, svc)
	}
	if len(gone) == 0 {
		return
	}
	services.Content = kept
	for i := 1; i < len(services.Content); i += 2 {
		dep := mapGet(services.Content[i], "depends_on")
		if dep == nil || dep.Kind != yaml.SequenceNode {
			continue
		}
		left := dep.Content[:0]
		for _, n := range dep.Content {
			if !gone[n.Value] {
				left = append(left, n)
			}
		}
		dep.Content = left
	}
}

// withoutComments returns a copy of n with every comment dropped.
func withoutComments(n *yaml.Node) *yaml.Node {
	c := *n
	c.HeadComment, c.LineComment, c.FootComment = "", "", ""
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, k := range n.Content {
		c.Content[i] = withoutComments(k)
	}
	return &c
}
