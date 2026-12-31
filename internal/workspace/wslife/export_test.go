package wslife

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 section 6.3: the export is a directory `<artifact_dir>/<id>/<UTC timestamp>/` with a manifest (every file's size and SHA-256, and a not_kept list), bounded, and it
// re-verifies against its receipt (the manifest's hash).

const wsA workspace.ID = "ws_abcdefghijklmnopqrstuvwxyz"

type fakeSource struct {
	items   map[string]string
	order   []string
	stashes int
	layout  string
	err     error
}

func (f *fakeSource) Export(_ context.Context, _ workspace.ID, emit func(Item) error) (NotKept, error) {
	for _, n := range f.order {
		if err := emit(Item{Name: n, Data: strings.NewReader(f.items[n])}); err != nil {
			return NotKept{}, err
		}
	}
	return NotKept{Stashes: f.stashes, Layout: f.layout}, f.err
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
	d, err := os.MkdirTemp("", "wl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	if err := os.Chmod(d, 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

var t0 = time.Date(2026, 12, 13, 10, 20, 30, 0, time.UTC)

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func TestAnExportHasTheLayoutThePermissionsAndAManifestThatListsEveryFileAndWhatIsNotKept(t *testing.T) {
	dir := tmp(t)
	res, err := Export(context.Background(), dir, wsA, src("work.bundle", "BUNDLE", "tree.diff", "DIFF", "untracked.tar", "TAR"), 1<<20, t0)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, string(wsA), "20261213T102030Z")
	if res.Dir != want || res.Stamp != "20261213T102030Z" || res.Files != 3 || res.Bytes != int64(len("BUNDLE")+len("DIFF")+len("TAR")) {
		t.Fatalf("result %+v", res)
	}
	for _, p := range []string{filepath.Join(dir, string(wsA)), want} {
		if i, err := os.Lstat(p); err != nil || !i.IsDir() || i.Mode().Perm() != 0o700 {
			t.Fatalf("%s: %v %v: it must be a directory, 0700", p, i, err)
		}
	}
	for _, n := range []string{"work.bundle", "tree.diff", "untracked.tar", "manifest.json"} {
		if i, err := os.Lstat(filepath.Join(want, n)); err != nil || !i.Mode().IsRegular() || i.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v: a regular file, 0600", n, i, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(want, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Manifest != sum(string(raw)) {
		t.Fatalf("the receipt %s is not the manifest's hash %s", res.Manifest, sum(string(raw)))
	}
	var m struct {
		FormatVersion int `json:"formatVersion"`
		Workspace     string
		Files         []struct {
			Name   string
			Size   int64
			Sha256 string
		}
		NotKept []struct {
			What  string
			Count *int
		} `json:"not_kept"`
	}
	if err := json.Unmarshal(raw, &m); err != nil || m.FormatVersion != 1 || m.Workspace != string(wsA) || len(m.Files) != 3 {
		t.Fatalf("manifest %s: %v", raw, err)
	}
	for _, f := range m.Files {
		if f.Sha256 != sum(map[string]string{"work.bundle": "BUNDLE", "tree.diff": "DIFF", "untracked.tar": "TAR"}[f.Name]) || f.Size <= 0 {
			t.Errorf("file entry %+v", f)
		}
	}
	got := map[string]bool{}
	for _, n := range m.NotKept {
		got[n.What] = true
	}
	for _, w := range []string{"ignored_files", "stashes", "reflog", "local_git_config_and_hooks", "caches_and_build_outputs"} {
		if !got[w] {
			t.Errorf("not_kept lacks %q: %s", w, raw)
		}
	}
	// the manifest hashes re-verify
	nk, err := Verify(res.Dir, res.Manifest)
	if err != nil || nk.Stashes != 0 {
		t.Fatalf("verify: %+v %v", nk, err)
	}
}

func TestTheStashCountIsInTheManifestAndComesBackFromVerify(t *testing.T) {
	dir := tmp(t)
	s := src("a.diff", "x")
	s.stashes = 3
	res, err := Export(context.Background(), dir, wsA, s, 1<<20, t0)
	if err != nil {
		t.Fatal(err)
	}
	nk, err := Verify(res.Dir, res.Manifest)
	if err != nil || nk.Stashes != 3 || res.NotKept.Stashes != 3 {
		t.Fatalf("stashes %+v %v %+v", nk, err, res.NotKept)
	}
}

func TestVerifyFindsEveryChangeToAnExport(t *testing.T) {
	mk := func(t *testing.T) (ExportResult, string) {
		res, err := Export(context.Background(), tmp(t), wsA, src("a.diff", "AAAA", "b.tar", "BBBB"), 1<<20, t0)
		if err != nil {
			t.Fatal(err)
		}
		return res, res.Dir
	}
	for name, mod := range map[string]func(t *testing.T, d string){
		"a file's content changed (same size)": func(t *testing.T, d string) { _ = os.WriteFile(filepath.Join(d, "a.diff"), []byte("AAAB"), 0o600) },
		"a file's size changed":                func(t *testing.T, d string) { _ = os.WriteFile(filepath.Join(d, "a.diff"), []byte("AAAAA"), 0o600) },
		"a file removed":                       func(t *testing.T, d string) { _ = os.Remove(filepath.Join(d, "b.tar")) },
		"a file added":                         func(t *testing.T, d string) { _ = os.WriteFile(filepath.Join(d, "extra"), []byte("x"), 0o600) },
		"a file replaced by a link": func(t *testing.T, d string) {
			_ = os.Remove(filepath.Join(d, "a.diff"))
			_ = os.Symlink("/etc/hostname", filepath.Join(d, "a.diff"))
		},
		"a directory added": func(t *testing.T, d string) { _ = os.Mkdir(filepath.Join(d, "sub"), 0o700) },
		"the manifest edited (a hash changed)": func(t *testing.T, d string) {
			b, _ := os.ReadFile(filepath.Join(d, "manifest.json"))
			_ = os.WriteFile(filepath.Join(d, "manifest.json"), bytes.Replace(b, []byte(sum("AAAA")), []byte(sum("AAAB")), 1), 0o600)
		},
		"the manifest removed": func(t *testing.T, d string) { _ = os.Remove(filepath.Join(d, "manifest.json")) },
		"the manifest emptied": func(t *testing.T, d string) { _ = os.WriteFile(filepath.Join(d, "manifest.json"), nil, 0o600) },
	} {
		res, d := mk(t)
		mod(t, d)
		if _, err := Verify(d, res.Manifest); err == nil {
			t.Errorf("%s: the export verified", name)
		}
	}
	res, d := mk(t)
	if _, err := Verify(d, sum("another receipt")); err == nil {
		t.Error("a wrong receipt verified")
	}
	if _, err := Verify(d, "not a hash"); err == nil {
		t.Error("a malformed receipt verified")
	}
	if _, err := Verify(filepath.Join(d, "nope"), res.Manifest); err == nil {
		t.Error("a missing directory verified")
	}
	if _, err := Verify(d, res.Manifest); err != nil {
		t.Errorf("the untouched export: %v", err)
	}
}

func TestAnExportOverTheBoundFailsAndLeavesNothing(t *testing.T) {
	dir := tmp(t)
	// the bound counts the bytes of the items and the manifest
	_, err := Export(context.Background(), dir, wsA, src("a", strings.Repeat("x", 600), "b", strings.Repeat("y", 600)), 1000, t0)
	if !errors.Is(err, ErrOverBound) {
		t.Fatalf("err %v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, string(wsA)))
	if len(entries) != 0 {
		t.Fatalf("a failed export left %v", entries)
	}
	// a single item over the bound is refused while it streams, not after it was read whole
	big := &bigReader{}
	_, err = Export(context.Background(), dir, wsA, &oneItem{name: "huge", r: big}, 1<<20, t0)
	if !errors.Is(err, ErrOverBound) || big.read > 4<<20 {
		t.Fatalf("err %v after reading %d bytes", err, big.read)
	}
	// exactly at the bound with the manifest is fine; one byte less is not
	res, err := Export(context.Background(), tmp(t), wsA, src("a", "x"), 1<<20, t0)
	if err != nil {
		t.Fatal(err)
	}
	total := res.Bytes + manifestSize(t, res.Dir)
	if _, err := Export(context.Background(), tmp(t), wsA, src("a", "x"), total, t0); err != nil {
		t.Fatalf("exactly at the bound: %v", err)
	}
	if _, err := Export(context.Background(), tmp(t), wsA, src("a", "x"), total-1, t0); !errors.Is(err, ErrOverBound) {
		t.Fatalf("one byte over: %v", err)
	}
}

func manifestSize(t *testing.T, d string) int64 {
	i, err := os.Stat(filepath.Join(d, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	return i.Size()
}

type bigReader struct{ read int }

func (b *bigReader) Read(p []byte) (int, error) { b.read += len(p); return len(p), nil }

type oneItem struct {
	name string
	r    io.Reader
}

func (o *oneItem) Export(_ context.Context, _ workspace.ID, emit func(Item) error) (NotKept, error) {
	return NotKept{}, emit(Item{Name: o.name, Data: o.r})
}

func TestItemNamesAndTheDestinationAreChecked(t *testing.T) {
	for _, n := range []string{"", ".", "..", "../x", "a/b", "/abs", "a\nb", "a b", "manifest.json", strings.Repeat("a", 200), ".hidden", "a\x00b", "é"} {
		dir := tmp(t)
		if _, err := Export(context.Background(), dir, wsA, src(n, "x"), 1<<20, t0); err == nil {
			t.Errorf("the name %q was accepted", n)
		}
		if es, _ := os.ReadDir(filepath.Join(dir, string(wsA))); len(es) != 0 {
			t.Errorf("the name %q left %v", n, es)
		}
	}
	if _, err := Export(context.Background(), tmp(t), wsA, &dup{}, 1<<20, t0); err == nil {
		t.Error("a duplicate name was accepted")
	}
	if _, err := Export(context.Background(), tmp(t), "ws_x", src("a", "x"), 1<<20, t0); err == nil {
		t.Error("a malformed workspace id was accepted")
	}
	// the destination: a link, a missing directory, a group-writable one, an existing stamp
	d := tmp(t)
	l := d + "-link"
	if err := os.Symlink(d, l); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(l)
	if _, err := Export(context.Background(), l, wsA, src("a", "x"), 1<<20, t0); err == nil {
		t.Error("a link as the artifact directory was accepted")
	}
	if _, err := Export(context.Background(), filepath.Join(d, "missing"), wsA, src("a", "x"), 1<<20, t0); err == nil {
		t.Error("a missing artifact directory was accepted")
	}
	w := tmp(t)
	_ = os.Chmod(w, 0o775)
	if _, err := Export(context.Background(), w, wsA, src("a", "x"), 1<<20, t0); err == nil {
		t.Error("a group-writable artifact directory was accepted")
	}
	if _, err := Export(context.Background(), d, wsA, src("a", "x"), 1<<20, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := Export(context.Background(), d, wsA, src("a", "y"), 1<<20, t0); err == nil {
		t.Error("an existing export was overwritten")
	}
	if b, _ := os.ReadFile(filepath.Join(d, string(wsA), "20261213T102030Z", "a")); string(b) != "x" {
		t.Errorf("the first export changed: %q", b)
	}
	// a later export coexists with the first: exports are never deleted
	if _, err := Export(context.Background(), d, wsA, src("a", "y"), 1<<20, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if es, _ := os.ReadDir(filepath.Join(d, string(wsA))); len(es) != 2 {
		t.Errorf("exports: %v", es)
	}
}

type dup struct{}

func (dup) Export(_ context.Context, _ workspace.ID, emit func(Item) error) (NotKept, error) {
	if err := emit(Item{Name: "a", Data: strings.NewReader("1")}); err != nil {
		return NotKept{}, err
	}
	return NotKept{}, emit(Item{Name: "a", Data: strings.NewReader("2")})
}

func TestASourceFailureOrACancellationLeavesNothingAndTheUmaskDoesNotWeakenTheModes(t *testing.T) {
	dir := tmp(t)
	s := src("a", "x")
	s.err = errors.New("git failed: /secret/path")
	if _, err := Export(context.Background(), dir, wsA, s, 1<<20, t0); err == nil || strings.Contains(err.Error(), "/secret") {
		t.Fatalf("err %v: the source's text must not leave", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Export(ctx, dir, wsA, src("a", "x"), 1<<20, t0); err == nil {
		t.Fatal("a cancelled export went on")
	}
	if es, _ := os.ReadDir(filepath.Join(dir, string(wsA))); len(es) != 0 {
		t.Fatalf("left %v", es)
	}
	// a restrictive umask must not break it and a loose one must not widen it
	old := syscallUmask(0o000)
	defer syscallUmask(old)
	res, err := Export(context.Background(), dir, wsA, src("a", "x"), 1<<20, t0)
	if err != nil {
		t.Fatal(err)
	}
	if i, _ := os.Stat(res.Dir); i.Mode().Perm() != 0o700 {
		t.Fatalf("the directory is %v under umask 0", i.Mode().Perm())
	}
	if i, _ := os.Stat(filepath.Join(res.Dir, "a")); i.Mode().Perm() != 0o600 {
		t.Fatalf("the file is %v under umask 0", i.Mode().Perm())
	}
}

// ---- review #1179 F4: the owner of the destination ------------------------------------------------------------------------------------------------------------

func asUID(t *testing.T, uid uint32) {
	t.Helper()
	old := bridgeUID
	bridgeUID = func() uint32 { return uid }
	t.Cleanup(func() { bridgeUID = old })
}

func TestTheArtifactDirectoryItsAncestorsAndTheWorkspaceDirectoryMustBeTheBridgesOrRoots(t *testing.T) {
	dir := tmp(t)
	// the Bridge is another user than the one that made these directories: refused at the artifact directory
	asUID(t, uint32(os.Geteuid())+1)
	if _, err := Export(context.Background(), dir, wsA, src("a", "x"), 1<<20, t0); err == nil {
		t.Fatal("an artifact directory of another owner was accepted")
	}
	if es, _ := os.ReadDir(dir); len(es) != 0 {
		t.Fatalf("left %v", es)
	}
	asUID(t, uint32(os.Geteuid()))
	// an ancestor that another user owns (the Bridge is root's friend only): the ancestors up to / are checked too; /tmp is root's and sticky, which is fine
	if _, err := Export(context.Background(), dir, wsA, src("a", "x"), 1<<20, t0); err != nil {
		t.Fatalf("the ordinary case: %v", err)
	}
	// an ancestor that is group-writable and not sticky
	root := tmp(t)
	loose := filepath.Join(root, "loose")
	if err := os.Mkdir(loose, 0o755); err != nil {
		t.Fatal(err)
	}
	art := filepath.Join(loose, "art")
	if err := os.Mkdir(art, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loose, 0o775); err != nil {
		t.Fatal(err)
	}
	if _, err := Export(context.Background(), art, wsA, src("a", "x"), 1<<20, t0); err == nil {
		t.Error("an artifact directory below a group-writable ancestor was accepted")
	}
	_ = os.Chmod(loose, 0o755)
	if _, err := Export(context.Background(), art, wsA, src("a", "x"), 1<<20, t0); err != nil {
		t.Errorf("a sound ancestor chain: %v", err)
	}
	// an ancestor that is a link
	lk := filepath.Join(root, "lk")
	if err := os.Symlink(loose, lk); err != nil {
		t.Fatal(err)
	}
	if _, err := Export(context.Background(), filepath.Join(lk, "art"), wsA, src("a", "y"), 1<<20, t0.Add(time.Hour)); err == nil {
		t.Error("an artifact directory below a link was accepted")
	}
	// the workspace directory of another owner
	d2 := tmp(t)
	if err := os.Mkdir(filepath.Join(d2, string(wsA)), 0o700); err != nil {
		t.Fatal(err)
	}
	asUID(t, uint32(os.Geteuid())+1)
	if _, err := Export(context.Background(), d2, wsA, src("a", "x"), 1<<20, t0); err == nil {
		t.Error("a workspace directory of another owner was accepted")
	}
}

func TestVerifyChecksTheModesAndTheOwnerToo(t *testing.T) {
	mk := func(t *testing.T) ExportResult {
		res, err := Export(context.Background(), tmp(t), wsA, src("a.diff", "AAAA"), 1<<20, t0)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	for name, mod := range map[string]func(*testing.T, ExportResult){
		"a file readable by the group":           func(t *testing.T, r ExportResult) { _ = os.Chmod(filepath.Join(r.Dir, "a.diff"), 0o640) },
		"a file readable by everyone":            func(t *testing.T, r ExportResult) { _ = os.Chmod(filepath.Join(r.Dir, "a.diff"), 0o644) },
		"an executable file":                     func(t *testing.T, r ExportResult) { _ = os.Chmod(filepath.Join(r.Dir, "a.diff"), 0o700) },
		"the manifest readable by everyone":      func(t *testing.T, r ExportResult) { _ = os.Chmod(filepath.Join(r.Dir, "manifest.json"), 0o644) },
		"the export directory open to the group": func(t *testing.T, r ExportResult) { _ = os.Chmod(r.Dir, 0o750) },
		"the export directory open to everyone":  func(t *testing.T, r ExportResult) { _ = os.Chmod(r.Dir, 0o755) },
	} {
		r := mk(t)
		mod(t, r)
		if _, err := Verify(r.Dir, r.Manifest); err == nil {
			t.Errorf("%s: the export verified", name)
		}
	}
	// the owner: the same export under another Bridge uid does not verify
	r := mk(t)
	if _, err := Verify(r.Dir, r.Manifest); err != nil {
		t.Fatal(err)
	}
	asUID(t, uint32(os.Geteuid())+1)
	if _, err := Verify(r.Dir, r.Manifest); err == nil {
		t.Error("an export of another owner verified")
	}
}

// Each owner check alone (review #1179 F4): the ones that the others would otherwise hide.
func TestEachOwnerCheckRefusesOnItsOwn(t *testing.T) {
	me := uint32(os.Geteuid())
	other := me + 1
	root := tmp(t)
	anc := filepath.Join(root, "anc")
	art := filepath.Join(anc, "art")
	if err := os.MkdirAll(art, 0o755); err != nil {
		t.Fatal(err)
	}
	// the artifact directory's own owner
	if err := checkArtifactDirAs(art, me); err != nil {
		t.Fatalf("the ordinary chain: %v", err)
	}
	if err := checkDirItselfAs(art, other); err == nil {
		t.Error("an artifact directory of another owner was accepted")
	}
	if err := checkDirItselfAs(art, me); err != nil {
		t.Fatalf("the directory itself: %v", err)
	}
	if err := checkArtifactDirAs(art, other); err == nil {
		t.Error("an artifact directory of another owner (and ancestors of another owner) was accepted")
	}
	// an ancestor of another owner with a directory that is the Bridge's: the Bridge here is the owner of art but anc is "another's" when the Bridge is somebody else; build it the other way round:
	// with the Bridge = me, art is mine and anc is mine; with the Bridge = other, only the ancestors rule can refuse a chain whose directory itself is accepted, so test the ancestors alone
	if err := checkAncestorsAs(art, me); err != nil {
		t.Fatalf("the ancestors of a sound chain: %v", err)
	}
	if err := checkAncestorsAs(art, other); err == nil {
		t.Error("an ancestor owned by neither root nor the Bridge was accepted")
	}
	// the workspace directory's owner
	id := filepath.Join(art, string(wsA))
	if err := os.Mkdir(id, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := privateDirAs(id, false, me); err != nil {
		t.Fatalf("the workspace directory: %v", err)
	}
	if err := privateDirAs(id, false, other); err == nil {
		t.Error("a workspace directory of another owner was accepted")
	}
	// Verify: the directory's owner and the manifest's owner, each alone
	res, err := Export(context.Background(), tmp(t), wsA, src(), 1<<20, t0) // no file: only the manifest is checked
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifyAs(res.Dir, res.Manifest, me, me, me); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if _, err := verifyAs(res.Dir, res.Manifest, other, me, me); err == nil {
		t.Error("an export directory of another owner verified")
	}
	if _, err := verifyAs(res.Dir, res.Manifest, me, other, me); err == nil {
		t.Error("a manifest of another owner verified")
	}
	res2, err := Export(context.Background(), tmp(t), wsA, src("a.diff", "AAAA"), 1<<20, t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifyAs(res2.Dir, res2.Manifest, me, me, other); err == nil {
		t.Error("files of another owner verified")
	}
}
