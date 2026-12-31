package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// FIX-NO-REPO-REMOVE (task #2812): the reader of an export of a work tree with no repository, and the closed word of each part that fails.

func TestTheReaderEmitsTheFilesTarOfAWorkTreeWithNoRepositoryAndSaysSo(t *testing.T) {
	s := scratchWith(t, map[string]string{"stashes": "0\n", "layout": "no_repository\n", "work-files.tar": "TAR"})
	got, order, nk, err := readAll(t, s, claudeWith(t), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(order, []string{"work-files.tar", "transcripts.tar"}) || nk.Layout != wslife.LayoutNoRepository || nk.Stashes != 0 || got["work-files.tar"] != "TAR" {
		t.Errorf("order %v, %+v", order, nk)
	}
}

func TestTheReaderEmitsTheFilesBesideTheRepositoriesAfterThemAndSaysNothingOfLayout(t *testing.T) {
	s := scratchWith(t, map[string]string{"stashes": "0\n", "repos": "main\n", "main.work.bundle": "B", "main.working-tree.diff": "D", "main.untracked.tar": "U", "work-files.tar": "F"})
	_, order, nk, err := readAll(t, s, claudeWith(t), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(order, []string{"main.work.bundle", "main.working-tree.diff", "main.untracked.tar", "work-files.tar", "transcripts.tar"}) || nk.Layout != "" {
		t.Errorf("order %v, %+v", order, nk)
	}
}

func TestTheReaderRefusesAWorkTreeWithNoRepositoryThatHasNoTarOrAnotherWord(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"no tar":                  {"stashes": "0\n", "layout": "no_repository\n"},
		"another word":            {"stashes": "0\n", "layout": "empty\n", "work-files.tar": "T"},
		"no newline":              {"stashes": "0\n", "layout": "no_repository", "work-files.tar": "T"},
		"a repository and a word": {"stashes": "0\n", "layout": "no_repository\n", "repos": "main\n", "work-files.tar": "T", "main.work.bundle": "B"},
	} {
		if _, _, _, err := readAll(t, scratchWith(t, files), claudeWith(t), 1<<20); err == nil {
			t.Errorf("%s: read", name)
		}
	}
}

func TestTheExitCodeOfEachPartThatFailedIsItsClosedWord(t *testing.T) {
	for code, want := range map[int]string{wsrun.ExitExportRepo: workspace.ReasonExportRepository, wsrun.ExitExportFiles: workspace.ReasonExportFiles, wsrun.ExitExportLists: workspace.ReasonExportWriting} {
		r := stoppedExportRig(t)
		r.d.Export = (&exportSeen{}).hook(code)
		var asked []string
		r.p.readExport = fakeRead(nil, 0, &asked)
		_, _, err := exportAll(r, 1000)
		var we *workspace.Error
		if !errors.As(err, &we) || we.Reason != want || we.Code != workspace.CodeUpstream || len(asked) != 0 {
			t.Errorf("code %d: %v (reader ran %v), want %s", code, err, asked, want)
		}
	}
}

func TestTranscriptsThatCannotBeReadAreTheirOwnWordAndAnArtifactThatCannotBeWrittenIsWriting(t *testing.T) {
	s := scratchWith(t, map[string]string{"stashes": "0\n", "repos": "main\n", "main.work.bundle": "B", "main.working-tree.diff": "D", "main.untracked.tar": "U"})
	notADir := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, _, err := readAll(t, s, notADir, 1<<20)
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonExportTranscripts {
		t.Errorf("transcripts: %v", err)
	}
	// the Bridge's own artifact directory refuses an item: the part is the writing
	r := stoppedExportRig(t)
	r.d.Export = (&exportSeen{}).hook(0)
	var asked []string
	r.p.readExport = fakeRead(map[string]string{"work.bundle": "B"}, 0, &asked)
	_, err = r.p.ExportSource(1000).Export(context.Background(), wsA, func(wslife.Item) error { return errors.New("disk full /srv/x") })
	if !errors.As(err, &we) || we.Reason != workspace.ReasonExportWriting || we.Code != workspace.CodeUpstream {
		t.Errorf("writing: %v", err)
	}
}

// FIX-2815 (A's P3-3 of #2826): the helper's contradiction (a list of repositories and the word "no repository") is not a file that could not be written: it is not `export_failed_writing`.
func TestAContradictionOfTheHelpersListsIsNotTheWritingPart(t *testing.T) {
	s := scratchWith(t, map[string]string{"stashes": "0\n", "layout": "no_repository\n", "repos": "main\n", "work-files.tar": "T", "main.work.bundle": "B"})
	_, _, _, err := readAll(t, s, claudeWith(t), 1<<20)
	if !errors.Is(err, errExportInconsistent) || errors.Is(err, errExportFile) {
		t.Fatalf("the reader: %v", err)
	}
	r := stoppedExportRig(t)
	r.d.Export = (&exportSeen{}).hook(0)
	r.p.readExport = func(string, string, int64, func(wslife.Item) error) (wslife.NotKept, error) {
		return wslife.NotKept{}, errExportInconsistent
	}
	_, _, err = exportAll(r, 1000)
	var we *workspace.Error
	if err == nil || (errors.As(err, &we) && we.Reason == workspace.ReasonExportWriting) {
		t.Errorf("the provider says %v", err)
	}
}
