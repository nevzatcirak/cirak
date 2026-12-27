//go:build linux

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// deleteCLI runs `cirak workspace delete` against a real admin socket served by openAdmin with the adapter of the manager's Remove; stdin is what the person types.
func deleteCLI(t *testing.T, actor *cacheActor, stdin string, args ...string) (int, string, string) {
	t.Helper()
	path := filepath.Join(adminDir(t), "admin.sock")
	srv, err := openAdmin(envOf(map[string]string{"CIRAK_ADMIN_SOCKET": path}), false, &countingReleaser{}, nil, nil, adminWorkspaceRemove{actor})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	var out, errb bytes.Buffer
	code := runWorkspace(append([]string{"delete"}, args...), appsDeps{ctx: context.Background(), stdout: &out, stderr: &errb, stdin: strings.NewReader(stdin), env: envOf(map[string]string{"CIRAK_ADMIN_SOCKET": path})})
	return code, out.String(), errb.String()
}

// WS-DELETE-2 (ADR-038 A14 slice 3): the command shows what is kept and lost, asks for the ID again, and only a typed ID (or --yes) asks the Bridge.
func TestTheDeleteCommandShowsTheTextAndRemovesOnlyOnTheTypedID(t *testing.T) {
	actor := &cacheActor{}
	code, out, errb := deleteCLI(t, actor, clearWS+"\n", clearWS, "--ticket", "OPS-9")
	if code != 0 || !strings.Contains(out, `"outcome": "removed"`) || len(actor.removed) != 1 || actor.removed[0] != clearWS {
		t.Fatalf("delete = %d, removed %v\n%s\n%s", code, actor.removed, out, errb)
	}
	for _, want := range []string{"KEPT:", "git bundle of every branch", "LOST:", "stashes", "reflog", "caches and downloads", "archived", "Type the workspace ID (" + clearWS + ")"} {
		if !strings.Contains(out, want) {
			t.Errorf("the text lacks %q:\n%s", want, out)
		}
	}
	for _, typed := range []string{"\n", "yes\n", "y\n", clearWS + "x\n", " " + clearWS + "\n", strings.ToUpper(clearWS) + "\n", "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa\n", ""} {
		actor = &cacheActor{}
		code, _, errb = deleteCLI(t, actor, typed, clearWS, "--ticket", "OPS-9")
		if code != 1 || len(actor.removed) != 0 || !strings.Contains(errb, "not confirmed") {
			t.Errorf("typed %q: exit %d, removed %v, %s", typed, code, actor.removed, errb)
		}
	}
	actor = &cacheActor{}
	code, out, errb = deleteCLI(t, actor, "", clearWS, "--ticket", "OPS-9", "--yes")
	if code != 0 || len(actor.removed) != 1 || strings.Contains(out, "KEPT:") {
		t.Errorf("--yes: %d %v\n%s\n%s", code, actor.removed, out, errb)
	}
}

func TestTheDeleteCommandSaysARefusalByItsClosedWordAndNothingOfADaemon(t *testing.T) {
	for word, sentence := range map[string]string{workspace.ReasonStashes: "stashes", workspace.ReasonBusy: "in use", workspace.ReasonExportOverBound: "artifact_max_bytes", workspace.ReasonDeleteOff: "turned"} {
		actor := &cacheActor{rerr: &workspace.Error{Code: workspace.CodeForbidden, Reason: word}}
		code, out, errb := deleteCLI(t, actor, "", clearWS, "--ticket", "T", "--yes")
		if code != 1 || !strings.Contains(out, `"`+word+`"`) || !strings.Contains(errb, "refused ("+word+")") || !strings.Contains(errb, sentence) {
			t.Errorf("%s: %d\n%s\n%s", word, code, out, errb)
		}
	}
	actor := &cacheActor{rerr: &workspace.Error{Code: workspace.CodeUpstream, Reason: "DAEMONSECRET /var/lib/docker"}}
	code, out, errb := deleteCLI(t, actor, "", clearWS, "--ticket", "T", "--yes")
	if code != 1 || strings.Contains(out+errb, "DAEMONSECRET") || !strings.Contains(out, "workspace_unavailable") {
		t.Fatalf("a daemon's text: %d\n%s\n%s", code, out, errb)
	}
}

func TestTheDeleteCommandRefusesAUsageErrorAndAsksNothing(t *testing.T) {
	for name, args := range map[string][]string{
		"no ticket":         {clearWS, "--yes"},
		"a bad ticket":      {clearWS, "--ticket", "a b", "--yes"},
		"no workspace":      {"--ticket", "T", "--yes"},
		"a bad workspace":   {"ws_AAAA", "--ticket", "T", "--yes"},
		"two workspaces":    {clearWS, clearWS, "--ticket", "T", "--yes"},
		"an unknown flag":   {clearWS, "--ticket", "T", "--all"},
		"a path":            {"/var/lib/cirak/" + clearWS, "--ticket", "T", "--yes"},
		"the flag after it": {"--ticket", "T", clearWS, "extra"},
	} {
		actor := &cacheActor{}
		if code, _, _ := deleteCLI(t, actor, clearWS+"\n", args...); code != 2 || len(actor.removed) != 0 {
			t.Errorf("%s: exit %d, removed %v", name, code, actor.removed)
		}
	}
	var errb bytes.Buffer
	if code := runWorkspace([]string{"delete", clearWS, "--ticket", "T", "--yes"}, appsDeps{ctx: context.Background(), stdout: &bytes.Buffer{}, stderr: &errb, env: envOf(nil)}); code != 2 || !strings.Contains(errb.String(), "no admin socket") {
		t.Errorf("no socket: %d %s", code, errb.String())
	}
}

// main hands the admin socket the workspace runtime's removal; a runtime without a manager has none.
func TestMainGivesTheAdminSocketTheWorkspacesRemoval(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "wsrt.AdminClear(), wsrt.AdminRemove())") {
		t.Fatal("main does not hand the admin socket the workspace runtime's removal")
	}
	if (*workspaceRuntime)(nil).AdminRemove() != nil || (&workspaceRuntime{}).AdminRemove() != nil {
		t.Fatal("a runtime without a manager has a removal")
	}
}
