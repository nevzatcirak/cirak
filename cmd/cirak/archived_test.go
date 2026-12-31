package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ARCHIVE-PAGES (task #2722 item 4): the archived agents of a project are read from their exports: <artifact_dir>/<id>/<stamp>/ holding "<agent>.refs" (only an agent's export writes refs),
// for every workspace record of the project. The date is the stamp's, the size the sum of the export's regular files.

func TestTheArchivedAgentsOfAProjectAreReadFromTheirExports(t *testing.T) {
	dir := t.TempDir()
	a, b, c := workspace.ID("ws_"+strings.Repeat("a", 26)), workspace.ID("ws_"+strings.Repeat("b", 26)), workspace.ID("ws_"+strings.Repeat("c", 26))
	put := func(id workspace.ID, stamp string, files map[string]string) {
		d := filepath.Join(dir, string(id), stamp)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		for n, body := range files {
			if err := os.WriteFile(filepath.Join(d, n), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	put(a, "20261220T090000Z", map[string]string{"repos": "sinan\n", "sinan.refs": "r", "sinan.work.bundle": strings.Repeat("x", 3000), "manifest.json": "{}"})
	put(a, "20261229T090000Z", map[string]string{"repos": "bir\n", "bir.refs": "r", "bir.working-tree.diff": "dd"})
	put(a, "20261201T090000Z", map[string]string{"repos": "main\n", "main.work.bundle": "whole"}) // a whole workspace's export: no refs
	put(a, "not-a-stamp", map[string]string{"x.refs": "r"})
	put(b, "20261225T090000Z", map[string]string{"kindi.refs": "r"})  // another project's workspace
	put(c, "20261226T090000Z", map[string]string{"hopper.refs": "r"}) // a deleted workspace of the project: its archive stays
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, string(a), "20261220T090000Z", "link.refs")); err != nil {
		t.Fatal(err)
	}
	recs := []workspace.Record{
		{ID: a, Binding: workspace.Binding{Project: "api"}}, {ID: b, Binding: workspace.Binding{Project: "web"}},
		{ID: c, Status: workspace.StatusDeleted, Binding: workspace.Binding{Project: "api", Workspace: "old"}},
	}
	list := func(context.Context) ([]workspace.Record, error) { return recs, nil }
	got, err := archivedAgents(context.Background(), dir, list, "api")
	if err != nil || len(got) != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	want := map[string]dashboard.ArchivedAgent{
		"sinan":  {Name: "sinan", Workspace: "main", At: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC), Bytes: int64(len("sinan\n") + 1 + 3000 + 2)},
		"bir":    {Name: "bir", Workspace: "main", At: time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC), Bytes: int64(len("bir\n") + 1 + 2)},
		"hopper": {Name: "hopper", Workspace: "old", At: time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC), Bytes: 1},
	}
	for _, g := range got {
		if w, ok := want[g.Name]; !ok || g != w {
			t.Errorf("%+v, want %+v", g, w)
		}
	}
	if got, err := archivedAgents(context.Background(), dir, list, "none"); err != nil || len(got) != 0 {
		t.Errorf("a project with no workspace: %+v %v", got, err)
	}
	if _, err := archivedAgents(context.Background(), dir, func(context.Context) ([]workspace.Record, error) { return nil, errors.New("x") }, "api"); err == nil {
		t.Error("records that cannot be read are no archives")
	}
	p := &projectPages{}
	if _, err := p.ArchivedAgents(context.Background(), "api"); !errors.Is(err, dashboard.ErrNoArchives) {
		t.Errorf("a Bridge without an artifact directory: %v", err)
	}
}

// The project pages are given the archives of workspace.artifact_dir (source pin: projectPagesSource needs a whole runtime).
func TestTheProjectPagesReadTheArchivesOfTheArtifactDirectory(t *testing.T) {
	if s := mustRead(t, "projectpages.go"); !strings.Contains(s, "return archivedAgents(ctx, dir, reg.List, project)") || !strings.Contains(s, `dir, reg := rt.artifactDir, rt.Registry(); dir != ""`) {
		t.Error("projectpages.go does not read the archives of the artifact directory")
	}
}
