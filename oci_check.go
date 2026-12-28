package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

const ociManifestAccept = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"

type ociTagResult struct {
	Exists   bool
	Definite bool
	Err      error
}

type ociChecker struct {
	client  *http.Client
	checkFn func(ctx context.Context, imageRef string) ociTagResult

	mu     sync.Mutex
	tokens map[string]string
}

func newOCIChecker() *ociChecker {
	c := &ociChecker{
		client: baseTagsHTTPClient,
		tokens: map[string]string{},
	}
	c.checkFn = c.headManifest
	return c
}

// splitImageRef splits an OCI image reference into (registryHost, repoPath,
// tagOrDigest). Returns ok=false if the ref still contains unexpanded variables
// or has no concrete tag/digest.
func splitImageRef(ref string) (host, repo, tag string, ok bool) {
	s := strings.TrimSpace(ref)
	if s == "" || strings.Contains(s, "${") || strings.Contains(s, "$") {
		return "", "", "", false
	}
	var repoPart string
	if idx := strings.IndexByte(s, '@'); idx >= 0 {
		repoPart = s[:idx]
		tag = s[idx+1:]
	} else {
		lastSlash := strings.LastIndexByte(s, '/')
		lastColon := strings.LastIndexByte(s, ':')
		if lastColon > lastSlash {
			repoPart = s[:lastColon]
			tag = s[lastColon+1:]
		} else {
			repoPart = s
			tag = "latest"
		}
	}
	if repoPart == "" || tag == "" {
		return "", "", "", false
	}
	host, repo = splitRegistryImage(repoPart)
	if host == "" || repo == "" {
		return "", "", "", false
	}
	return host, repo, tag, true
}

func (c *ociChecker) getCachedToken(key string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tokens[key]
}

func (c *ociChecker) setCachedToken(key, tok string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tokens[key] = tok
}

func (c *ociChecker) headManifest(ctx context.Context, imageRef string) ociTagResult {
	host, repo, tag, ok := splitImageRef(imageRef)
	if !ok {
		return ociTagResult{Exists: true, Definite: false}
	}
	u := "https://" + host + "/v2/" + repo + "/manifests/" + tag
	cacheKey := host + "/" + repo

	doReq := func(method, tok string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", ociManifestAccept)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		return c.client.Do(req)
	}

	tok := c.getCachedToken(cacheKey)
	resp, err := doReq(http.MethodHead, tok)
	if err != nil {
		return ociTagResult{Exists: true, Definite: false, Err: err}
	}
	if resp.StatusCode == http.StatusUnauthorized {
		challenge := resp.Header.Get("WWW-Authenticate")
		resp.Body.Close()
		newTok, err := registryToken(ctx, challenge, repo)
		if err != nil {
			return ociTagResult{Exists: true, Definite: false, Err: err}
		}
		c.setCachedToken(cacheKey, newTok)
		tok = newTok
		resp, err = doReq(http.MethodHead, tok)
		if err != nil {
			return ociTagResult{Exists: true, Definite: false, Err: err}
		}
	}
	if resp.StatusCode == http.StatusMethodNotAllowed {
		resp.Body.Close()
		resp, err = doReq(http.MethodGet, tok)
		if err != nil {
			return ociTagResult{Exists: true, Definite: false, Err: err}
		}
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
	}()

	switch resp.StatusCode {
	case http.StatusOK:
		return ociTagResult{Exists: true, Definite: true}
	case http.StatusNotFound:
		return ociTagResult{Exists: false, Definite: true}
	default:
		// 429, 5xx, or unexpected 401/403: treat as transient/inconclusive so
		// registry hiccups never delete working apps from the catalog.
		return ociTagResult{Exists: true, Definite: false, Err: fmt.Errorf("%s: HTTP %d", imageRef, resp.StatusCode)}
	}
}

var composeVarDefaultRe = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*:-([^}]*)\}`)

func expandImageDefaults(image string) string {
	return composeVarDefaultRe.ReplaceAllString(strings.TrimSpace(image), "$1")
}

// extractStackImages parses service image references from a manifest YAML for
// pure stacks that do not declare top-level variants.
func extractStackImages(manifestYAML string) []string {
	var doc struct {
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(manifestYAML), &doc); err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, svc := range doc.Services {
		img := expandImageDefaults(svc.Image)
		if _, _, _, ok := splitImageRef(img); ok && !seen[img] {
			seen[img] = true
			out = append(out, img)
		}
	}
	return out
}

// pruneManifestVariants removes dropped variant IDs from x-fjord.variants in a
// manifest YAML and updates the default flag when the previous default was dropped.
func pruneManifestVariants(manifestYAML string, keptIDs map[string]bool, defaultID string) (string, error) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(manifestYAML), &root); err != nil {
		return "", err
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 {
		return manifestYAML, nil
	}
	xf := mappingValue(root.Content[0], "x-fjord")
	if xf == nil {
		return manifestYAML, nil
	}
	varsNode := mappingValue(xf, "variants")
	if varsNode == nil || varsNode.Kind != yaml.SequenceNode {
		return manifestYAML, nil
	}
	var kept []*yaml.Node
	for _, item := range varsNode.Content {
		idNode := mappingValue(item, "id")
		if idNode == nil || !keptIDs[idNode.Value] {
			continue
		}
		if defaultID != "" {
			if idNode.Value == defaultID {
				setMappingBool(item, "default", true)
			} else {
				deleteMappingKey(item, "default")
			}
		}
		kept = append(kept, item)
	}
	varsNode.Content = kept
	out, err := yaml.Marshal(&root)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func mappingValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func setMappingBool(m *yaml.Node, key string, val bool) {
	v := "false"
	if val {
		v = "true"
	}
	if existing := mappingValue(m, key); existing != nil {
		existing.Kind = yaml.ScalarNode
		existing.Tag = "!!bool"
		existing.Value = v
		return
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: v},
	)
}

func deleteMappingKey(m *yaml.Node, key string) {
	if m == nil || m.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

// filterVerifiedApps checks OCI image references across all derived apps in a
// bounded worker pool, dropping variants that return HTTP 404 and skipping any
// app with zero published images. Transient registry errors are treated as
// inconclusive so working apps are never dropped during outages.
func filterVerifiedApps(ctx context.Context, apps []*DerivedApp, checker *ociChecker) ([]*DerivedApp, []string) {
	if checker == nil {
		checker = newOCIChecker()
	}
	uniqueRefs := map[string]struct{}{}
	stackImgs := make([][]string, len(apps))
	for i, da := range apps {
		if len(da.Entry.Variants) > 0 {
			for _, v := range da.Entry.Variants {
				if _, _, _, ok := splitImageRef(v.Image); ok {
					uniqueRefs[v.Image] = struct{}{}
				}
			}
		} else {
			imgs := extractStackImages(da.ManifestYAML)
			stackImgs[i] = imgs
			for _, img := range imgs {
				uniqueRefs[img] = struct{}{}
			}
		}
	}

	results := make(map[string]ociTagResult, len(uniqueRefs))
	var resMu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	for ref := range uniqueRefs {
		wg.Add(1)
		go func(ref string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			r := checker.checkFn(rctx, ref)
			resMu.Lock()
			results[ref] = r
			resMu.Unlock()
		}(ref)
	}
	wg.Wait()

	transient := 0
	for _, r := range results {
		if r.Err != nil {
			transient++
		}
	}
	if transient > 0 {
		fmt.Fprintf(os.Stderr, "  warn oci-check: %d transient registry error(s); affected tags kept as inconclusive\n", transient)
	}

	var kept []*DerivedApp
	var dropped []string
	for i, da := range apps {
		if len(da.Entry.Variants) > 0 {
			var surviving []catVariant
			keptIDs := map[string]bool{}
			hasDefault := false
			for _, v := range da.Entry.Variants {
				r, checked := results[v.Image]
				if checked && r.Definite && !r.Exists {
					fmt.Fprintf(os.Stderr, "  oci-check drop %s variant %s (%s): 404\n", da.Entry.ID, v.ID, v.Image)
					continue
				}
				surviving = append(surviving, v)
				keptIDs[v.ID] = true
				if v.Default {
					hasDefault = true
				}
			}
			if len(surviving) == 0 {
				dropped = append(dropped, da.Entry.ID+": no published OCI tags found (404)")
				continue
			}
			if len(surviving) < len(da.Entry.Variants) {
				defaultID := ""
				if !hasDefault {
					surviving[0].Default = true
					defaultID = surviving[0].ID
					da.Entry.Image = surviving[0].Image
					da.Entry.Version = surviving[0].Version
				} else {
					for _, v := range surviving {
						if v.Default {
							defaultID = v.ID
							da.Entry.Image = v.Image
							da.Entry.Version = v.Version
							break
						}
					}
				}
				da.Entry.Variants = surviving
				if updated, err := pruneManifestVariants(da.ManifestYAML, keptIDs, defaultID); err == nil {
					da.ManifestYAML = updated
				}
			}
			kept = append(kept, da)
			continue
		}

		// Pure stack (no top-level variants): drop if any resolved service image is a definite 404.
		missingImg := ""
		for _, img := range stackImgs[i] {
			if r, ok := results[img]; ok && r.Definite && !r.Exists {
				missingImg = img
				break
			}
		}
		if missingImg != "" {
			dropped = append(dropped, fmt.Sprintf("%s: missing OCI image %s (404)", da.Entry.ID, missingImg))
			continue
		}
		kept = append(kept, da)
	}
	return kept, dropped
}
