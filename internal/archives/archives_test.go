package archives

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

const (
	wsA workspace.ID = "ws_abcdefghijklmnopqrstuvwxyz"
	wsB workspace.ID = "ws_bbcdefghijklmnopqrstuvwxyz"
)

var t0 = time.Date(2026, 12, 13, 10, 20, 30, 0, time.UTC)

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// fakeSource is an export's source: the given items in the given order.
type fakeSource struct {
	items map[string]string
	order []string
}

func (f *fakeSource) Export(_ context.Context, _ workspace.ID, emit func(wslife.Item) error) (wslife.NotKept, error) {
	for _, n := range f.order {
		if err := emit(wslife.Item{Name: n, Data: strings.NewReader(f.items[n])}); err != nil {
			return wslife.NotKept{}, err
		}
	}
	return wslife.NotKept{}, nil
}

func src(items ...string) *fakeSource {
	f := &fakeSource{items: map[string]string{}}
	for i := 0; i+1 < len(items); i += 2 {
		f.items[items[i]] = items[i+1]
		f.order = append(f.order, items[i])
	}
	return f
}

func tmp(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "ar")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	if err := os.Chmod(d, 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

// ARCHIVE-DOWNLOAD (task #2723, D213): the record of the archives of agents.

func rr(rs ...rune) string { return string(rs) }

func exportFor(t *testing.T, dir string, ws workspace.ID, at time.Time, items ...string) wslife.ExportResult {
	t.Helper()
	res, err := wslife.Export(context.Background(), dir, ws, src(items...), 1<<20, at)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func entryOf(res wslife.ExportResult, ws workspace.ID, agent string) Archive {
	return Archive{Stamp: res.Stamp, Receipt: res.Manifest, Workspace: string(ws), Name: "main", Project: "portfolio", Agent: agent, At: t0, Bytes: res.Bytes, Files: res.Files}
}

func TestAnArchiveIsRecordedWithAnIdAndReadBackCleanedAndPrivate(t *testing.T) {
	dir := tmp(t)
	res := exportFor(t, dir, wsA, t0, "work.bundle", "B")
	a := entryOf(res, wsA, "hopper")
	a.LastJob = "Fixed " + rr(0x202E) + "the menu\n" + rr(0x2028) + "on phones"
	a.Branch = "fix/menu\x1b[31m"
	got, err := AppendArchive(dir, a)
	if err != nil {
		t.Fatal(err)
	}
	if !archiveID.MatchString(got.ID) {
		t.Errorf("id %q", got.ID)
	}
	if strings.ContainsAny(got.LastJob, "\n\x1b") || strings.ContainsRune(got.LastJob, 0x202E) || strings.ContainsRune(got.LastJob, 0x2028) || strings.ContainsRune(got.Branch, 0x1b) {
		t.Errorf("the entry keeps a control or direction character: %+v", got)
	}
	fi, err := os.Lstat(filepath.Join(dir, string(wsA), ArchivesFile))
	if err != nil || fi.Mode().Perm() != 0o600 || !fi.Mode().IsRegular() {
		t.Errorf("record file %v %v", fi, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, string(wsA), ArchivesFile+".tmp")); err == nil {
		t.Error("a temporary file was left")
	}
	all, bad, err := ListArchives(dir)
	if err != nil || bad != 0 || len(all) != 1 || all[0] != got {
		t.Errorf("list %+v %d %v", all, bad, err)
	}
	if f, ok := FindArchive(dir, got.ID); !ok || f != got || f.Dir(dir) != filepath.Join(dir, string(wsA), res.Stamp) {
		t.Errorf("find %+v %v", f, ok)
	}
}

func TestTheListIsNewestFirstAcrossWorkspacesAndAnUnreadableRecordIsSkippedAndCounted(t *testing.T) {
	dir := tmp(t)
	r1 := exportFor(t, dir, wsA, t0, "a", "1")
	r2 := exportFor(t, dir, wsB, t0.Add(time.Hour), "a", "2")
	a1, _ := AppendArchive(dir, entryOf(r1, wsA, "hopper"))
	e2 := entryOf(r2, wsB, "kindi")
	e2.At = t0.Add(time.Hour)
	a2, err := AppendArchive(dir, e2)
	if err != nil {
		t.Fatal(err)
	}
	all, bad, err := ListArchives(dir)
	if err != nil || bad != 0 || len(all) != 2 || all[0].ID != a2.ID || all[1].ID != a1.ID {
		t.Fatalf("list %+v %d %v", all, bad, err)
	}
	p := filepath.Join(dir, string(wsB), ArchivesFile)
	_ = os.Chmod(p, 0o644) // a record others can read is not the Bridge's
	all, bad, _ = ListArchives(dir)
	if bad != 1 || len(all) != 1 || all[0].ID != a1.ID {
		t.Errorf("an unreadable record: %+v %d", all, bad)
	}
	if _, ok := FindArchive(dir, a2.ID); ok {
		t.Error("an archive of an unreadable record was found")
	}
}

func TestARecordThatCannotBeReadIsNeverOverwrittenAndNothingHostileIsAccepted(t *testing.T) {
	dir := tmp(t)
	res := exportFor(t, dir, wsA, t0, "a", "1")
	good := entryOf(res, wsA, "hopper")
	p := filepath.Join(dir, string(wsA), ArchivesFile)
	for name, content := range map[string]string{
		"an unknown field":  `{"v":1,"items":[],"x":1}`,
		"a wrong version":   `{"v":2,"items":[]}`,
		"two documents":     `{"v":1,"items":[]} {}`,
		"not json":          `nope`,
		"a bad id":          `{"v":1,"items":[{"id":"../../etc","stamp":"20261213T102030Z","receipt":"` + strings.Repeat("a", 64) + `","workspace":"` + string(wsA) + `","name":"main","project":"p","agent":"a","at":"2026-12-13T10:20:30Z","bytes":1,"files":1}]}`,
		"a bad stamp":       `{"v":1,"items":[{"id":"aaaaaaaaaaaa","stamp":"../x","receipt":"` + strings.Repeat("a", 64) + `","workspace":"` + string(wsA) + `","name":"main","project":"p","agent":"a","at":"2026-12-13T10:20:30Z","bytes":1,"files":1}]}`,
		"another workspace": `{"v":1,"items":[{"id":"aaaaaaaaaaaa","stamp":"20261213T102030Z","receipt":"` + strings.Repeat("a", 64) + `","workspace":"` + string(wsB) + `","name":"main","project":"p","agent":"a","at":"2026-12-13T10:20:30Z","bytes":1,"files":1}]}`,
	} {
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := AppendArchive(dir, good); err == nil {
			t.Errorf("%s: the record was appended to", name)
		}
		if b, _ := os.ReadFile(p); string(b) != content {
			t.Errorf("%s: the record that could not be read was overwritten", name)
		}
	}
	_ = os.Remove(p)
	if err := os.Symlink("/etc/hostname", p); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendArchive(dir, good); err == nil {
		t.Error("a link at the record was followed")
	}
	_ = os.Remove(p)
	for name, bad := range map[string]Archive{
		"a bad stamp": {Stamp: "../x"}, "a bad agent": {Agent: "Bad Agent"}, "a bad project": {Project: "../p"}, "a bad receipt": {Receipt: "zz"}, "a bad workspace": {Workspace: "ws_x"},
	} {
		e := good
		switch name {
		case "a bad stamp":
			e.Stamp = bad.Stamp
		case "a bad agent":
			e.Agent = bad.Agent
		case "a bad project":
			e.Project = bad.Project
		case "a bad receipt":
			e.Receipt = bad.Receipt
		case "a bad workspace":
			e.Workspace = bad.Workspace
		}
		if _, err := AppendArchive(dir, e); err == nil {
			t.Errorf("%s: appended", name)
		}
	}
}

// wrongIDsOf are the lookups that must not find the archive id: none, a path, the upper case (only where it differs: an id of digits is its own upper case), a longer, a shorter, a
// trailing path, a prefix.
func wrongIDsOf(id string) []string {
	out := []string{"", "../" + id, id + "0", id[:11], id + "/..", "ws_" + id}
	if u := strings.ToUpper(id); u != id {
		out = append(out, u)
	}
	return out
}

func TestOnlyATwelveDigitIdIsFoundAndTheArchiveLimitHolds(t *testing.T) {
	dir := tmp(t)
	res := exportFor(t, dir, wsA, t0, "a", "1")
	got, _ := AppendArchive(dir, entryOf(res, wsA, "hopper"))
	// FLAKY-3 (#2864): the ids are made at random, and one of twelve digits only (0.35 % of them) is its own upper case, so "the upper case is not found" was asked of the id itself and
	// failed a good head by chance. The ids of the lookups are fixed: one with letters, and one without (whose upper case is the id, and so is left out).
	for _, id := range []string{"0a1b2c3d4e5f", "123456789012", got.ID} {
		if id != got.ID {
			e := entryOf(res, wsA, "hopper")
			e.ID = id
			if _, err := AppendArchive(dir, e); err != nil {
				t.Fatalf("%s: %v", id, err)
			}
		}
		for _, bad := range wrongIDsOf(id) {
			if _, ok := FindArchive(dir, bad); ok {
				t.Errorf("%q was found (made from %q)", bad, id)
			}
		}
		if _, ok := FindArchive(dir, id); !ok {
			t.Errorf("%q itself was not found", id)
		}
	}
	for _, lacksLetter := range []string{"123456789012"} {
		if strings.ToUpper(lacksLetter) != lacksLetter {
			t.Fatal("the fixed id has a letter")
		}
		for _, bad := range wrongIDsOf(lacksLetter) {
			if bad == lacksLetter {
				t.Errorf("wrongIDsOf(%q) holds the id itself", lacksLetter)
			}
		}
	}
	for i := 0; i < maxArchives-3; i++ { // 3 are there: the random one and the two fixed ones
		e := entryOf(res, wsA, "hopper")
		e.Receipt = res.Manifest
		if _, err := AppendArchive(dir, e); err != nil {
			t.Fatalf("entry %d: %v", i, err)
		}
	}
	if _, err := AppendArchive(dir, entryOf(res, wsA, "hopper")); err == nil {
		t.Error("an entry past the limit was appended")
	}
}
