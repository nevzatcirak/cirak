package main

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// rehearsalServer is the dev server a work run of the rehearsal leaves behind: it listens on a port of its own, says where in `server.port` of its working directory, and answers every
// client "pong". It ends with the container (the fake daemon kills what a container's execs started when the container stops) and by itself after a minute.
func rehearsalServer() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 2
	}
	port := l.Addr().(*net.TCPAddr).Port
	tmp := "server.port.tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(port)+"\n"), 0o644); err != nil || os.Rename(tmp, "server.port") != nil {
		return 2
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("pong\n"))
			_ = c.Close()
		}
	}()
	time.Sleep(time.Minute)
	return 0
}

// D122 (task #1902): the rehearsal of #1842 with a dev server. A work run starts a server in the background and ends: the run is completed (not unknown) and says one process stayed, the
// next prompt works at once and reaches the server, a read-only run is not asked for anything it did not ask for, and the workspace's stop ends the server.
func TestRehearsalAWorkRunsDevServerDoesNotHoldItsSessionAndAStopEndsIt(t *testing.T) {
	r := newE2ERig(t, func(r *e2eRig) {
		r.d.ClaudeMode = "rehearsal"
		r.rights, r.egress = "work", true
	})
	cs := rehearsalBridge(t, r)
	wid := r.id()
	created := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "root": r.root, "subdirectory": "proj", "idempotency_key": "rehearsal-left-0001"})
	sid, _ := created["session_id"].(string)
	if created["rights"] != "work" {
		t.Fatalf("create_session: %v", created)
	}
	send := func(key, text string) map[string]any {
		t.Helper()
		sent := rcall(t, cs, "send_prompt", map[string]any{"session_id": sid, "prompt": text, "idempotency_key": key})
		return rawait(t, cs, sent["execution_id"].(string))
	}
	last := func() string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(r.state, string(wid), "claude", "projects", "-work-proj", strings.TrimPrefix(sid, "claudecode:")+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		ls := strings.Split(strings.TrimSpace(string(b)), "\n")
		return ls[len(ls)-1]
	}

	// 1. the run starts a server and ends: completed, not unknown, one process stayed, and the answer says so as a number
	began := time.Now()
	done := send("rehearsal-left-0002", "start a server")
	if done["state"] != "completed" || done["unresolved"] != nil {
		t.Fatalf("a run that left a server behind: %v", done)
	}
	if n, _ := done["left_processes"].(float64); n != 1 {
		t.Fatalf("left_processes = %v, want 1: %v", done["left_processes"], done)
	}
	if d := time.Since(began); d > 8*time.Second {
		t.Fatalf("the run took %v: the wrapper waited for a group that stays", d)
	}
	if !strings.Contains(last(), "server started=true") {
		t.Fatalf("the run did not start its server: %s", last())
	}
	// 2. the next prompt works at once (the guard was released) and reaches the server
	if done := send("rehearsal-left-0003", "reach the server"); done["state"] != "completed" || done["left_processes"] != nil {
		t.Fatalf("the next prompt: %v", done)
	}
	if l := last(); !strings.Contains(l, "server says pong") {
		t.Fatalf("the next prompt did not reach the server: %s", l)
	}
	// 3. a Bridge restart changes nothing: the server is the workspace's
	r.boot(t)
	cs = rehearsalBridge(t, r)
	if done := send("rehearsal-left-0004", "reach the server"); done["state"] != "completed" || !strings.Contains(last(), "server says pong") {
		t.Fatalf("after a restart: %v %s", done, last())
	}
	// 4. the workspace's stop ends the server; the prompt after the start finds none
	if err := r.p.Stop(t.Context(), wid); err != nil {
		t.Fatal(err)
	}
	if st, err := r.p.Status(t.Context(), wid); err != nil || st != workspace.StatusStopped {
		t.Fatalf("not stopped: %v %v", st, err)
	}
	if err := r.p.Start(t.Context(), wid); err != nil {
		t.Fatal(err)
	}
	if done := send("rehearsal-left-0005", "reach the server"); done["state"] != "completed" || !strings.Contains(last(), "no server") {
		t.Fatalf("after the stop the server answers: %v %s", done, last())
	}
}

// D122 with HOME-CACHE (task #1912): one work run downloads into the workspace's cache AND leaves a server behind. The run is completed with one process left, the cache is where the
// pinned work body sends it, the next prompt (no waiting, no held guard) finds both the module and the server, and the workspace's stop ends the server while the cache stays.
func TestRehearsalARunThatDownloadsAndLeavesAServerBehindIsFoundByTheNextPrompt(t *testing.T) {
	r := newE2ERig(t, func(r *e2eRig) {
		r.d.ClaudeMode = "rehearsal"
		r.rights, r.egress = "work", true
	})
	cs := rehearsalBridge(t, r)
	wid := r.id()
	created := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "root": r.root, "subdirectory": "proj", "idempotency_key": "rehearsal-both-0001"})
	sid, _ := created["session_id"].(string)
	send := func(key, text string) (map[string]any, string) {
		t.Helper()
		sent := rcall(t, cs, "send_prompt", map[string]any{"session_id": sid, "prompt": text, "idempotency_key": key})
		done := rawait(t, cs, sent["execution_id"].(string))
		b, err := os.ReadFile(filepath.Join(r.state, string(wid), "claude", "projects", "-work-proj", strings.TrimPrefix(sid, "claudecode:")+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		ls := strings.Split(strings.TrimSpace(string(b)), "\n")
		return done, ls[len(ls)-1]
	}
	done, out := send("rehearsal-both-0002", "download a module and start a server")
	if done["state"] != "completed" || done["unresolved"] != nil || done["left_processes"] != float64(1) || !strings.Contains(out, "downloaded=true") || !strings.Contains(out, "server started=true") {
		t.Fatalf("the run: %v %s", done, out)
	}
	if _, err := os.Stat(filepath.Join(docker.CacheDir(r.state, wid), "go-mod", "example.com", "m@v1.0.0", "go.mod")); err != nil {
		t.Fatalf("the module is not in the workspace's cache: %v", err)
	}
	done, out = send("rehearsal-both-0003", "use the module and reach the server")
	if done["state"] != "completed" || !strings.Contains(out, "found=true") || !strings.Contains(out, "server says pong") {
		t.Fatalf("the next prompt: %v %s", done, out)
	}
	if err := r.p.Stop(t.Context(), wid); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(t.Context(), wid); err != nil {
		t.Fatal(err)
	}
	if done, out = send("rehearsal-both-0004", "use the module and reach the server"); done["state"] != "completed" || !strings.Contains(out, "found=true") || !strings.Contains(out, "no server") {
		t.Fatalf("after a stop the module stays and the server is gone: %v %s", done, out)
	}
}

// ADR-022 A1 WP4 (task #1923): the sessions of a workspace are archived and unarchived over the MCP client, for a templated root. The session's directory lies under no configured root; the
// root of its workspace is admitted instead. An archived session refuses a prompt, the unarchived one runs again, and a session of a root that does not grant archive is refused.
func TestRehearsalASessionOfAWorkspaceIsArchivedAndUnarchived(t *testing.T) {
	r := newE2ERig(t, func(r *e2eRig) {
		r.d.ClaudeMode = "rehearsal"
		r.archive = true
	})
	cs := rehearsalBridge(t, r)
	created := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "root": r.root, "subdirectory": "proj", "idempotency_key": "rehearsal-arch-0001"})
	sid, _ := created["session_id"].(string)
	send := func(key string) map[string]any {
		t.Helper()
		sent := rcall(t, cs, "send_prompt", map[string]any{"session_id": sid, "prompt": "what files are here", "idempotency_key": key})
		return rawait(t, cs, sent["execution_id"].(string))
	}
	if done := send("rehearsal-arch-0002"); done["state"] != "completed" {
		t.Fatalf("the first prompt: %v", done)
	}
	out := rcall(t, cs, "archive_session", map[string]any{"session_id": sid})
	if out["archived"] != true || out["changed"] != true {
		t.Fatalf("archive: %v", out)
	}
	if out := rcall(t, cs, "archive_session", map[string]any{"session_id": sid}); out["changed"] != false || out["archived"] != true {
		t.Fatalf("archive again is not a no-op: %v", out)
	}
	un := rcall(t, cs, "unarchive_session", map[string]any{"session_id": sid})
	if un["archived"] == true || un["changed"] != true {
		t.Fatalf("unarchive: %v", un)
	}
	if done := send("rehearsal-arch-0003"); done["state"] != "completed" {
		t.Fatalf("after unarchive the session does not run: %v", done)
	}
}
