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
