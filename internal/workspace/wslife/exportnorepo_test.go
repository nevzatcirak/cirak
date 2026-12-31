package wslife

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// FIX-NO-REPO-REMOVE (task #2812): the word of a work tree with no repository is in the manifest and comes back from Verify; the part that a failed export names is passed on, never turned into
// the one old word; a removal says it as itself.

func TestTheWordNoRepositoryIsInTheManifestAndComesBackFromVerify(t *testing.T) {
	dir := tmp(t)
	s := src("work-files.tar", "T")
	s.layout = LayoutNoRepository
	res, err := Export(context.Background(), dir, wsA, s, 1<<20, t0)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(res.Dir, "manifest.json"))
	var m struct {
		Layout string `json:"layout"`
	}
	if json.Unmarshal(raw, &m) != nil || m.Layout != "no_repository" {
		t.Errorf("manifest %s", raw)
	}
	nk, err := Verify(res.Dir, res.Manifest)
	if err != nil || nk.Layout != LayoutNoRepository || res.NotKept.Layout != LayoutNoRepository {
		t.Errorf("verify %+v %v", nk, err)
	}
	// an export of a repository says nothing of it, and a word that is not the closed one is not written
	for _, l := range []string{"", "something else"} {
		s2 := src("a.diff", "x")
		s2.layout = l
		res, err := Export(context.Background(), tmp(t), wsA, s2, 1<<20, t0)
		if err != nil {
			t.Fatal(err)
		}
		if raw, _ := os.ReadFile(filepath.Join(res.Dir, "manifest.json")); strings.Contains(string(raw), "layout") {
			t.Errorf("layout %q is in %s", l, raw)
		}
	}
}

func TestAManifestWithAnotherLayoutWordDoesNotVerify(t *testing.T) {
	dir := tmp(t)
	s := src("work-files.tar", "T")
	s.layout = LayoutNoRepository
	res, err := Export(context.Background(), dir, wsA, s, 1<<20, t0)
	if err != nil {
		t.Fatal(err)
	}
	// the receipt is the manifest's hash: a changed word is a changed receipt, and the right receipt of the changed file names a word that is not ours
	p := filepath.Join(res.Dir, "manifest.json")
	raw, _ := os.ReadFile(p)
	bad := []byte(strings.Replace(string(raw), `"no_repository"`, `"empty"`, 1))
	if err := os.WriteFile(p, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(res.Dir, res.Manifest); err == nil {
		t.Error("a changed manifest verifies under the old receipt")
	}
	if _, err := Verify(res.Dir, sum(string(bad))); err == nil {
		t.Error("a layout word that is not the closed one verifies")
	}
}

func TestTheClosedPartOfAFailedExportIsPassedOnAndAnythingElseIsOneWord(t *testing.T) {
	for _, r := range []string{workspace.ReasonExportRepository, workspace.ReasonExportFiles, workspace.ReasonExportTranscripts, workspace.ReasonExportWriting} {
		s := src("a.diff", "x")
		s.err = &workspace.Error{Code: workspace.CodeUpstream, Reason: r}
		_, err := Export(context.Background(), tmp(t), wsA, s, 1<<20, t0)
		var we *workspace.Error
		if !errors.As(err, &we) || we.Reason != r || we.Code != workspace.CodeUpstream {
			t.Errorf("%s: %v", r, err)
		}
	}
	s := src("a.diff", "x")
	s.err = &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	if _, err := Export(context.Background(), tmp(t), wsA, s, 1<<20, t0); err == nil || errors.As(err, new(*workspace.Error)) {
		t.Errorf("another reason of the source leaves: %v", err)
	}
}

func TestARemovalSaysWhichPartOfTheExportFailedAndTheJournalLineHasTheSameWord(t *testing.T) {
	for _, r := range []string{workspace.ReasonExportRepository, workspace.ReasonExportFiles, workspace.ReasonExportTranscripts, workspace.ReasonExportWriting} {
		w, d := removable(t, workspace.StatusStopped)
		w.src.err = &workspace.Error{Code: workspace.CodeUpstream, Reason: r}
		w.audit = nil
		err := w.m.Remove(context.Background(), wsA)
		wantReason(t, err, workspace.CodeUpstream, r)
		if len(d.calls) != 0 || w.status_(wsA) != workspace.StatusStopped {
			t.Errorf("%s: delete called %d, status %s", r, len(d.calls), w.status_(wsA))
		}
		if len(w.audit) == 0 || !strings.Contains(w.audit[len(w.audit)-1], r) {
			t.Errorf("%s: the journal line %q", r, w.audit)
		}
	}
}

func TestAWorkspaceWithNoRepositoryIsRemovedLikeAnyOther(t *testing.T) {
	w, d := removable(t, workspace.StatusStopped)
	w.src.items = map[string]string{"work-files.tar": "T"}
	w.src.order = []string{"work-files.tar"}
	w.src.layout = LayoutNoRepository
	if err := w.m.Remove(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if len(d.calls) != 1 {
		t.Errorf("delete called %d times", len(d.calls))
	}
}

// FIX-2815 (A's P3-5 of #2826): a manifest that says "no_repository" lists `work-files.tar` (a work tree with no repository always has it, empty or not); one that does not is not verified.
func TestAManifestOfNoRepositoryThatDoesNotListTheFilesTarDoesNotVerify(t *testing.T) {
	s := src("a.diff", "x")
	s.layout = LayoutNoRepository
	res, err := Export(context.Background(), tmp(t), wsA, s, 1<<20, t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(res.Dir, res.Manifest); err == nil {
		t.Error("no_repository without work-files.tar verified")
	}
	s2 := src("work-files.tar", "")
	s2.layout = LayoutNoRepository
	res2, err := Export(context.Background(), tmp(t), wsA, s2, 1<<20, t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(res2.Dir, res2.Manifest); err != nil {
		t.Errorf("an empty files tar: %v", err)
	}
}
