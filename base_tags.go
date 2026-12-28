package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	fetchBaseTagsFn       = fetchBaseTags
	officialImagesBaseURL = "https://raw.githubusercontent.com/docker-library/official-images/HEAD/library/"
)

var baseTagsHTTPClient = &http.Client{
	Timeout: 20 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if len(via) > 0 && via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return errors.New("refusing redirect from https to non-https URL")
		}
		return nil
	},
}

// resolveBasesTags populates Tags for each BaseEntry concurrently so consumers
// (such as fjord's Create Jail wizard) can render clean version dropdowns from
// cached catalog.json in 0ms without hitting registries live on user networks.
func resolveBasesTags(ctx context.Context, bases []BaseEntry) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i := range bases {
		if len(bases[i].Tags) > 0 {
			bases[i].Tags = FilterBaseTags(bases[i].Tags, bases[i].DefaultTag)
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()

			raw, err := fetchBaseTagsFn(rctx, bases[i].Repo)
			if err != nil {
				fmt.Fprintf(os.Stderr, "  warn base %s (%s): tag lookup failed (%v), falling back to default tag\n", bases[i].ID, bases[i].Repo, err)
				if bases[i].DefaultTag != "" {
					bases[i].Tags = []string{bases[i].DefaultTag}
				} else {
					bases[i].Tags = []string{"latest"}
				}
				return
			}
			bases[i].Tags = FilterBaseTags(raw, bases[i].DefaultTag)
		}(i)
	}
	wg.Wait()
}

var (
	regLinkNextRe  = regexp.MustCompile(`<([^>]+)>\s*;[^,]*rel="?next"?`)
	regChallengeRe = regexp.MustCompile(`(\w+)="([^"]*)"`)
)

func fetchBaseTags(ctx context.Context, image string) ([]string, error) {
	if lib := officialLibraryName(image); lib != "" {
		if tags, err := fetchOfficialLibraryTags(ctx, lib); err == nil && len(tags) > 0 {
			return tags, nil
		}
	}
	return fetchRegistryTags(ctx, image)
}

func officialLibraryName(image string) string {
	host, repo := splitRegistryImage(image)
	if host == "registry-1.docker.io" && strings.HasPrefix(repo, "library/") {
		name := strings.TrimPrefix(repo, "library/")
		if name != "" && !strings.Contains(name, "/") {
			return name
		}
	}
	if host == "quay.io" && repo == "fedora/fedora" {
		return "fedora"
	}
	return ""
}

func fetchOfficialLibraryTags(ctx context.Context, lib string) ([]string, error) {
	u := strings.TrimRight(officialImagesBaseURL, "/") + "/" + url.PathEscape(lib)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := baseTagsHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("official-images %s: %s", lib, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	tags := parseOfficialLibraryTags(string(body))
	if len(tags) == 0 {
		return nil, fmt.Errorf("official-images %s: no tags found", lib)
	}
	return tags, nil
}

func isDevChannelToken(tok string) bool {
	t := strings.ToLower(strings.TrimSpace(tok))
	switch t {
	case "devel", "rawhide", "experimental", "unstable", "testing", "rc-buggy":
		return true
	}
	return strings.Contains(t, "kitten") || strings.Contains(t, "backports")
}

// parseOfficialLibraryTags extracts actively supported tags from a
// docker-library/official-images manifest. When a stanza represents an
// unreleased development channel (such as Ubuntu `27.04, tenacious, devel` or
// Fedora `46, rawhide`), numeric version aliases on that stanza are skipped so
// unreleased versions do not appear alongside stable releases.
func parseOfficialLibraryTags(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		var rest string
		switch {
		case strings.HasPrefix(line, "Tags:"):
			rest = strings.TrimPrefix(line, "Tags:")
		case strings.HasPrefix(line, "SharedTags:"):
			rest = strings.TrimPrefix(line, "SharedTags:")
		default:
			continue
		}
		parts := strings.Split(rest, ",")
		devStanza := false
		for _, p := range parts {
			if isDevChannelToken(p) {
				devStanza = true
				break
			}
		}
		for _, p := range parts {
			tok := strings.TrimSpace(p)
			if tok == "" || seen[tok] {
				continue
			}
			if devStanza && baseNumRe.MatchString(tok) {
				continue
			}
			seen[tok] = true
			out = append(out, tok)
		}
	}
	return out
}

func fetchRegistryTags(ctx context.Context, image string) ([]string, error) {
	host, repo := splitRegistryImage(image)
	if host == "" || repo == "" {
		return nil, fmt.Errorf("invalid image repo %q", image)
	}
	u := "https://" + host + "/v2/" + repo + "/tags/list?n=1000"
	var tags []string
	tok := ""
	for page := 0; u != "" && page < 50; page++ {
		body, hdr, nextTok, err := registryGetAuthed(ctx, u, repo, tok)
		if err != nil {
			return nil, err
		}
		tok = nextTok
		var out struct {
			Tags []string `json:"tags"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			return nil, fmt.Errorf("decode tags: %w", err)
		}
		tags = append(tags, out.Tags...)
		u = registryNextLink(u, hdr.Get("Link"))
	}
	return tags, nil
}

func splitRegistryImage(image string) (host, repo string) {
	s := strings.TrimSpace(image)
	i := strings.IndexByte(s, '/')
	if i < 0 || (!strings.ContainsAny(s[:i], ".:") && s[:i] != "localhost") {
		if i < 0 {
			s = "library/" + s
		}
		return "registry-1.docker.io", s
	}
	host = s[:i]
	if host == "docker.io" {
		host = "registry-1.docker.io"
	}
	return host, s[i+1:]
}

func registryGetAuthed(ctx context.Context, u, repo, bearer string) ([]byte, http.Header, string, error) {
	doGet := func(tok string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		return baseTagsHTTPClient.Do(req)
	}
	resp, err := doGet(bearer)
	if err != nil {
		return nil, nil, bearer, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		challenge := resp.Header.Get("WWW-Authenticate")
		resp.Body.Close()
		tok, err := registryToken(ctx, challenge, repo)
		if err != nil {
			return nil, nil, "", err
		}
		bearer = tok
		resp, err = doGet(bearer)
		if err != nil {
			return nil, nil, "", err
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, bearer, fmt.Errorf("registry %s: %s", u, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return body, resp.Header, bearer, err
}

func registryToken(ctx context.Context, challenge, repo string) (string, error) {
	m := map[string]string{}
	for _, kv := range regChallengeRe.FindAllStringSubmatch(challenge, -1) {
		m[kv[1]] = kv[2]
	}
	realm := m["realm"]
	if realm == "" {
		return "", fmt.Errorf("registry gave no token realm")
	}
	realmURL, err := url.Parse(realm)
	if err != nil || realmURL.Scheme != "https" || realmURL.Host == "" || realmURL.User != nil {
		return "", fmt.Errorf("registry gave invalid token realm")
	}
	scope := m["scope"]
	if scope == "" {
		scope = "repository:" + repo + ":pull"
	}
	q := realmURL.Query()
	q.Set("scope", scope)
	if s := m["service"]; s != "" {
		q.Set("service", s)
	}
	realmURL.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realmURL.String(), nil)
	if err != nil {
		return "", err
	}
	resp, err := baseTagsHTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token: %s", resp.Status)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var t struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(body, &t)
	if t.Token != "" {
		return t.Token, nil
	}
	return t.AccessToken, nil
}

func registryNextLink(current, link string) string {
	m := regLinkNextRe.FindStringSubmatch(link)
	if m == nil {
		return ""
	}
	base, err := url.Parse(current)
	if err != nil {
		return ""
	}
	next, err := base.Parse(m[1])
	if err != nil {
		return ""
	}
	if next.Scheme != base.Scheme || next.Host != base.Host || next.User != nil {
		return ""
	}
	return next.String()
}

var (
	baseDateRe  = regexp.MustCompile(`(?:^|[-._])(19|20)\d{6}(?:$|[-._])`)
	baseArchRe  = regexp.MustCompile(`(?i)-(amd64|arm64|aarch64|ppc64le|s390x|x86_64|armhf|armv7|i386|386|riscv64)$`)
	baseSnapRe  = regexp.MustCompile(`^(\d+)\.snap$`)
	basePreRe   = regexp.MustCompile(`^(\d+)\.(\d+)\.(rc|beta)(\d+)$`)
	baseNoiseRe = regexp.MustCompile(`(?i)(^sha256-|\.(sig|att|sbom)$|beta|alpha|rc\d|prerelease|snap|snapshot|nightly|kitten|backports|experimental|modular|branched|heisenbug|-RELEASE-|^\d+\.\d+p\d+$|^\d+\.\d+-[A-Za-z0-9]+-\d+\.\d+)`)
	baseNumRe   = regexp.MustCompile(`^(\d+)(?:\.(\d+))?(?:-(pkg-latest|pkg|latest|quarterly|slim|minimal))?$`)

	baseNamedOrder = map[string]int{
		"latest":      0,
		"stable-slim": 1,
		"stable":      2,
		"base":        3,
		"base-devel":  4,
		"minimal":     5,
		"pkg":         6,
		"pkg-latest":  7,
		"rolling":     8,
		"edge":        9,
		"rawhide":     10,
		"devel":       11,
	}

	baseSuffixOrder = map[string]int{
		"":           0,
		"slim":       1,
		"minimal":    1,
		"latest":     2,
		"quarterly":  3,
		"pkg":        4,
		"pkg-latest": 5,
	}
)

type majorTag struct {
	maj int
	suf string
	tag string
}

type minorTag struct {
	maj    int
	min    int
	minRaw string
	suf    string
	tag    string
}

type preTag struct {
	maj  int
	min  int
	isRC bool
	num  int
	tag  string
}

type snapTag struct {
	maj int
	tag string
}

func isUbuntuLTS(m minorTag) bool {
	return m.maj >= 12 && m.maj <= 99 && m.maj%2 == 0 && m.minRaw == "04"
}

func isUbuntuSeries(majors []majorTag, minors []minorTag) bool {
	if len(majors) > 0 || len(minors) < 2 {
		return false
	}
	ltsCount := 0
	for _, m := range minors {
		if m.maj < 4 || m.maj > 99 || len(m.minRaw) != 2 {
			return false
		}
		if m.minRaw != "04" && m.minRaw != "10" && m.minRaw != "06" {
			return false
		}
		if isUbuntuLTS(m) {
			ltsCount++
		}
	}
	return ltsCount >= 1
}

// FilterBaseTags selects a clean, short, newest-first list of OS base image
// tags from a raw registry tag list, placing preferred first when present.
func FilterBaseTags(tags []string, preferred string) []string {
	var majors []majorTag
	var minors []minorTag
	var named []string
	var snaps []snapTag
	var pres []preTag
	maxFinalMinor := map[int]int{}
	seen := map[string]bool{}

	for _, t := range tags {
		if t == "" || seen[t] {
			continue
		}
		if baseDateRe.MatchString(t) || baseArchRe.MatchString(t) {
			continue
		}
		if m := baseSnapRe.FindStringSubmatch(t); m != nil {
			if maj, err := strconv.Atoi(m[1]); err == nil && maj <= 2000 {
				snaps = append(snaps, snapTag{maj: maj, tag: t})
				seen[t] = true
			}
			continue
		}
		if m := basePreRe.FindStringSubmatch(t); m != nil {
			maj, err1 := strconv.Atoi(m[1])
			minv, err2 := strconv.Atoi(m[2])
			num, err3 := strconv.Atoi(m[4])
			if err1 == nil && err2 == nil && err3 == nil && maj <= 2000 {
				pres = append(pres, preTag{maj: maj, min: minv, isRC: m[3] == "rc", num: num, tag: t})
				seen[t] = true
			}
			continue
		}
		if baseNoiseRe.MatchString(t) {
			continue
		}
		if m := baseNumRe.FindStringSubmatch(t); m != nil {
			maj, err := strconv.Atoi(m[1])
			if err != nil || maj > 2000 {
				continue
			}
			suf := m[3]
			if m[2] == "" {
				majors = append(majors, majorTag{maj: maj, suf: suf, tag: t})
			} else {
				minv, err := strconv.Atoi(m[2])
				if err != nil {
					continue
				}
				minors = append(minors, minorTag{maj: maj, min: minv, minRaw: m[2], suf: suf, tag: t})
				if suf == "" {
					if cur, ok := maxFinalMinor[maj]; !ok || minv > cur {
						maxFinalMinor[maj] = minv
					}
				}
			}
			seen[t] = true
			continue
		}
		if _, ok := baseNamedOrder[t]; ok || (preferred != "" && t == preferred) {
			named = append(named, t)
			seen[t] = true
		}
	}

	sort.Slice(majors, func(i, j int) bool {
		if majors[i].maj != majors[j].maj {
			return majors[i].maj > majors[j].maj
		}
		oi, oj := baseSuffixOrder[majors[i].suf], baseSuffixOrder[majors[j].suf]
		if oi != oj {
			return oi < oj
		}
		return majors[i].suf < majors[j].suf
	})

	// When a repo publishes canonical branch suffixes (-latest / -quarterly) on
	// numeric versions, treat legacy -pkg / -pkg-latest aliases as compatibility
	// tags rather than cluttering base dropdowns alongside the canonical names.
	hasCanonicalBranchSuffix := false
	for _, m := range majors {
		if m.suf == "latest" || m.suf == "quarterly" {
			hasCanonicalBranchSuffix = true
			break
		}
	}
	if !hasCanonicalBranchSuffix {
		for _, m := range minors {
			if m.suf == "latest" || m.suf == "quarterly" {
				hasCanonicalBranchSuffix = true
				break
			}
		}
	}

	topMajNums := map[int]bool{}
	var outMaj []string
	for _, m := range majors {
		if hasCanonicalBranchSuffix && (m.suf == "pkg" || m.suf == "pkg-latest") {
			continue
		}
		if !topMajNums[m.maj] {
			if len(topMajNums) >= 4 {
				continue
			}
			topMajNums[m.maj] = true
		}
		outMaj = append(outMaj, m.tag)
	}

	hasLinuxVariantSuffix := false
	for _, m := range majors {
		if m.suf == "slim" || m.suf == "minimal" {
			hasLinuxVariantSuffix = true
			break
		}
	}

	var outMin []string
	// Include minor releases when the repo has 0 or 1 major channel (Alpine,
	// Ubuntu, FreeBSD official), or up to 2 major channels on FreeBSD/Daemonless
	// style numeric series (for example 14 + 15 + 15.1) so adding a second major
	// does not drop point releases. Multi-major Linux distros with -slim/-minimal
	// variants keep their concise major channels.
	if len(topMajNums) <= 1 || (len(topMajNums) <= 2 && !hasLinuxVariantSuffix) {
		sort.Slice(minors, func(i, j int) bool {
			if minors[i].maj != minors[j].maj {
				return minors[i].maj > minors[j].maj
			}
			if minors[i].min != minors[j].min {
				return minors[i].min > minors[j].min
			}
			oi, oj := baseSuffixOrder[minors[i].suf], baseSuffixOrder[minors[j].suf]
			if oi != oj {
				return oi < oj
			}
			return minors[i].suf < minors[j].suf
		})
		if isUbuntuSeries(majors, minors) {
			const (
				maxLTSPairs          = 4
				maxNewerInterimPairs = 1
			)
			ltsPairs := map[[2]int]bool{}
			var newestLTS [2]int
			for _, m := range minors {
				if !isUbuntuLTS(m) {
					continue
				}
				pair := [2]int{m.maj, m.min}
				if !ltsPairs[pair] {
					if len(ltsPairs) >= maxLTSPairs {
						continue
					}
					if len(ltsPairs) == 0 {
						newestLTS = pair
					}
					ltsPairs[pair] = true
				}
			}
			interimPairs := map[[2]int]bool{}
			for _, m := range minors {
				if isUbuntuLTS(m) {
					continue
				}
				if m.maj < newestLTS[0] || (m.maj == newestLTS[0] && m.min <= newestLTS[1]) {
					continue
				}
				pair := [2]int{m.maj, m.min}
				if !interimPairs[pair] {
					if len(interimPairs) >= maxNewerInterimPairs {
						continue
					}
					interimPairs[pair] = true
				}
			}
			for _, m := range minors {
				pair := [2]int{m.maj, m.min}
				if ltsPairs[pair] || interimPairs[pair] {
					outMin = append(outMin, m.tag)
				}
			}
		} else {
			minPairLimit := 8
			if len(topMajNums) == 2 {
				minPairLimit = 4
			}
			topMinPairs := map[[2]int]bool{}
			for _, m := range minors {
				if len(outMaj) > 0 {
					if hasCanonicalBranchSuffix {
						if m.suf != "" && m.suf != "latest" {
							continue
						}
					} else if m.suf != "" && m.suf != "pkg" && m.suf != "pkg-latest" {
						continue
					}
				}
				pair := [2]int{m.maj, m.min}
				if !topMinPairs[pair] {
					if len(topMinPairs) >= minPairLimit {
						continue
					}
					topMinPairs[pair] = true
				}
				outMin = append(outMin, m.tag)
			}
		}
	}

	sort.Slice(named, func(i, j int) bool {
		oi, okI := baseNamedOrder[named[i]]
		if !okI {
			oi = 99
		}
		oj, okJ := baseNamedOrder[named[j]]
		if !okJ {
			oj = 99
		}
		if oi != oj {
			return oi < oj
		}
		return named[i] < named[j]
	})

	// Active unreleased prereleases (only for point-release repos without bare
	// major tags, such as FreeBSD official images): pick the newest rc/beta for
	// each X.Y newer than the latest final release in major X.
	var outPre []string
	if len(majors) == 0 && len(pres) > 0 {
		bestPre := map[[2]int]preTag{}
		for _, p := range pres {
			if maxMin, ok := maxFinalMinor[p.maj]; ok && p.min <= maxMin {
				continue
			}
			pair := [2]int{p.maj, p.min}
			cur, ok := bestPre[pair]
			if !ok || (p.isRC && !cur.isRC) || (p.isRC == cur.isRC && p.num > cur.num) {
				bestPre[pair] = p
			}
		}
		var chosen []preTag
		for _, p := range bestPre {
			chosen = append(chosen, p)
		}
		sort.Slice(chosen, func(i, j int) bool {
			if chosen[i].maj != chosen[j].maj {
				return chosen[i].maj > chosen[j].maj
			}
			return chosen[i].min > chosen[j].min
		})
		for i, p := range chosen {
			if i >= 2 {
				break
			}
			outPre = append(outPre, p.tag)
		}
	}

	sort.Slice(snaps, func(i, j int) bool {
		return snaps[i].maj > snaps[j].maj
	})
	var outSnaps []string
	for i, s := range snaps {
		if i >= 3 {
			break
		}
		outSnaps = append(outSnaps, s.tag)
	}

	var res []string
	added := map[string]bool{}
	add := func(t string) {
		if t == "" || added[t] {
			return
		}
		added[t] = true
		res = append(res, t)
	}
	if preferred != "" && seen[preferred] {
		add(preferred)
	}
	for _, t := range outMaj {
		add(t)
	}
	for _, t := range outMin {
		add(t)
	}
	for _, t := range named {
		if hasCanonicalBranchSuffix && (t == "pkg" || t == "pkg-latest") {
			continue
		}
		add(t)
	}
	for _, t := range outPre {
		add(t)
	}
	for _, t := range outSnaps {
		add(t)
	}
	if len(res) > 12 {
		res = res[:12]
	}
	if len(res) == 0 {
		if preferred != "" {
			return []string{preferred}
		}
		return []string{"latest"}
	}
	return res
}
