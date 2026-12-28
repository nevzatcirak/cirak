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

const clearWS = "ws_abcdefghijklmnopqrstuvwxyz"

// cacheActor is the lifecycle manager's ClearCache as the admin adapter sees it.
type cacheActor struct {
	ids     []workspace.ID
	err     error
	removed []workspace.ID
	rerr    error
}

func (c *cacheActor) StartNow(context.Context, workspace.ID) error             { return nil }
func (c *cacheActor) StopNow(context.Context, workspace.ID) error              { return nil }
func (c *cacheActor) StopAnyway(context.Context, workspace.ID) error           { return nil }
func (c *cacheActor) ArchiveAgent(context.Context, workspace.ID, string) error { return nil }
func (c *cacheActor) Remove(_ context.Context, id workspace.ID) error {
	c.removed = append(c.removed, id)
	return c.rerr
}
func (c *cacheActor) ClearCache(_ context.Context, id workspace.ID) error {
	c.ids = append(c.ids, id)
	return c.err
}

// clearCLI runs `cirak workspace cache clear` against a real admin socket served by openAdmin with the adapter of the manager's ClearCache.
func clearCLI(t *testing.T, actor *cacheActor, args ...string) (int, string, string) {
	t.Helper()
	path := filepath.Join(adminDir(t), "admin.sock")
	srv, err := openAdmin(envOf(map[string]string{"CIRAK_ADMIN_SOCKET": path}), false, &countingReleaser{}, nil, adminWorkspaceClear{actor}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	var out, errb bytes.Buffer
	code := runWorkspace(append([]string{"cache", "clear"}, args...), appsDeps{ctx: context.Background(), stdout: &out, stderr: &errb, env: envOf(map[string]string{"CIRAK_ADMIN_SOCKET": path})})
	return code, out.String(), errb.String()
}

// WS-CLEAN-2 (ADR-038 A12 section 4): `cirak workspace cache clear <id> --ticket T` asks the Bridge's lifecycle manager through the service user's admin socket, prints the JSON
// answer and exits 0; a refusal prints its closed word and exits 1; a usage error asks nothing and exits 2.
func TestTheCacheClearCommandAsksTheManagerThroughTheAdminSocket(t *testing.T) {
	actor := &cacheActor{}
	code, out, errb := clearCLI(t, actor, clearWS, "--ticket", "OPS-7")
	if code != 0 || !strings.Contains(out, `"outcome": "cleared"`) || !strings.Contains(out, clearWS) {
		t.Fatalf("clear = %d\n%s\n%s", code, out, errb)
	}
	if len(actor.ids) != 1 || actor.ids[0] != clearWS {
		t.Fatalf("the manager was asked %v", actor.ids)
	}
	actor = &cacheActor{err: &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonBusy}}
	code, out, errb = clearCLI(t, actor, clearWS, "--ticket", "OPS-7")
	if code != 1 || !strings.Contains(out, `"workspace_busy"`) || !strings.Contains(errb, "workspace_busy") || !strings.Contains(errb, "Stop the workspace") {
		t.Fatalf("a running workspace: %d\n%s\n%s", code, out, errb)
	}
	actor = &cacheActor{err: &workspace.Error{Code: workspace.CodeUpstream, Reason: "DAEMONSECRET /var/lib/docker"}}
	code, out, errb = clearCLI(t, actor, clearWS, "--ticket", "OPS-7")
	if code != 1 || strings.Contains(out+errb, "DAEMONSECRET") || !strings.Contains(out, "workspace_unavailable") {
		t.Fatalf("a daemon's text: %d\n%s\n%s", code, out, errb)
	}
}

func TestTheCacheClearCommandRefusesAUsageErrorAndAsksNothing(t *testing.T) {
	for name, args := range map[string][]string{
		"no ticket":         {clearWS},
		"a bad ticket":      {clearWS, "--ticket", "a b"},
		"no workspace":      {"--ticket", "T"},
		"a bad workspace":   {"ws_AAAA", "--ticket", "T"},
		"two workspaces":    {clearWS, clearWS, "--ticket", "T"},
		"an unknown flag":   {clearWS, "--ticket", "T", "--all"},
		"a path":            {"/var/lib/cirak/" + clearWS, "--ticket", "T"},
		"the flag after it": {"--ticket", "T", clearWS, "extra"},
	} {
		actor := &cacheActor{}
		if code, _, _ := clearCLI(t, actor, args...); code != 2 || len(actor.ids) != 0 {
			t.Errorf("%s: exit %d, the manager asked %v", name, code, actor.ids)
		}
	}
	var errb bytes.Buffer
	if code := runWorkspace([]string{"cache", "clear", clearWS, "--ticket", "T"}, appsDeps{ctx: context.Background(), stdout: &bytes.Buffer{}, stderr: &errb, env: envOf(nil)}); code != 2 || !strings.Contains(errb.String(), "no admin socket") {
		t.Errorf("no socket: %d %s", code, errb.String())
	}
	for _, sub := range [][]string{{"cache"}, {"cache", "list"}, {"cache", "size", clearWS}} {
		if code := runWorkspace(sub, appsDeps{ctx: context.Background(), stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}, env: envOf(nil)}); code != 2 {
			t.Errorf("%v: %d", sub, code)
		}
	}
}

// main gives the admin socket the workspace runtime's ClearCache (a runtime without a manager gives none: the operation is then refused "not available").
func TestMainGivesTheAdminSocketTheWorkspacesClear(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "openAdmin(env, cfg.readOnly, runs, claudeRelease, wsrt.AdminClear(), wsrt.AdminRemove())") {
		t.Fatal("main does not hand the admin socket the workspace runtime's clear")
	}
	if (*workspaceRuntime)(nil).AdminClear() != nil || (&workspaceRuntime{}).AdminClear() != nil {
		t.Fatal("a runtime without a manager has a clear")
	}
}
