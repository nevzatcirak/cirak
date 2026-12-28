package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/nevzatcirak/cirak/internal/release"
)

// upgradeClient is the release client: it follows at most ten redirects and refuses any hop that is not https (#1057 P3-4),
// so the release files never travel over plain http, even under --insecure-checksum-only.
func upgradeClient() *http.Client {
	return &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" {
			return fmt.Errorf("refusing a redirect to a non-https URL (%s)", req.URL.Scheme)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}}
}

// httpsFetch downloads one release file over https only, from the fixed release base. It never reads a token,
// never follows a non-https URL and bounds the response; the URL is built from the closed name set, so no
// operator value reaches the request.
func httpsFetch(ctx context.Context, base, tag, name string) ([]byte, error) {
	url := releaseURL(base, tag, name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "cirak-upgrade")
	resp, err := upgradeClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %s for %s", resp.Status, url)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, release.MaxBinaryBytes+1<<20))
	if err != nil {
		return nil, err
	}
	return data, nil
}

// releasesAPIURL is the one fixed address of the release list (task #1308): the GitHub API host, this repository, no token and no parameter an operator can set.
//
// UPGRADE-LIST (task #2363): the list is read in SMALL PAGES, one after the other, because one release of today weighs about 50 KB (its notes and 20 assets), so 30 of them
// were 1.2 MB and passed the old single bound of 1 MiB. A page of releasesPerPage releases is bound by maxReleasesBytes (about seven times a page of today), and the pages by
// maxReleasePages, so neither the notes growing nor the number of releases growing can push one answer over its bound, and the whole read stays bound (10 pages of 1 MiB at most).
// A fixed smaller source (one file of tags) was not chosen: it would be one more thing the release workflow must publish and sign, and this reads the list GitHub already keeps.
const releasesAPIURL = "https://api.github.com/repos/nevzatcirak/cirak/releases?per_page=3"

// releasesPerPage is the page size of releasesAPIURL; maxReleasePages bounds the pages read (30 releases, as before).
const (
	releasesPerPage = 3
	maxReleasePages = 10
)

// maxReleasesBytes bounds ONE page of the release list.
const maxReleasesBytes = 1 << 20

// releaseListWayOut is what an error of the list says to do: the list is only a way to find the newest rc, and a version named by the person needs none.
const releaseListWayOut = "; name the version instead: cirak upgrade --version vX.Y.Z-rc.N"

// releaseInfo is what --channel rc reads of one release: its tag and whether it is a draft or a prerelease. Nothing else of the answer is kept.
type releaseInfo struct {
	Tag               string
	Prerelease, Draft bool
}

// rcTagPattern is the strict shape of an rc tag: vX.Y.Z-rc.N with no leading zero, no build metadata and nothing else.
var rcTagPattern = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)-rc\.(0|[1-9][0-9]*)$`)

// newestRC is the highest published rc: not a draft, flagged prerelease, an rc tag of the strict shape, ordered by semver precedence (rc.10 above rc.9).
func newestRC(list []releaseInfo) (string, bool) {
	best := ""
	for _, r := range list {
		if r.Draft || !r.Prerelease || !rcTagPattern.MatchString(r.Tag) {
			continue
		}
		if best == "" || compareVersions(r.Tag, best) > 0 {
			best = r.Tag
		}
	}
	return best, best != ""
}

// fetchReleasePages reads the pages of the release list (newest first, as GitHub orders it) one after the other, at most maxReleasePages, and stops at the first page that holds
// a published rc or is short (the last): the newest rc is then the highest of what was read, found as soon as it is on a page, so the usual answer is ONE small request. Pages
// are asked by `&page=N` on the fixed address; a failing page fails the whole read (an answer from part of the list is never taken for the list when a page could not be read).
func fetchReleasePages(ctx context.Context, client *http.Client, base string) ([]releaseInfo, error) {
	var all []releaseInfo
	for page := 1; page <= maxReleasePages; page++ {
		got, err := fetchReleases(ctx, client, fmt.Sprintf("%s&page=%d", base, page))
		if err != nil {
			return nil, err
		}
		all = append(all, got...)
		if _, ok := newestRC(got); ok || len(got) < releasesPerPage {
			break
		}
	}
	return all, nil
}

// fetchReleases reads ONE page of the release list over https only: no token, a bounded body, a 200 only, an array only.
func fetchReleases(ctx context.Context, client *http.Client, url string) ([]releaseInfo, error) {
	if !strings.HasPrefix(url, "https://") {
		return nil, errors.New("the release list is read over https only")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "cirak-upgrade")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %s for the release list", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReleasesBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxReleasesBytes {
		return nil, errors.New("a page of the release list is larger than the bound")
	}
	var raw []struct {
		Tag        string `json:"tag_name"`
		Prerelease bool   `json:"prerelease"`
		Draft      bool   `json:"draft"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("the release list is not a JSON array: %w", err)
	}
	out := make([]releaseInfo, 0, len(raw))
	for _, r := range raw {
		out = append(out, releaseInfo{Tag: r.Tag, Prerelease: r.Prerelease, Draft: r.Draft})
	}
	return out, nil
}
