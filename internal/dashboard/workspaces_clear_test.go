package dashboard

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
)

// cacheWorkspaces is a source of the pages that also reads one workspace's download cache (WS-CLEAN-2).
type cacheWorkspaces struct {
	*fakeWorkspaces
	cache map[string]WorkspaceCache
	err   error
	asked []string
}

func (c *cacheWorkspaces) WorkspaceCache(_ context.Context, id string) (WorkspaceCache, error) {
	c.asked = append(c.asked, id)
	return c.cache[id], c.err
}

func clearSrc(cache map[string]WorkspaceCache) *cacheWorkspaces {
	return &cacheWorkspaces{fakeWorkspaces: &fakeWorkspaces{model: wsModel()}, cache: cache}
}

var clearButtonRe = regexp.MustCompile(`<button class="btn" type="button" id="ws-clear" data-ws="(ws_[a-z2-7]{26})" data-name="([^"]*)" data-size="([^"]*)">Clear downloads</button>`)

// WS-CLEAN-2 (ADR-038 A12 section 4): the page of a STOPPED workspace whose container mounts the cache shows the size of its downloads and the "Clear downloads" button when the
// write socket is on, and loads dashboard-workspaces.js, the one script of these pages, only then.
func TestAStoppedWorkspacesPageShowsItsDownloadsAndTheClearButton(t *testing.T) {
	src := clearSrc(map[string]WorkspaceCache{wsB: {Mounted: true, Bytes: 1536 << 20, Limit: 5 << 30, ClearOn: true}})
	body := wsGet(t, src, "/workspaces/"+wsB).Body.String()
	m := clearButtonRe.FindStringSubmatch(body)
	if m == nil || m[1] != wsB || m[2] != "notes" || m[3] != "1.5 GiB" {
		t.Fatalf("no clear button with the workspace, its name and its size:\n%s", body)
	}
	for _, want := range []string{"<h2>Downloads</h2>", "1.5 GiB of 5.0 GiB", `<script src="/dashboard-workspaces.js"></script>`, `id="ws-clear-out" role="status"`,
		"its tools download them again", "nothing else of the workspace"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if len(src.asked) != 1 || src.asked[0] != wsB {
		t.Errorf("the cache was read for %v, want only the workspace of the page", src.asked)
	}
}

func TestTheClearButtonIsAbsentUnlessTheWorkspaceIsStoppedMountedAndTheSocketIsOn(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		cache    WorkspaceCache
		err      error
		want     string
	}{
		{"a running workspace", wsA, WorkspaceCache{Mounted: true, Bytes: 10 << 20, Limit: 5 << 30, ClearOn: true}, nil, "Stop the workspace to clear its downloads."},
		{"a failed workspace the daemon does not know", wsC, WorkspaceCache{Mounted: true, Bytes: 10 << 20, Limit: 5 << 30, ClearOn: true}, nil, ""},
		{"the write socket off", wsB, WorkspaceCache{Mounted: true, Bytes: 10 << 20, Limit: 5 << 30}, nil, "cirak workspace cache clear " + wsB},
		{"no cache mount", wsB, WorkspaceCache{Bytes: -1, ClearOn: true}, nil, "has no download cache"},
		{"the cache unreadable", wsB, WorkspaceCache{}, errors.New("dial unix /run/x: secret-canary-7"), "not measured"},
	} {
		src := clearSrc(map[string]WorkspaceCache{tc.id: tc.cache})
		src.err = tc.err
		body := wsGet(t, src, "/workspaces/"+tc.id).Body.String()
		if strings.Contains(body, `id="ws-clear"`) || strings.Contains(body, "dashboard-workspaces.js") {
			t.Errorf("%s: a clear button or its script", tc.name)
		}
		if tc.want != "" && !strings.Contains(body, tc.want) {
			t.Errorf("%s: the page lacks %q", tc.name, tc.want)
		}
		if strings.Contains(body, "secret-canary") || strings.Contains(body, "/run/x") {
			t.Errorf("%s: the reader's error is on the page", tc.name)
		}
	}
	// the list reads no cache (a walk per workspace) and has no button; a source without the reader shows no Downloads part
	src := clearSrc(map[string]WorkspaceCache{wsB: {Mounted: true, Bytes: 1, ClearOn: true}})
	if body := wsGet(t, src, "/workspaces").Body.String(); strings.Contains(body, "ws-clear") || len(src.asked) != 0 {
		t.Errorf("the list page read a cache (%v) or has the button", src.asked)
	}
	if body := wsGet(t, &fakeWorkspaces{model: wsModel()}, "/workspaces/"+wsB).Body.String(); strings.Contains(body, "Downloads") {
		t.Error("a source without a cache reader shows a Downloads part")
	}
}

func TestAFullCacheIsSaidOnItsPage(t *testing.T) {
	src := clearSrc(map[string]WorkspaceCache{wsB: {Mounted: true, Bytes: 5 << 30, Limit: 5 << 30, Full: true, ClearOn: true}})
	body := wsGet(t, src, "/workspaces/"+wsB).Body.String()
	if !strings.Contains(body, "The cache is full: the workspace will not start until its downloads are cleared.") {
		t.Errorf("a full cache is not said:\n%s", body)
	}
}

// the full cache sentence now names what a person can do: the button on the workspace's page or the command, the workspace stopped first; nothing else is removed
func TestTheFullCacheSentenceNamesTheButtonAndTheCommand(t *testing.T) {
	c := workspaceReasonSentences["workspace_cache_full"]
	for _, want := range []string{"Stop the workspace", "Clear downloads", "cirak workspace cache clear", "nothing else is removed"} {
		if !strings.Contains(c, want) {
			t.Errorf("the sentence lacks %q: %s", want, c)
		}
	}
	if strings.Contains(c, "no button") || strings.Contains(c, "on the host") {
		t.Errorf("the sentence still says what slice 1 said: %s", c)
	}
}

// FIX-1978 (review #1989 P3-2): a workspace whose record and daemon disagree (drift) gets no button, even when the daemon says stopped: the page cannot say which is true.
func TestTheClearButtonIsAbsentForADriftedWorkspace(t *testing.T) {
	src := clearSrc(map[string]WorkspaceCache{wsB: {Mounted: true, Bytes: 10 << 20, Limit: 5 << 30, ClearOn: true}})
	for i := range src.fakeWorkspaces.model.Rows {
		if r := &src.fakeWorkspaces.model.Rows[i]; r.ID == wsB {
			r.Record, r.Drift = "running", true
		}
	}
	body := wsGet(t, src, "/workspaces/"+wsB).Body.String()
	if strings.Contains(body, `id="ws-clear"`) || strings.Contains(body, "dashboard-workspaces.js") {
		t.Error("a drifted workspace has the clear button")
	}
	if !strings.Contains(body, "The record says running but the daemon says stopped.") {
		t.Errorf("the drift is not said:\n%s", body)
	}
}
