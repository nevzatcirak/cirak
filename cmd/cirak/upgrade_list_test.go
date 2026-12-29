package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// UPGRADE-LIST (task #2363): seen on the maintainer's host, 28 December: `cannot read the release list: the release list is larger than the bound`. 30 releases of about 50 KB
// (notes and 20 assets each) were 1.2 MB, over the 1 MiB bound. These tests serve a list the way GitHub does (newest first, `per_page` and `page` honoured, every release as heavy
// as today's, or ten times as many) and hold the reader to: every answer inside the bound, the newest rc found, the way out named.

// fakeGitHubReleases serves `all` newest first, in pages, each release padded to `weight` bytes of notes; it counts the requests and the largest answer.
type fakeGitHubReleases struct {
	mu      sync.Mutex
	all     []map[string]any
	reqs    []string
	biggest int
	whole   int // bytes of the list in one answer, were it asked in one (what the old reader asked)
}

func newFakeReleases(t *testing.T, tags []string, weight int, isRC func(string) bool, draft func(string) bool) (*fakeGitHubReleases, *httptest.Server) {
	t.Helper()
	f := &fakeGitHubReleases{}
	for _, tag := range tags {
		assets := make([]map[string]any, 20)
		for i := range assets {
			assets[i] = map[string]any{"name": fmt.Sprintf("cirak_%s_%d.tar.gz", tag, i), "size": 12345678, "browser_download_url": "https://github.com/nevzatcirak/cirak/releases/download/" + tag + "/x" + strconv.Itoa(i)}
		}
		f.all = append(f.all, map[string]any{"tag_name": tag, "prerelease": isRC(tag), "draft": draft(tag), "body": strings.Repeat("n", weight), "assets": assets})
	}
	b, _ := json.Marshal(f.all)
	f.whole = len(b)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.reqs = append(f.reqs, r.URL.RequestURI())
		per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if per <= 0 {
			per = 30
		}
		if page <= 0 {
			page = 1
		}
		lo, hi := (page-1)*per, page*per
		if lo > len(f.all) {
			lo = len(f.all)
		}
		if hi > len(f.all) {
			hi = len(f.all)
		}
		body, _ := json.Marshal(f.all[lo:hi])
		if len(body) > f.biggest {
			f.biggest = len(body)
		}
		_, _ = w.Write(body)
	}))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return f, srv
}

// releaseTags is n tags, newest first: the rc of index `rcAt` onward are rcs of the 0.1.0 line, the ones before it stable tags (a stable release stands before the newest rc).
func releaseTags(n, rcAt int) []string {
	var tags []string
	for i := 0; i < n; i++ {
		if i < rcAt {
			tags = append(tags, fmt.Sprintf("v0.2.%d", rcAt-i))
		} else {
			tags = append(tags, fmt.Sprintf("v0.1.0-rc.%d", n-i))
		}
	}
	return tags
}

func isRCTag(tag string) bool { return strings.Contains(tag, "-rc.") }

func TestTheOldSingleReadOfThirtyReleasesIsOverTheBoundAsOnTheMaintainersHost(t *testing.T) {
	f, srv := newFakeReleases(t, releaseTags(30, 0), 50_000-2_000, isRCTag, func(string) bool { return false })
	if f.whole <= maxReleasesBytes {
		t.Fatalf("the rig's list is %d bytes, not over the bound of %d: it does not show the fault", f.whole, maxReleasesBytes)
	}
	if _, err := fetchReleases(context.Background(), srv.Client(), srv.URL+"/x?per_page=30"); err == nil || !strings.Contains(err.Error(), "larger than the bound") {
		t.Fatalf("one read of 30 releases: %v", err)
	}
}

func TestTheNewestRCIsFoundInPagesInsideTheBoundForTodaysListAndForTenTimesAsLarge(t *testing.T) {
	for _, c := range []struct {
		name         string
		n, rcAt      int
		weight       int
		wantReqs     int
		wantNewestRC string
	}{
		{"today: 30 releases of 50 KB, the newest is an rc", 30, 0, 48_000, 1, "v0.1.0-rc.30"},
		{"today: three stable releases stand before the newest rc (two pages)", 30, 3, 48_000, 2, "v0.1.0-rc.27"},
		{"today: eleven stable releases stand before it (four pages)", 30, 11, 48_000, 4, "v0.1.0-rc.19"},
		{"ten times as large: 300 releases of 50 KB", 300, 0, 48_000, 1, "v0.1.0-rc.300"},
		{"ten times as large, nine stable ahead of it", 300, 9, 48_000, 4, "v0.1.0-rc.291"},
		{"notes six times as heavy (300 KB a release)", 30, 3, 300_000, 2, "v0.1.0-rc.27"},
		{"notes ten times as heavy (500 KB a release is over a page: the page bound says so)", 30, 0, 500_000, 0, ""},
	} {
		f, srv := newFakeReleases(t, releaseTags(c.n, c.rcAt), c.weight, isRCTag, func(string) bool { return false })
		list, err := fetchReleasePages(context.Background(), srv.Client(), srv.URL+"/repos/x/y/releases?per_page="+strconv.Itoa(releasesPerPage))
		if c.wantReqs == 0 {
			if err == nil || !strings.Contains(err.Error(), "larger than the bound") {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got, ok := newestRC(list); !ok || got != c.wantNewestRC {
			t.Errorf("%s: the newest rc is %q %v, want %q", c.name, got, ok, c.wantNewestRC)
		}
		if len(f.reqs) != c.wantReqs {
			t.Errorf("%s: %d requests %v, want %d", c.name, len(f.reqs), f.reqs, c.wantReqs)
		}
		if f.biggest >= maxReleasesBytes {
			t.Errorf("%s: the largest answer is %d bytes, not inside the bound of %d", c.name, f.biggest, maxReleasesBytes)
		}
	}
}

func TestTheReadStopsAtTheLastPageAndAtTheBoundOnPages(t *testing.T) {
	// no rc anywhere: a short last page ends it (7 releases = pages of 3, 3 and 1)
	f, srv := newFakeReleases(t, releaseTags(7, 7), 100, isRCTag, func(string) bool { return false })
	list, err := fetchReleasePages(context.Background(), srv.Client(), srv.URL+"/r?per_page="+strconv.Itoa(releasesPerPage))
	if err != nil || len(list) != 7 || len(f.reqs) != 3 {
		t.Errorf("a short list: %d releases, %d requests, %v", len(list), len(f.reqs), err)
	}
	// never an rc, a very long list: the pages read are bound
	f, srv = newFakeReleases(t, releaseTags(300, 300), 100, isRCTag, func(string) bool { return false })
	list, err = fetchReleasePages(context.Background(), srv.Client(), srv.URL+"/r?per_page="+strconv.Itoa(releasesPerPage))
	if err != nil || len(f.reqs) != maxReleasePages || len(list) != maxReleasePages*releasesPerPage {
		t.Errorf("a long list without an rc: %d releases, %d requests (want %d), %v", len(list), len(f.reqs), maxReleasePages, err)
	}
}

func TestADraftOrAFinalNeverCountsAndTheNewestRCBehindThemIsStillFound(t *testing.T) {
	tags := []string{"v0.3.0-rc.9", "v0.2.5", "v0.2.4", "v0.2.3-rc.2", "v0.2.2", "v0.2.1", "v0.1.0-rc.26", "v0.1.0-rc.25"} // draft, finals, then the real newest
	_, srv := newFakeReleases(t, tags, 100, isRCTag, func(tag string) bool { return tag == "v0.3.0-rc.9" })                // the newest is a DRAFT
	list, err := fetchReleasePages(context.Background(), srv.Client(), srv.URL+"/r?per_page="+strconv.Itoa(releasesPerPage))
	if got, ok := newestRC(list); err != nil || !ok || got != "v0.2.3-rc.2" {
		t.Errorf("%q %v %v", got, ok, err)
	}
}

func TestAPageThatFailsFailsTheWholeReadAndNeverGivesAPartialAnswer(t *testing.T) {
	calls := 0
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("page") == "2" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`[{"tag_name":"v0.2.0","prerelease":false},{"tag_name":"v0.1.9","prerelease":false},{"tag_name":"v0.1.8","prerelease":false}]`))
	}))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	defer srv.Close()
	list, err := fetchReleasePages(context.Background(), srv.Client(), srv.URL+"/r?per_page=3")
	if err == nil || list != nil || !strings.Contains(err.Error(), "unexpected status") || calls != 2 {
		t.Errorf("%v %v after %d calls", list, err, calls)
	}
}

func TestTheErrorOfTheReleaseListNamesTheWayOut(t *testing.T) {
	h := newUpHarness(t)
	d := h.deps()
	d.releases = func(context.Context) ([]releaseInfo, error) {
		return nil, fmt.Errorf("a page of the release list is larger than the bound")
	}
	if code := runUpgrade([]string{"--channel", "rc"}, d); code == 0 || h.stopCalls != 0 {
		t.Fatalf("exit %d", code)
	}
	mustContainUp(t, h.errb.String(), "cannot read the release list", "cirak upgrade --version v")
}

// The walk: from the last rc, through --channel rc, to the next release, with a release list as large as the maintainer's today and as ten times that. This is the case that
// would have said it on the day rc.25 first met a list over the bound.
func TestUpgradeFromTheLastRCThroughChannelRCReadsTodaysAndATenTimesLargerListAndInstallsTheNewest(t *testing.T) {
	for _, n := range []int{30, 300} {
		newest := fmt.Sprintf("v0.1.0-rc.%d", n+100)
		tags := append([]string{newest}, releaseTags(n, 2)...)
		f, srv := newFakeReleases(t, tags, 48_000, isRCTag, func(string) bool { return false })
		h, d, _ := rcHarness(t, "v0.1.0-rc.26", newest)
		d.releases = func(ctx context.Context) ([]releaseInfo, error) {
			return fetchReleasePages(ctx, srv.Client(), srv.URL+"/repos/nevzatcirak/cirak/releases?per_page="+strconv.Itoa(releasesPerPage))
		}
		if code := runUpgrade([]string{"--channel", "rc", "--from-dir", h.relDir}, d); code != 0 {
			t.Fatalf("%d releases: exit %d:\n%s", n, code, h.all())
		}
		mustContainUp(t, h.out.String(), "upgraded to "+newest+" (replaced v0.1.0-rc.26)")
		if h.stopCalls != 1 || h.startCalls != 1 || len(f.reqs) != 1 {
			t.Errorf("%d releases: stop %d start %d, %d list requests", n, h.stopCalls, h.startCalls, len(f.reqs))
		}
	}
}

func TestTheReleaseListIsReadOnlyThroughTheOnePagedReaderAndTheNotesSayTheWayThere(t *testing.T) {
	if !strings.Contains(releasesAPIURL, "per_page="+strconv.Itoa(releasesPerPage)) || maxReleasePages*releasesPerPage < 30 {
		t.Errorf("the address %q, %d pages of %d", releasesAPIURL, maxReleasePages, releasesPerPage)
	}
}

func TestTheNotesAndTheQuickstartSayTheWayToRC27AndTheFixedPaging(t *testing.T) {
	read := func(f string) string {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	notes, quick := read("../../docs/RELEASE_NOTES.md"), read("../../docs/internal/QUICKSTART_REFERENCE.md") // the paging is a detail of the reference since the short quickstart (task #2397)
	for _, w := range []string{"Going up to rc.27 from rc.26 or older: use `--version`", "cirak upgrade --version v0.1.0-rc.27", "larger than the bound"} {
		if !strings.Contains(notes, w) {
			t.Errorf("the notes do not say %q", w)
		}
	}
	if !strings.Contains(quick, "small pages of "+strconv.Itoa(releasesPerPage)+" releases") || !strings.Contains(quick, "at most "+strconv.Itoa(maxReleasePages)+" pages") {
		t.Error("the quickstart reference does not say the paging of the code")
	}
}
