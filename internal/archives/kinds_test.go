package archives

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/projectarchive"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// ARCHIVES-ALL (#3051): what a removal kept (a workspace removed with its export, a project removed with its copy) is listed, downloaded and deleted like an agent's archive.

func projectCopy(t *testing.T, dir, name string, at time.Time, items ...string) projectarchive.Result {
	t.Helper()
	res, err := projectarchive.Export(context.Background(), dir, name, func(emit func(wslife.Item) error) (int, error) {
		for i := 0; i+1 < len(items); i += 2 {
			if err := emit(wslife.Item{Name: items[i], Data: strings.NewReader(items[i+1])}); err != nil {
				return 0, err
			}
		}
		return 0, nil
	}, 1<<20, at)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// allKinds makes one of each kind in one artifact directory.
func allKinds(t *testing.T) (dir string, agent Archive, wsStamp, prStamp string) {
	t.Helper()
	dir = tmp(t)
	r1 := exportFor(t, dir, wsA, t0, "work.bundle", "AGENT")
	agent, err := AppendArchive(dir, entryOf(r1, wsA, "hopper"))
	if err != nil {
		t.Fatal(err)
	}
	r2 := exportFor(t, dir, wsB, t0.Add(-48*time.Hour), "work.bundle", "WORKSPACE-BYTES", "working-tree.diff", "D")
	r3 := projectCopy(t, dir, "portfolio", t0.Add(-72*time.Hour), "repo.bundle", "PROJECT-BYTES", "working-tree.diff", "DIFF")
	return dir, agent, r2.Stamp, r3.Stamp
}

func byKind(all []Archive) map[string][]Archive {
	m := map[string][]Archive{}
	for _, a := range all {
		m[a.Kind] = append(m[a.Kind], a)
	}
	return m
}

func TestAllThreeKindsAreListedOnceEachNewestFirstWithStableIds(t *testing.T) {
	dir, agent, wsStamp, prStamp := allKinds(t)
	all, bad, err := ListArchives(dir)
	if err != nil || bad != 0 || len(all) != 3 {
		t.Fatalf("list: %d, %d unreadable, %v", len(all), bad, err)
	}
	k := byKind(all)
	if len(k[KindAgent]) != 1 || len(k[KindWorkspace]) != 1 || len(k[KindProject]) != 1 {
		t.Fatalf("kinds %v", k)
	}
	if k[KindAgent][0].ID != agent.ID {
		t.Error("the agent's entry changed its id")
	}
	w, p := k[KindWorkspace][0], k[KindProject][0]
	if w.Workspace != string(wsB) || w.Stamp != wsStamp || p.Project != "portfolio" || p.Stamp != prStamp {
		t.Errorf("what: %+v %+v", w, p)
	}
	if w.Bytes <= 0 || w.Files != 2 || p.Files != 2 || p.Bytes <= 0 || w.At.IsZero() || !p.At.Equal(t0.Add(-72*time.Hour)) {
		t.Errorf("size, files, time: %+v %+v", w, p)
	}
	if all[0].Kind != KindAgent || all[1].Kind != KindWorkspace || all[2].Kind != KindProject {
		t.Error("not newest first")
	}
	again, _, _ := ListArchives(dir)
	for i := range all {
		if all[i].ID != again[i].ID || !archiveID.MatchString(all[i].ID) {
			t.Errorf("id %q then %q", all[i].ID, again[i].ID)
		}
	}
	if w.ID == p.ID || w.ID == agent.ID || p.ID == agent.ID {
		t.Error("two archives share an id")
	}
}

func TestAnExportOfAnAgentIsNotListedAgainAsAWorkspace(t *testing.T) {
	dir, _, _, _ := allKinds(t)
	all, _, _ := ListArchives(dir)
	if n := len(byKind(all)[KindWorkspace]); n != 1 {
		t.Errorf("%d workspace archives, want only the one that no record names", n)
	}
}

func TestAFolderWithoutAReadableManifestIsNamedAndCannotBeSentOrDeleted(t *testing.T) {
	for name, bad := range map[string]func(p string){
		"no manifest": func(p string) { _ = os.Remove(filepath.Join(p, "manifest.json")) },
		"not json":    func(p string) { _ = os.WriteFile(filepath.Join(p, "manifest.json"), []byte("{"), 0o600) },
		"a link": func(p string) {
			_ = os.Remove(filepath.Join(p, "manifest.json"))
			_ = os.Symlink("/etc/hostname", filepath.Join(p, "manifest.json"))
		},
		"too big": func(p string) {
			_ = os.WriteFile(filepath.Join(p, "manifest.json"), append([]byte(`{"files":[]}`), bytes.Repeat([]byte(" "), 2<<20)...), 0o600)
		},
		"another file": func(p string) { _ = os.WriteFile(filepath.Join(p, "extra"), []byte("x"), 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			for _, where := range []string{"workspace", "project"} {
				dir := tmp(t)
				var p string
				if where == "workspace" {
					p = exportFor(t, dir, wsB, t0, "work.bundle", "W").Dir
				} else {
					p = projectCopy(t, dir, "portfolio", t0, "repo.bundle", "P").Dir
				}
				bad(p)
				all, _, err := ListArchives(dir)
				if err != nil || len(all) != 1 {
					t.Fatalf("%s: %d listed, %v", where, len(all), err)
				}
				a := all[0]
				if name == "another file" {
					if a.Kind == KindUnreadable {
						t.Errorf("%s: an extra file makes it unverifiable, not unreadable", where)
					}
				} else if a.Kind != KindUnreadable {
					t.Errorf("%s: kind %q, want unreadable", where, a.Kind)
				}
				if _, err := PrepareDownload(dir, a, 1<<20); !errors.Is(err, ErrDownloadUnverified) {
					t.Errorf("%s: download: %v", where, err)
				}
				if err := Delete(dir, a.ID); !errors.Is(err, ErrDeleteUnverified) {
					t.Errorf("%s: delete: %v", where, err)
				}
				if _, err := os.Lstat(p); err != nil {
					t.Errorf("%s: the folder was touched: %v", where, err)
				}
			}
		})
	}
}

func readTar(t *testing.T, d *Download) map[string]string {
	t.Helper()
	var b bytes.Buffer
	if err := d.Send(&b); err != nil {
		t.Fatal(err)
	}
	if int64(b.Len()) != d.Size {
		t.Errorf("the tar is %d bytes, promised %d", b.Len(), d.Size)
	}
	got := map[string]string{}
	tr := tar.NewReader(&b)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return got
		}
		if err != nil {
			t.Fatal(err)
		}
		c, _ := io.ReadAll(tr)
		got[h.Name] = string(c)
	}
}

func TestAWorkspaceAndAProjectCopyAreSentAsTheirOwnVerifiedTar(t *testing.T) {
	dir, _, wsStamp, prStamp := allKinds(t)
	all, _, _ := ListArchives(dir)
	k := byKind(all)
	w, err := PrepareDownload(dir, k[KindWorkspace][0], 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if w.Name != "cirak-"+string(wsB)+"-"+wsStamp+".tar" {
		t.Errorf("name %q", w.Name)
	}
	got := readTar(t, w)
	w.Close()
	if got["work.bundle"] != "WORKSPACE-BYTES" || got["working-tree.diff"] != "D" || sum(got["manifest.json"]) != k[KindWorkspace][0].Receipt {
		t.Errorf("workspace tar %v", got)
	}
	p, err := PrepareDownload(dir, k[KindProject][0], 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "cirak-project-portfolio-"+prStamp+".tar" {
		t.Errorf("name %q", p.Name)
	}
	got = readTar(t, p)
	p.Close()
	if got["repo.bundle"] != "PROJECT-BYTES" || got["working-tree.diff"] != "DIFF" || sum(got["manifest.json"]) != k[KindProject][0].Receipt {
		t.Errorf("project tar %v", got)
	}
}

func TestAChangedFileOfAWorkspaceOrProjectCopyIsNeverSent(t *testing.T) {
	dir, _, _, _ := allKinds(t)
	all, _, _ := ListArchives(dir)
	for _, a := range all {
		if a.Kind == KindAgent {
			continue
		}
		p := a.Dir(dir)
		if err := os.Chmod(filepath.Join(p, "work.bundle"), 0o600); err == nil || a.Kind == KindWorkspace {
			_ = os.WriteFile(filepath.Join(p, "work.bundle"), []byte("CHANGED"), 0o600)
		} else {
			_ = os.WriteFile(filepath.Join(p, "repo.bundle"), []byte("CHANGED"), 0o600)
		}
		if _, err := PrepareDownload(dir, a, 1<<20); !errors.Is(err, ErrDownloadUnverified) {
			t.Errorf("%s: %v", a.Kind, err)
		}
	}
}

func TestDeletingAWorkspaceOrProjectCopyRemovesItAloneAndAnAgentArchiveStays(t *testing.T) {
	dir, agent, _, _ := allKinds(t)
	all, _, _ := ListArchives(dir)
	k := byKind(all)
	w, p := k[KindWorkspace][0], k[KindProject][0]
	neighbour := filepath.Join(dir, "projects", "portfolio", "keep.txt")
	_ = os.WriteFile(neighbour, []byte("k"), 0o600)
	for _, a := range []Archive{w, p} {
		if err := Delete(dir, a.ID); err != nil {
			t.Fatalf("%s: %v", a.Kind, err)
		}
		if _, err := os.Lstat(a.Dir(dir)); err == nil {
			t.Errorf("%s: still there", a.Kind)
		}
		if err := Delete(dir, a.ID); !errors.Is(err, ErrDeleteUnknown) {
			t.Errorf("%s: second delete %v", a.Kind, err)
		}
	}
	if _, err := os.Lstat(neighbour); err != nil {
		t.Error("a neighbour was removed")
	}
	if _, ok := FindArchive(dir, agent.ID); !ok {
		t.Error("the agent's archive went with them")
	}
	if _, err := os.Lstat(agent.Dir(dir)); err != nil {
		t.Errorf("the agent's export was touched: %v", err)
	}
}

func TestADeletedWorkspaceExportRefusesWhenAFileIsNotWhatItWas(t *testing.T) {
	dir, _, _, _ := allKinds(t)
	all, _, _ := ListArchives(dir)
	w := byKind(all)[KindWorkspace][0]
	_ = os.WriteFile(filepath.Join(w.Dir(dir), "work.bundle"), []byte("CHANGED"), 0o600)
	if err := Delete(dir, w.ID); !errors.Is(err, ErrDeleteUnverified) {
		t.Errorf("delete: %v", err)
	}
	if _, err := os.Lstat(w.Dir(dir)); err != nil {
		t.Error("it was removed")
	}
}

func TestAnUnreadableRecordHidesNoExportAsAWorkspaceArchive(t *testing.T) {
	dir, agent, _, _ := allKinds(t)
	_ = os.WriteFile(archivesPath(dir, wsA), []byte("{"), 0o600)
	all, bad, _ := ListArchives(dir)
	if bad != 1 {
		t.Errorf("%d unreadable records", bad)
	}
	for _, a := range all {
		if a.Stamp == agent.Stamp {
			t.Errorf("the agent's export (kind %q) is offered while its record cannot be read", a.Kind)
		}
	}
}

func TestSweepDeletesAKindOnlyAfterThePersonChoseIt(t *testing.T) {
	now := t0.Add(400 * 24 * time.Hour)
	for _, c := range []struct {
		also            int
		agent, ws, proj bool // is it gone
	}{{0, true, false, false}, {AlsoWorkspaces, true, true, false}, {AlsoProjects, true, false, true}, {AlsoWorkspaces | AlsoProjects, true, true, true}} {
		dir, agent, _, _ := allKinds(t)
		if err := WritePolicyAlso(dir, 90, c.also); err != nil {
			t.Fatal(err)
		}
		bad := projectCopy(t, dir, "broken", t0.Add(-24*time.Hour), "repo.bundle", "B")
		_ = os.Remove(filepath.Join(bad.Dir, "manifest.json"))
		n := Sweep(dir, now)
		all, _, _ := ListArchives(dir)
		k := byKind(all)
		gone := func(kind string) bool { return len(k[kind]) == 0 }
		if gone(KindAgent) != c.agent || gone(KindWorkspace) != c.ws || gone(KindProject) != c.proj {
			t.Errorf("also=%d: agent gone %v, workspace gone %v, project gone %v (swept %d)", c.also, gone(KindAgent), gone(KindWorkspace), gone(KindProject), n)
		}
		if _, err := os.Lstat(bad.Dir); err != nil {
			t.Errorf("also=%d: a folder without a manifest was removed", c.also)
		}
		_ = agent
	}
}

func TestTheChoiceOfKindsIsStoredAndOnlyTheClosedValuesAreAccepted(t *testing.T) {
	dir := tmp(t)
	if d, a, err := ReadPolicyFull(dir); d != 0 || a != 0 || err != nil {
		t.Fatalf("no file: %d %d %v", d, a, err)
	}
	if err := WritePolicyAlso(dir, 365, AlsoProjects); err != nil {
		t.Fatal(err)
	}
	if d, a, err := ReadPolicyFull(dir); d != 365 || a != AlsoProjects || err != nil {
		t.Errorf("read back: %d %d %v", d, a, err)
	}
	if d, err := ReadPolicy(dir); d != 365 || err != nil {
		t.Errorf("ReadPolicy: %d %v", d, err)
	}
	for _, a := range []int{-1, 4, 99} {
		if err := WritePolicyAlso(dir, 90, a); err == nil {
			t.Errorf("also %d accepted", a)
		}
	}
	if d, a, _ := ReadPolicyFull(dir); d != 365 || a != AlsoProjects {
		t.Error("a refused choice changed the file")
	}
	if err := WritePolicy(dir, 90); err != nil {
		t.Fatal(err)
	}
	if _, a, _ := ReadPolicyFull(dir); a != 0 {
		t.Errorf("an older call to WritePolicy keeps the kinds (%d): it must not widen what is deleted", a)
	}
}

func TestAPolicyFileWithAChoiceOfKindsOutsideTheClosedValuesDeletesNothing(t *testing.T) {
	dir := tmp(t)
	for _, body := range []string{`{"v":1,"keep_days":90,"also":4}`, `{"v":1,"keep_days":90,"also":-1}`, `{"v":1,"keep_days":90,"also":"1"}`} {
		if err := os.WriteFile(filepath.Join(dir, PolicyFile), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if d, a, err := ReadPolicyFull(dir); err == nil || d != 0 || a != 0 {
			t.Errorf("%s: %d %d %v", body, d, a, err)
		}
	}
}

func TestAProjectCopyMovedUnderAnotherNameDoesNotVerify(t *testing.T) {
	dir := tmp(t)
	res := projectCopy(t, dir, "portfolio", t0, "repo.bundle", "P")
	other := filepath.Join(dir, "projects", "other")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(res.Dir, filepath.Join(other, res.Stamp)); err != nil {
		t.Fatal(err)
	}
	all, _, _ := ListArchives(dir)
	var got *Archive
	for i := range all {
		if all[i].Project == "other" {
			got = &all[i]
		}
	}
	if got == nil || got.Kind != KindProject {
		t.Fatalf("list %+v", all)
	}
	if _, err := PrepareDownload(dir, *got, 1<<20); !errors.Is(err, ErrDownloadUnverified) {
		t.Errorf("download: %v", err)
	}
	if err := Delete(dir, got.ID); !errors.Is(err, ErrDeleteUnverified) {
		t.Errorf("delete: %v", err)
	}
}

func TestTwoFoldersOfTheSameStampInDifferentPlacesHaveDifferentIds(t *testing.T) {
	dir := tmp(t)
	exportFor(t, dir, wsA, t0, "work.bundle", "A")
	exportFor(t, dir, wsB, t0, "work.bundle", "B")
	projectCopy(t, dir, "one", t0, "repo.bundle", "1")
	projectCopy(t, dir, "two", t0, "repo.bundle", "2")
	all, _, _ := ListArchives(dir)
	seen := map[string]bool{}
	for _, a := range all {
		if seen[a.ID] {
			t.Errorf("two archives share the id %s", a.ID)
		}
		seen[a.ID] = true
	}
	if len(all) != 4 {
		t.Errorf("%d archives, want 4", len(all))
	}
}
