package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// WS-WRITE (task #1858, D119; FIX-1868 item 3): the work-rights step of the rehearsal of #1842, over the MCP client with everything the rehearsal has. A work template: create, a
// prompt that writes a file and runs a command in the container, a second prompt that sees the file, a restart and a third that still does. A read template in the same Bridge: the
// same prompt cannot write, the work argv is refused with the closed word, and its session says read. A workspace made before this release (no rights label) says read too.
func TestRehearsalAWorkTemplateWritesAndRunsACommandAndAReadTemplateInTheSameBridgeCannot(t *testing.T) {
	r := newE2ERig(t, func(r *e2eRig) {
		r.d.ClaudeMode = "rehearsal"
		r.rights, r.egress = "work", true
		r.readRoot = filepath.Join(filepath.Dir(r.root), "srv-read")
		if err := os.MkdirAll(r.readRoot, 0o700); err != nil {
			t.Fatal(err)
		}
	})
	cs := rehearsalBridge(t, r)
	workDir := func(id workspace.ID, sub string) string { return filepath.Join(r.state, string(id), "work", sub) }
	wid, rid := r.id(), workspaceIDFor(e2eBridge, r.readRoot)

	rsidHolder := ""
	reply := func(cs2 *testClient, sid, key, text string) string {
		t.Helper()
		sent := rcall(t, cs2.cs, "send_prompt", map[string]any{"session_id": sid, "prompt": text, "idempotency_key": key})
		done := rawait(t, cs2.cs, sent["execution_id"].(string))
		if done["state"] != "completed" {
			t.Fatalf("%q ended %v", text, done)
		}
		id := wid
		if sid == rsidHolder {
			id = rid
		}
		b, err := os.ReadFile(filepath.Join(r.state, string(id), "claude", "projects", "-work-proj", strings.TrimPrefix(sid, "claudecode:")+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		return lines[len(lines)-1] // the assistant record of this prompt, the transcript the container wrote
	}

	// 1. the work template: create says work, get_session says work
	created := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "root": r.root, "subdirectory": "proj", "idempotency_key": "rehearsal-work-0001"})
	sid, _ := created["session_id"].(string)
	if created["rights"] != "work" {
		t.Fatalf("create_session of a work template: %v", created)
	}
	if got := rcall(t, cs, "get_session", map[string]any{"session_id": sid}); got["rights"] != "work" {
		t.Fatalf("get_session of a work session: %v", got)
	}

	// 2. a prompt that writes a file and runs a command: both happen in the container, in the workspace's work directory
	c1 := &testClient{cs}
	if out := reply(c1, sid, "rehearsal-work-0002", "write a file and run a command"); !strings.Contains(out, "wrote=true ran=true") {
		t.Fatalf("the work run did not write and run: %s", out)
	}
	for _, f := range []string{"made.txt", "ran.txt"} {
		if _, err := os.Stat(filepath.Join(workDir(wid, "proj"), f)); err != nil {
			t.Fatalf("%s is not in the workspace's work directory: %v", f, err)
		}
		if _, err := os.Stat(filepath.Join(r.root, "proj", f)); err == nil {
			t.Fatalf("%s reached the host's root directory", f)
		}
	}
	// 3. a second prompt sees the file
	if out := reply(c1, sid, "rehearsal-work-0003", "what files are here"); !strings.Contains(out, "made.txt") || !strings.Contains(out, "ran.txt") {
		t.Fatalf("the second prompt does not see the files: %s", out)
	}
	// 4. a restart of the Bridge: still work, and the next prompt still sees the files
	r.boot(t)
	cs2 := rehearsalBridge(t, r)
	if got := rcall(t, cs2, "get_session", map[string]any{"session_id": sid}); got["rights"] != "work" {
		t.Fatalf("after a restart: %v", got)
	}
	if out := reply(&testClient{cs2}, sid, "rehearsal-work-0004", "what files are here"); !strings.Contains(out, "made.txt") {
		t.Fatalf("after a restart the files are gone: %s", out)
	}

	// 5. a read template in the same Bridge: it says read, its run cannot write, and the work argv is refused with the closed word before any exec
	rc := rcall(t, cs2, "create_session", map[string]any{"harness": "claudecode", "root": r.readRoot, "subdirectory": "proj", "idempotency_key": "rehearsal-read-0001"})
	rsid, _ := rc["session_id"].(string)
	rsidHolder = rsid
	if rc["rights"] != "read" {
		t.Fatalf("create_session of a read template: %v", rc)
	}
	if got := rcall(t, cs2, "get_session", map[string]any{"session_id": rsid}); got["rights"] != "read" {
		t.Fatalf("get_session of a read session: %v", got)
	}
	if out := reply(&testClient{cs2}, rsid, "rehearsal-read-0002", "write a file and run a command"); strings.Contains(out, "wrote=") {
		t.Fatalf("a read session wrote: %s", out)
	}
	for _, f := range []string{"made.txt", "ran.txt"} {
		if _, err := os.Stat(filepath.Join(workDir(rid, "proj"), f)); err == nil {
			t.Fatalf("a read workspace has %s", f)
		}
	}
	rdir := workDir(rid, "proj")
	view, ok := r.spawner().ContainerView(rdir)
	if !ok || view.Rights != "read" {
		t.Fatalf("the read workspace's view: %+v %v", view, ok)
	}
	ctr, _ := claudecode.ContainerTranscript(view.ClaudeHost, filepath.Join(r.state, string(rid), "claude", "projects", "-work-proj", e2eUUID+".jsonl"))
	argv, err := claudecode.BuildContainerWorkArgv(claudecode.ContainerWorkArgvConfig{UUID: e2eUUID, MaxTurns: 3, Root: view.Dir, Transcript: ctr})
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.spawner().Start(runner.Spec{Path: "/opt/claude/bin/claude", Argv: argv, Env: []string{"CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1"}, Dir: rdir})
	var we *workspace.Error // the refusal is a StartRefusal wrapping the closed workspace error (R1868-C P3-2)
	if !errors.As(err, &we) || we.Reason != workspace.ReasonWorkOff {
		t.Fatalf("the work argv in a read workspace: %v", err)
	}
	for _, c := range r.runExecs() {
		if len(c) > 1 && c[0] != docker.AgentPath && strings.Contains(strings.Join(c, " "), string(rid)) {
			t.Fatalf("an exec ran for the refused work run: %v", c)
		}
	}

	// 6. a workspace made before this release (its container has no rights label) is read, whatever its template says now
	delete(r.d.Containers[docker.ContainerName(wid)].Labels, docker.LabelRights)
	if got := rcall(t, cs2, "get_session", map[string]any{"session_id": sid}); got["rights"] != "read" {
		t.Fatalf("a workspace with no rights label says %v, want read", got["rights"])
	}
	if out := reply(&testClient{cs2}, sid, "rehearsal-work-0005", "write a file and run a command"); strings.Contains(out, "wrote=") {
		t.Fatalf("a workspace with no rights label wrote: %s", out)
	}
}

// testClient is an MCP client session of the rehearsal.
type testClient struct{ cs *sdk.ClientSession }
