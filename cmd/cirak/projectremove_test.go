package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

func TestTheWorkspacesOfAProjectAreThoseBoundToItAndAnUnreadableListIsAnError(t *testing.T) {
	mk := func(id, project string) workspace.Record {
		r := workspace.Record{ID: workspace.ID(id)}
		r.Binding.Project = project
		return r
	}
	list := func(context.Context) ([]workspace.Record, error) {
		return []workspace.Record{mk("w1", "shyntr"), mk("w2", "other"), mk("w3", "shyntr"), mk("w4", "")}, nil
	}
	got, err := workspacesOfProject(list)(context.Background(), "shyntr")
	if err != nil || !reflect.DeepEqual(got, []string{"w1", "w3"}) {
		t.Fatalf("%v %v", got, err)
	}
	if got, err := workspacesOfProject(list)(context.Background(), "nobody"); err != nil || len(got) != 0 {
		t.Errorf("a project with none: %v %v", got, err)
	}
	bad := func(context.Context) ([]workspace.Record, error) { return nil, errors.New("boom") }
	if got, err := workspacesOfProject(bad)(context.Background(), "shyntr"); err == nil || got != nil {
		t.Errorf("an unreadable list: %v %v", got, err)
	}
}

func TestOnlyAProcessThatWritesTheRegistryCanRemoveAProject(t *testing.T) {
	if projectRemover(fn(map[string]string{}), nil, nil) != nil {
		t.Error("a remover without projects")
	}
	f := newOnboardFixture(t, false)
	w, err := openProjects(fn(f.env), false, false)
	if err != nil || w == nil {
		t.Fatalf("open: %v", err)
	}
	defer w.Close()
	if projectRemover(fn(f.env), w, nil) == nil {
		t.Error("a writer has no remover")
	}
	ro, err := openProjects(fn(f.env), false, true)
	if err == nil && ro != nil {
		defer ro.Close()
		if projectRemover(fn(f.env), ro, nil) != nil {
			t.Error("a reader has a remover")
		}
	}
}

func TestTheRemovalLinkIsOfferedOnlyWhereItsPostCanWork(t *testing.T) {
	f := newOnboardFixture(t, false)
	w, err := openProjects(fn(f.env), false, false)
	if err != nil || w == nil {
		t.Fatalf("open: %v", err)
	}
	defer w.Close()
	if !removeOnFor(true, w) || removeOnFor(false, w) || removeOnFor(true, nil) {
		t.Error("the writer with a socket, a writer without one, or no wiring")
	}
	ro, err := openProjects(fn(f.env), false, true)
	if err == nil && ro != nil {
		defer ro.Close()
		if removeOnFor(true, ro) {
			t.Error("a reader offers the link")
		}
	}
}

func archTmp(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "pa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	if err := os.Chmod(d, 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

func emitOf(items ...string) func(projects.ArchiveEmit) (int, error) {
	return func(emit projects.ArchiveEmit) (int, error) {
		for i := 0; i+1 < len(items); i += 2 {
			if err := emit(items[i], strings.NewReader(items[i+1])); err != nil {
				return 0, err
			}
		}
		return 1, nil
	}
}

func TestTheProjectArchiverWritesUnderTheArchiveDirectoryAndHasTheBundleVerified(t *testing.T) {
	d := archTmp(t)
	now := func() time.Time { return time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC) }
	var verified []string
	verify := func(_ context.Context, p string) error { verified = append(verified, p); return nil }
	stamp, err := projectArchiver(d, 1<<20, now)(context.Background(), "shyntr", emitOf("repo.bundle", "B", "worktree.diff", ""), verify)
	if err != nil || stamp != "20261230T120000Z" {
		t.Fatalf("%q %v", stamp, err)
	}
	want := filepath.Join(d, "projects", "shyntr", stamp, "repo.bundle")
	if len(verified) != 1 || verified[0] != want {
		t.Errorf("verified %v, want %s", verified, want)
	}
	if b, err := os.ReadFile(want); err != nil || string(b) != "B" {
		t.Errorf("the bundle: %q %v", b, err)
	}
	// no bundle (a clone with no commit): nothing to verify
	verified = nil
	now2 := func() time.Time { return time.Date(2026, 12, 30, 12, 0, 1, 0, time.UTC) }
	if _, err := projectArchiver(d, 1<<20, now2)(context.Background(), "shyntr", emitOf("worktree.diff", "d"), verify); err != nil || len(verified) != 0 {
		t.Errorf("no bundle: %v %v", err, verified)
	}
}

func TestAnArchiveWhoseBundleDoesNotVerifyIsRemovedAndFails(t *testing.T) {
	d := archTmp(t)
	now := func() time.Time { return time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC) }
	bad := func(context.Context, string) error { return errors.New("pack is bad") }
	if _, err := projectArchiver(d, 1<<20, now)(context.Background(), "shyntr", emitOf("repo.bundle", "B"), bad); err == nil {
		t.Fatal("an archive with a bad bundle counted")
	}
	if es, _ := os.ReadDir(filepath.Join(d, "projects", "shyntr")); len(es) != 0 {
		t.Errorf("the bad archive stays: %v", es)
	}
}

func TestAnArchiveOverItsBoundIsTheClosedErrorOfTheRemover(t *testing.T) {
	d := archTmp(t)
	now := func() time.Time { return time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC) }
	_, err := projectArchiver(d, 10, now)(context.Background(), "shyntr", emitOf("repo.bundle", strings.Repeat("x", 100)), func(context.Context, string) error { return nil })
	if !errors.Is(err, projects.ErrArchiveOverBound) {
		t.Errorf("%v", err)
	}
	if _, err := projectArchiver(d, 1<<20, now)(context.Background(), "../x", emitOf(), nil); err == nil || errors.Is(err, projects.ErrArchiveOverBound) {
		t.Errorf("a bad name: %v", err)
	}
}

func TestTheRemoverArchivesOnlyWhereTheArchiveDirectoryIsSet(t *testing.T) {
	f := newOnboardFixture(t, false)
	w, err := openProjects(fn(f.env), false, false)
	if err != nil || w == nil {
		t.Fatalf("open: %v", err)
	}
	defer w.Close()
	if rm, _ := projectRemover(fn(f.env), w, nil).(*projects.Remover); rm == nil || rm.Archive != nil {
		t.Errorf("without a workspace runtime there is nowhere to archive: %+v", rm)
	}
	if rm, _ := projectRemover(fn(f.env), w, &workspaceRuntime{}).(*projects.Remover); rm == nil || rm.Archive != nil {
		t.Errorf("without an archive directory: %+v", rm)
	}
	if rm, _ := projectRemover(fn(f.env), w, &workspaceRuntime{artifactDir: archTmp(t)}).(*projects.Remover); rm == nil || rm.Archive == nil {
		t.Errorf("with one: %+v", rm)
	}
}

// FIX-2800-2 (A's P2-1 in #2806): a workspace removal leaves a tombstone (Status deleted). It is no workspace: a project whose workspaces were all removed is not refused for ever for workspaces that
// are gone. A failed record may hold a folder, so it stays and is named.
func TestARemovedWorkspacesTombstoneIsNoWorkspaceAndAFailedOneIs(t *testing.T) {
	mk := func(id string, st workspace.Status) workspace.Record {
		r := workspace.Record{ID: workspace.ID(id), Status: st}
		r.Binding.Project = "shyntr"
		return r
	}
	list := func(context.Context) ([]workspace.Record, error) {
		return []workspace.Record{mk("w1", workspace.StatusDeleted), mk("w2", workspace.StatusFailed), mk("w3", workspace.StatusRunning), mk("w4", workspace.StatusDeleted), mk("w5", workspace.StatusStopped)}, nil
	}
	got, err := workspacesOfProject(list)(context.Background(), "shyntr")
	if err != nil || !reflect.DeepEqual(got, []string{"w2", "w3", "w5"}) {
		t.Fatalf("%v %v", got, err)
	}
	onlyGone := func(context.Context) ([]workspace.Record, error) {
		return []workspace.Record{mk("w1", workspace.StatusDeleted), mk("w4", workspace.StatusDeleted)}, nil
	}
	if got, err := workspacesOfProject(onlyGone)(context.Background(), "shyntr"); err != nil || len(got) != 0 {
		t.Errorf("only tombstones: %v %v", got, err)
	}
}
