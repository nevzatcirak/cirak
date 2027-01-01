package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/archives"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// ARCHIVE-POLICY (task #2723): the Home notice a week before, and no sweep without an artifact directory or in a read-only process.

func TestTheHomeNoticeComesOnlyInTheWeekBeforeAnExportIsDue(t *testing.T) {
	dir := t.TempDir()
	_ = os.Chmod(dir, 0o755)
	ws := workspace.ID("ws_abcdefghijklmnopqrstuvwxyz")
	at := time.Date(2026, 12, 13, 10, 20, 30, 0, time.UTC)
	res, err := wslife.Export(t.Context(), dir, ws, oneItem{[]string{"a.bundle"}, []string{"B"}}, 1<<20, at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := archives.AppendArchive(dir, archives.Archive{Stamp: res.Stamp, Receipt: res.Manifest, Workspace: string(ws), Name: "main", Project: "p", Agent: "hopper", At: at, Bytes: res.Bytes, Files: res.Files}); err != nil {
		t.Fatal(err)
	}
	env := func(k string) string {
		if k == "CIRAK_WORKSPACE_ARTIFACT_DIR" {
			return dir
		}
		return ""
	}
	at83 := at.Add(83 * 24 * time.Hour)
	f := archiveNotice(env, func() time.Time { return at83 })
	if n := f(); len(n) != 0 {
		t.Fatalf("with the default (never): %+v", n)
	}
	if err := archives.WritePolicy(dir, 90); err != nil {
		t.Fatal(err)
	}
	n := f()
	if len(n) != 1 || n[0].Level != "warn" || !strings.Contains(n[0].Text, "1 archived agent is deleted within a week") || !strings.Contains(n[0].Text, "/archived") {
		t.Fatalf("a week before: %+v", n)
	}
	if n := archiveNotice(env, func() time.Time { return at.Add(60 * 24 * time.Hour) })(); len(n) != 0 {
		t.Errorf("two months before: %+v", n)
	}
	if archiveNotice(func(string) string { return "" }, time.Now) != nil {
		t.Error("a notice without an artifact directory")
	}
	if stop := startArchiveSweep(func(string) string { return "" }, false, time.Now); stop == nil {
		t.Error("no stop")
	} else {
		stop()
	}
	startArchiveSweep(env, true, time.Now)()
}

// ARCHIVES-ALL (#3051): the notice counts a workspace or a project copy only once the person chose that kind, and then says "archives".
func TestTheHomeNoticeCountsAWorkspaceExportOnlyAfterThePersonChoseWorkspaces(t *testing.T) {
	dir := t.TempDir()
	_ = os.Chmod(dir, 0o755)
	at := time.Date(2026, 12, 13, 10, 20, 30, 0, time.UTC)
	if _, err := wslife.Export(t.Context(), dir, workspace.ID("ws_bbcdefghijklmnopqrstuvwxyz"), oneItem{[]string{"a.bundle"}, []string{"B"}}, 1<<20, at); err != nil {
		t.Fatal(err)
	}
	env := func(k string) string {
		if k == "CIRAK_WORKSPACE_ARTIFACT_DIR" {
			return dir
		}
		return ""
	}
	f := archiveNotice(env, func() time.Time { return at.Add(83 * 24 * time.Hour) })
	if err := archives.WritePolicyAlso(dir, 90, 0); err != nil {
		t.Fatal(err)
	}
	if n := f(); len(n) != 0 {
		t.Fatalf("workspaces not chosen: %+v", n)
	}
	if err := archives.WritePolicyAlso(dir, 90, archives.AlsoProjects); err != nil {
		t.Fatal(err)
	}
	if n := f(); len(n) != 0 {
		t.Fatalf("only projects chosen: %+v", n)
	}
	if err := archives.WritePolicyAlso(dir, 90, archives.AlsoWorkspaces); err != nil {
		t.Fatal(err)
	}
	n := f()
	if len(n) != 1 || n[0].Label != "Archives" || !strings.Contains(n[0].Text, "1 archive is deleted within a week") {
		t.Fatalf("workspaces chosen: %+v", n)
	}
}
