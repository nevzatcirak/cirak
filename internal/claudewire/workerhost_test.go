//go:build linux

package claudewire

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// ADR-035 slice S2: the production worker host over REAL temp directories, and the worker admission of the harness.

const hostUUID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"

func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func mkPrivate(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(p, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func inode(t *testing.T, p string) uint64 {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Lstat(p, &st); err != nil {
		t.Fatal(err)
	}
	return st.Ino
}

func TestOSWorkerHostEnsureTmp(t *testing.T) {
	uid := uint32(os.Getuid())
	base := realTemp(t)
	p := filepath.Join(base, "cw-b")
	if err := (OSWorkerHost{}).EnsureTmp(p, uid); err != nil {
		t.Fatalf("a fresh temp directory: %v", err)
	}
	if info, err := os.Lstat(p); err != nil || info.Mode().Perm() != 0o700 || !info.IsDir() {
		t.Fatalf("created %v %v", info, err)
	}
	if err := (OSWorkerHost{}).EnsureTmp(p, uid); err != nil {
		t.Fatalf("an existing private directory: %v", err)
	}
	// pre-created by someone else's means: a symlink or an open mode refuses the run, and nothing is replaced
	link := filepath.Join(base, "cw-l")
	if err := os.Symlink(base, link); err != nil {
		t.Fatal(err)
	}
	if err := (OSWorkerHost{}).EnsureTmp(link, uid); err == nil {
		t.Error("a symlinked temp directory was accepted")
	}
	open := filepath.Join(base, "cw-o")
	if err := os.Mkdir(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := (OSWorkerHost{}).EnsureTmp(open, uid); err == nil {
		t.Error("a 0755 temp directory was accepted")
	}
	if err := (OSWorkerHost{}).EnsureTmp(p, uid+1); err == nil {
		t.Error("a temp directory of another uid was accepted")
	}
}

func TestOSWorkerHostPinConfig(t *testing.T) {
	uid := uint32(os.Getuid())
	dir := mkPrivate(t, filepath.Join(realTemp(t), "cfg", "b"))
	settings := filepath.Join(dir, "settings.json")
	if err := (OSWorkerHost{}).PinConfig(dir, uid, `{"a":1}`); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(settings)
	info, _ := os.Lstat(settings)
	if err != nil || string(got) != `{"a":1}` || info.Mode().Perm() != 0o600 {
		t.Fatalf("written %q mode %v %v", got, info.Mode(), err)
	}
	ino := inode(t, settings)
	if err := (OSWorkerHost{}).PinConfig(dir, uid, `{"a":1}`); err != nil || inode(t, settings) != ino {
		t.Fatalf("an equal file was rewritten (%v)", err)
	}
	// a widened file (the operator, or an injected run, edited it) is replaced by the canonical one
	if err := os.WriteFile(settings, []byte(`{"permissions":{"allow":["Edit"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (OSWorkerHost{}).PinConfig(dir, uid, `{"a":1}`); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(settings); string(got) != `{"a":1}` {
		t.Fatalf("not re-pinned: %q", got)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Fatalf("a temporary file was left: %v", ents)
	}
	// a symlinked settings.json is refused, its target untouched
	target := filepath.Join(realTemp(t), "elsewhere.json")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(settings)
	if err := os.Symlink(target, settings); err != nil {
		t.Fatal(err)
	}
	if err := (OSWorkerHost{}).PinConfig(dir, uid, `{"a":1}`); err == nil {
		t.Error("a symlinked settings.json was accepted")
	}
	if got, _ := os.ReadFile(target); string(got) != "keep" {
		t.Fatal("the symlink target was written")
	}
	// the directory must be the maintainer's private directory: absent, open or a symlink refuses
	open := filepath.Join(realTemp(t), "open")
	if err := os.Mkdir(open, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(open, 0o755)
	for _, d := range []string{filepath.Join(realTemp(t), "absent"), open} {
		if err := (OSWorkerHost{}).PinConfig(d, uid, "{}"); err == nil {
			t.Errorf("config directory %s accepted", d)
		}
	}
}

func TestOSWorkerHostRecordSurvivesARestart(t *testing.T) {
	uid := uint32(os.Getuid())
	dir := filepath.Join(realTemp(t), "created")
	rec := claudecode.WorkerRecord{Dir: dir, UID: uid}
	if rec.Has(hostUUID) {
		t.Fatal("recorded before the record")
	}
	if err := (OSWorkerHost{}).Record(rec, hostUUID); err != nil {
		t.Fatal(err)
	}
	// a fresh value over the same directory (a restart) still sees it
	if !(claudecode.WorkerRecord{Dir: dir, UID: uid}).Has(hostUUID) {
		t.Fatal("the record did not survive")
	}
	if info, _ := os.Lstat(dir); info.Mode().Perm() != 0o700 {
		t.Fatalf("record directory mode %v", info.Mode())
	}
	if err := (OSWorkerHost{}).Record(rec, hostUUID); err == nil {
		t.Error("a second record of the same uuid was accepted")
	}
	if err := (OSWorkerHost{}).Record(rec, "../x"); err == nil {
		t.Error("a non-uuid record name was accepted")
	}
	open := filepath.Join(realTemp(t), "open")
	if err := os.Mkdir(open, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(open, 0o755)
	if err := (OSWorkerHost{}).Record(claudecode.WorkerRecord{Dir: open, UID: uid}, hostUUID); err == nil {
		t.Error("an open record directory was accepted")
	}
}

func TestOSWorkerHostListNamesAndFreeBytes(t *testing.T) {
	base := realTemp(t)
	for _, n := range []string{"b", "a", ".gh"} {
		if err := os.Mkdir(filepath.Join(base, n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got, err := (OSWorkerHost{}).ListNames(base)
	if err != nil || strings.Join(got, ",") != ".gh,a,b" {
		t.Fatalf("names %v %v", got, err)
	}
	if got, err := (OSWorkerHost{}).ListNames(filepath.Join(base, "none")); err != nil || len(got) != 0 {
		t.Fatalf("a missing directory: %v %v", got, err)
	}
	if free, err := (OSWorkerHost{}).FreeBytes(base); err != nil || free == 0 {
		t.Fatalf("free %d %v", free, err)
	}
}

// The harness admits a worker session only from a worker's config tree AND with a record (Q9), and lists only those.
func TestHarnessAdmitsOnlyRecordedWorkerSessions(t *testing.T) {
	base := realTemp(t)
	home := filepath.Join(base, "home")
	root := filepath.Join(base, "srv", "workers", "b")
	cfgDir := filepath.Join(base, "state", "claude-worker", "b")
	d := filepath.Join(root, "repo")
	for _, p := range []string{filepath.Join(home, ".claude", "projects"), d} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	enc := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, d)
	nd := mkPrivate(t, filepath.Join(cfgDir, "projects", enc))
	if err := os.WriteFile(filepath.Join(nd, hostUUID+".jsonl"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := claudecode.WorkerRecord{Dir: filepath.Join(base, "created"), UID: uint32(os.Getuid())}
	h := &Harness{disc: &claudecode.Discovery{FS: claudecode.OSTree{}, Home: home, Roots: []string{filepath.Join(base, "srv")}},
		workers: map[string]*claudecode.Discovery{root: {FS: claudecode.OSTree{}, Home: home, Roots: []string{root}, ConfigRoot: cfgDir}},
		record:  rec}
	ctx := context.Background()
	if _, err := h.AdmitByRoot(ctx, "claudecode:"+hostUUID); !errors.Is(err, claudecode.ErrNotAdmitted) {
		t.Fatalf("an unrecorded worker session = %v", err)
	}
	if list, err := h.ListByRoot(ctx); err != nil || len(list) != 0 {
		t.Fatalf("an unrecorded worker session is listed: %v %v", list, err)
	}
	if err := (OSWorkerHost{}).Record(rec, hostUUID); err != nil {
		t.Fatal(err)
	}
	s, err := h.AdmitByRoot(ctx, "claudecode:"+hostUUID)
	if err != nil || s.Root != d || s.Admitted == nil || !strings.HasPrefix(s.Admitted.Transcript, cfgDir+"/projects/") {
		t.Fatalf("a recorded worker session: %+v %v", s, err)
	}
	if list, err := h.ListByRoot(ctx); err != nil || len(list) != 1 || list[0].Root != d {
		t.Fatalf("listing %v %v", list, err)
	}
}

// ADR-035 slice S3: the production worker runtime always carries the single-writer scan: the Bridge's uid, every installed Claude Code directory
// family, and the real /proc reader unless a test supplies its own table.
func TestWorkerRuntimeCarriesTheSingleWriterScan(t *testing.T) {
	base := realTemp(t)
	root := filepath.Join(base, "srv", "wb")
	wc := &WorkerConfig{Roots: []string{root}, Lifecycle: filepath.Dir(root), ConfigBase: filepath.Join(base, "state", "claude-worker"),
		RecordDir: filepath.Join(base, "state", "created"), OpenCode: []string{filepath.Join(base, ".config", "opencode")},
		CommandDirs: []string{filepath.Join(base, ".local", "share", "claude", "versions")}}
	cfg := SingleUserConfig{Home: filepath.Join(base, "home"), ServiceUID: 4321, Worker: wc}
	rt, _, err := workerRuntime(cfg, claudecode.OSTree{})
	if err != nil {
		t.Fatal(err)
	}
	h := rt.Holders
	if h == nil || h.UID != 4321 || len(h.Families) != 1 || h.Families[0] != wc.CommandDirs[0] {
		t.Fatalf("the worker runtime has no single-writer scan for this uid and these binaries: %+v", h)
	}
	if _, ok := h.FS.(OSProcFS); !ok {
		t.Fatalf("the production scan does not read the real process table: %T", h.FS)
	}
	wc.Proc = fakeProcTable{}
	rt, _, err = workerRuntime(cfg, claudecode.OSTree{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rt.Holders.FS.(fakeProcTable); !ok {
		t.Fatalf("the test seam was not used: %T", rt.Holders.FS)
	}
}

type fakeProcTable struct{ claudecode.ProcFS }

// #1263 P3-2 (start): a worker root that contains the approved-extension directory is refused when the runtime is built.
func TestWorkerRuntimeRefusesARootOverlappingTheExtensionsDir(t *testing.T) {
	base := realTemp(t)
	root := filepath.Join(base, "srv", "wb")
	mk := func(ext string) SingleUserConfig {
		wc := &WorkerConfig{Roots: []string{root}, Lifecycle: filepath.Dir(root), ConfigBase: filepath.Join(base, "state", "claude-worker"), ExtensionsDir: ext,
			RecordDir: filepath.Join(base, "state", "created"), OpenCode: []string{filepath.Join(base, ".config", "opencode")},
			CommandDirs: []string{filepath.Join(base, ".local", "share", "claude", "versions")}}
		return SingleUserConfig{Home: filepath.Join(base, "home"), ServiceUID: 4321, Worker: wc}
	}
	if _, _, err := workerRuntime(mk(filepath.Join(base, "state", "claude-worker-extensions")), claudecode.OSTree{}); err != nil {
		t.Fatalf("a separate directory: %v", err)
	}
	for name, ext := range map[string]string{"inside the root": filepath.Join(root, "ext"), "the root": root, "the parent of the root": filepath.Dir(root)} {
		if _, _, err := workerRuntime(mk(ext), claudecode.OSTree{}); err == nil || !strings.Contains(err.Error(), "approved-extension directory") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
