package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// HOME-CACHE (task #1890, D124): the rehearsal of #1842 with the cache. A work run downloads a module (its tool writes where the container's environment sends it), the workspace is
// stopped and started again by the next prompt, the next run finds the module; the same after a restart of the Bridge. The cache is in the workspace's own `cache/` directory, never in
// the work tree, and another workspace of the same Bridge does not find the module.
func TestRehearsalWhatAWorkRunDownloadsSurvivesAStopAndARestartAndIsNotSharedBetweenWorkspaces(t *testing.T) {
	r := newE2ERig(t, func(r *e2eRig) {
		r.d.ClaudeMode = "rehearsal"
		r.rights, r.egress = "work", true
		r.readRoot = filepath.Join(filepath.Dir(r.root), "srv-other")
		if err := os.MkdirAll(r.readRoot, 0o700); err != nil {
			t.Fatal(err)
		}
	})
	cs := rehearsalBridge(t, r)
	wid, oid := r.id(), workspaceIDFor(e2eBridge, r.readRoot)
	holder := map[string]workspace.ID{}
	reply := func(c *testClient, sid, key, text string) string {
		t.Helper()
		sent := rcall(t, c.cs, "send_prompt", map[string]any{"session_id": sid, "prompt": text, "idempotency_key": key})
		done := rawait(t, c.cs, sent["execution_id"].(string))
		if done["state"] != "completed" {
			t.Fatalf("%q ended %v", text, done)
		}
		b, err := os.ReadFile(filepath.Join(r.state, string(holder[sid]), "claude", "projects", "-work-proj", strings.TrimPrefix(sid, "claudecode:")+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		return lines[len(lines)-1]
	}
	created := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "root": r.root, "subdirectory": "proj", "idempotency_key": "rehearsal-cache-0001"})
	sid, _ := created["session_id"].(string)
	holder[sid] = wid
	c1 := &testClient{cs}

	// 1. the work run downloads a module: it is in the workspace's cache directory and nowhere else
	if out := reply(c1, sid, "rehearsal-cache-0002", "download a module"); !strings.Contains(out, "downloaded=true") {
		t.Fatalf("the run could not write its cache: %s", out)
	}
	mod := filepath.Join(docker.CacheDir(r.state, wid), "go-mod", "example.com", "m@v1.0.0", "go.mod")
	if _, err := os.Stat(mod); err != nil {
		t.Fatalf("the module is not in the workspace's cache directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.state, string(wid), "work", "proj", "example.com")); err == nil {
		t.Fatal("the cache is in the work tree")
	}
	if _, err := os.Stat(filepath.Join(r.root, "proj", "example.com")); err == nil {
		t.Fatal("the cache reached the host's root directory")
	}

	// 2. the workspace is stopped and started again (what an idle stop and the next prompt's wake do): the run finds the module
	if err := r.p.Stop(t.Context(), wid); err != nil {
		t.Fatal(err)
	}
	if st, err := r.p.Status(t.Context(), wid); err != nil || st != workspace.StatusStopped {
		t.Fatalf("not stopped: %v %v", st, err)
	}
	if err := r.p.Start(t.Context(), wid); err != nil {
		t.Fatal(err)
	}
	if out := reply(c1, sid, "rehearsal-cache-0003", "use the module"); !strings.Contains(out, "found=true") {
		t.Fatalf("after a stop and a start the module is gone: %s", out)
	}

	// 3. a restart of the Bridge
	r.boot(t)
	cs2 := rehearsalBridge(t, r)
	c2 := &testClient{cs2}
	if out := reply(c2, sid, "rehearsal-cache-0004", "use the module"); !strings.Contains(out, "found=true") {
		t.Fatalf("after a restart of the Bridge the module is gone: %s", out)
	}

	// 4. another workspace of the same Bridge has a cache of its own: it does not find the module
	oc := rcall(t, cs2, "create_session", map[string]any{"harness": "claudecode", "root": r.readRoot, "subdirectory": "proj", "idempotency_key": "rehearsal-cache-0005"})
	osid, _ := oc["session_id"].(string)
	holder[osid] = oid
	if out := reply(c2, osid, "rehearsal-cache-0006", "use the module"); !strings.Contains(out, "found=false") {
		t.Fatalf("another workspace found this workspace's module: %s", out)
	}
	if docker.CacheDir(r.state, oid) == docker.CacheDir(r.state, wid) {
		t.Fatal("two workspaces share a cache directory")
	}
}
