package docker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// IDLE-MAIN (D118, found live on rc.20): a Claude workspace's container had no main process of ours, so it ran its image's own command (a Debian image's `bash`), which ends at once
// without a terminal, and the probes of the start raced the exit. The provider now names the main process itself: the wrapper's `idle` from the read-only volume.

func idleBodyJSON(t *testing.T, b ContainerBody) map[string]any {
	t.Helper()
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestABodyWithAppsNamesTheWrappersIdleAsItsMainProcessAndNoEntrypoint(t *testing.T) {
	b := BuildBody(goTemplate(t), wsA, bridg, state, "10001", "", appsDir)
	m := idleBodyJSON(t, b)
	cmd := strs(m["Cmd"])
	if len(cmd) != 2 || cmd[0] != WrapperPath || cmd[1] != "idle" {
		t.Errorf("Cmd %v, want [%s idle]", cmd, WrapperPath)
	}
	ep, ok := m["Entrypoint"].([]any)
	if !ok || len(ep) != 0 {
		t.Errorf("Entrypoint %#v, want the empty list (an image's own ENTRYPOINT must not wrap the process)", m["Entrypoint"])
	}
	raw, _ := json.Marshal(b)
	if !strings.Contains(string(raw), `"Entrypoint":[]`) {
		t.Errorf("the empty entrypoint is not in the wire body: %s", raw)
	}
}

func TestABodyWithoutAppsNamesNoCommandAndSaysNothingOfTheEntrypoint(t *testing.T) {
	m := idleBodyJSON(t, BuildBody(goTemplate(t), wsA, bridg, state, "10001", "", ""))
	if _, ok := m["Cmd"]; ok {
		t.Errorf("a body with no volume names a command: %v", m["Cmd"])
	}
	if _, ok := m["Entrypoint"]; ok {
		t.Errorf("a body with no volume says something of the entrypoint: %v", m["Entrypoint"])
	}
	// the egress proxy's body is the image's own, as before
	px := idleBodyJSON(t, BuildProxyBody(wsA, bridg, "proxy@sha256:"+strings.Repeat("a", 64), "10002", nil))
	if _, ok := px["Cmd"]; ok {
		t.Error("the proxy's body names a command")
	}
	if _, ok := px["Entrypoint"]; ok {
		t.Error("the proxy's body says something of the entrypoint")
	}
}

func TestOpenCodeKeepsItsOwnCommandAndNeverAnImagesEntrypoint(t *testing.T) {
	b := openCodeBody(BuildBody(goTemplate(t), wsA, bridg, state, "10001", "", appsDir), wsA, "opencode")
	m := idleBodyJSON(t, b)
	cmd := strs(m["Cmd"])
	if len(cmd) == 0 || cmd[0] != "opencode" {
		t.Errorf("OpenCode's command is %v", cmd)
	}
	if ep, ok := m["Entrypoint"].([]any); !ok || len(ep) != 0 {
		t.Errorf("OpenCode's Entrypoint %#v, want the empty list", m["Entrypoint"])
	}
}

// An OpenCode template with no apps has no volume: the entrypoint line of openCodeBody is the only thing that clears the image's ENTRYPOINT there.
func TestOpenCodeWithNoAppsStillClearsTheImagesEntrypoint(t *testing.T) {
	b := openCodeBody(BuildBody(goTemplate(t), wsA, bridg, state, "10001", "", ""), wsA, "opencode")
	m := idleBodyJSON(t, b)
	if cmd := strs(m["Cmd"]); len(cmd) == 0 || cmd[0] != "opencode" {
		t.Errorf("OpenCode's command is %v", cmd)
	}
	if ep, ok := m["Entrypoint"].([]any); !ok || len(ep) != 0 {
		t.Errorf("OpenCode's Entrypoint with no apps %#v, want the empty list", m["Entrypoint"])
	}
}

func TestAClaudeWorkspaceStaysUpAfterItsStartOnAnImageWhoseOwnCommandEnds(t *testing.T) {
	r := newAppsRig(t, allAppsJSON, nil) // the fake image is a Debian one: its own command ends at once
	ctx := context.Background()
	if _, err := r.p.Create(ctx, claudeSpec); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatalf("a Claude workspace did not start: %v", err)
	}
	if !r.d.Running(ContainerName(wsA)) {
		t.Fatal("the container is not running after its start")
	}
	st, err := r.p.Status(ctx, wsA)
	if err != nil || st != workspace.StatusRunning {
		t.Errorf("status %v %v", st, err)
	}
}

func TestAContainerThatEndedAtOnceIsRefusedAsEndedAndStopsAndNeverAsAnAppThatCannotRun(t *testing.T) {
	r := newAppsRig(t, allAppsJSON, nil)
	ctx := context.Background()
	// a template of no part of ours has no main process of ours: the Debian image's own command ends at once
	if _, err := r.p.Create(ctx, workspace.Spec{ID: wsA, Root: "/srv/work/proj", Template: "plain"}); err != nil {
		t.Fatal(err)
	}
	err := r.p.Start(ctx, wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonContainerExited)
	if c := r.d.ExecCmds(); len(c) != 0 {
		t.Errorf("a probe was run in a container that had ended: %v", c)
	}
	if st, _ := r.p.Status(ctx, wsA); st == workspace.StatusRunning {
		t.Error("the workspace is recorded as running")
	}
}

func TestAnOldWrapperWithoutIdleIsRefusedWithAWordThatSaysSo(t *testing.T) {
	r := newAppsRig(t, allAppsJSON, nil)
	r.d.OldWrapper = true // the volume holds a wrapper built before `idle`: it refuses the command line (125) and the container ends
	ctx := context.Background()
	if _, err := r.p.Create(ctx, claudeSpec); err != nil {
		t.Fatal(err)
	}
	err := r.p.Start(ctx, wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonWrapperOld)
	if strings.Contains(err.Error(), "125") || strings.Contains(err.Error(), "DAEMON") {
		t.Errorf("the refusal carries the exit code or the daemon's text: %v", err)
	}
	if c := r.d.ExecCmds(); len(c) != 0 {
		t.Errorf("a probe was run: %v", c)
	}
}

// The probe can meet the end: the container runs when the start is read and has ended when the probe asks for an exec. That is told as the end, not as an app that cannot run and not as
// an unavailable daemon.
func TestAContainerThatEndsBetweenItsStartAndItsProbeIsToldAsEnded(t *testing.T) {
	r := newAppsRig(t, allAppsJSON, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, claudeSpec); err != nil {
		t.Fatal(err)
	}
	n := 0
	r.d.Mu.Lock()
	r.d.AfterInspect = func() { // runs after each container inspect: the first one (the start's read) said running; the container ends right after it
		r.d.Mu.Lock()
		defer r.d.Mu.Unlock()
		if n++; n == 1 {
			r.d.Containers[ContainerName(wsA)].State = "exited"
		}
	}
	r.d.Mu.Unlock()
	err := r.p.Start(ctx, wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonContainerExited)
}
