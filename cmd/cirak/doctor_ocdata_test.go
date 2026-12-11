package main

import (
	"encoding/binary"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/ocdata"
)

// Task #1090: `cirak doctor` checks the OpenCode data directory of the service user (size, freelist, private permissions) and `doctor --fix` tightens the modes.

func (h *dh) ocFS() ocdata.FS {
	if h.ocHome == "" {
		return nil
	}
	return ocdata.OS{}
}

func (h *dh) ocHomeFn() func() (string, error) {
	if h.ocHome == "" {
		return nil
	}
	return func() (string, error) { return h.ocHome, nil }
}

func sqliteHeader(pages, free uint32) []byte {
	b := make([]byte, 100)
	copy(b, "SQLite format 3\x00")
	binary.BigEndian.PutUint16(b[16:], 4096)
	binary.BigEndian.PutUint32(b[24:], 1)
	binary.BigEndian.PutUint32(b[28:], pages)
	binary.BigEndian.PutUint32(b[36:], free)
	binary.BigEndian.PutUint32(b[92:], 1)
	return b
}

// ocHome makes <tmp>/.local/share/opencode with the given modes and returns the home.
func ocHome(t *testing.T, dirMode, dbMode fs.FileMode, free uint32, size int64) (home, dir, db string) {
	t.Helper()
	home, _ = filepath.EvalSymlinks(t.TempDir())
	dir = filepath.Join(home, ".local", "share", "opencode")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db = filepath.Join(dir, "opencode.db")
	if err := os.WriteFile(db, sqliteHeader(1000, free), 0o600); err != nil {
		t.Fatal(err)
	}
	if size == 0 {
		size = 4096 * 1000
	}
	if err := os.Truncate(db, size); err != nil {
		t.Fatal(err)
	}
	for p, m := range map[string]fs.FileMode{db: dbMode, dir: dirMode} {
		if err := os.Chmod(p, m); err != nil {
			t.Fatal(err)
		}
	}
	return home, dir, db
}

func ocPermOf(t *testing.T, p string) fs.FileMode {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func TestDoctorPassesAPrivateSmallOpenCodeDatabase(t *testing.T) {
	h := newDH(t)
	h.ocHome, _, _ = ocHome(t, 0o700, 0o600, 10, 0)
	if code := h.run("--config", h.f.cfg); code != 0 || !strings.Contains(h.out.String(), "opencode data:") {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
}

func TestDoctorRefusesAnOpenCodeDataDirectoryOthersCanRead(t *testing.T) {
	h := newDH(t)
	var dir, db string
	h.ocHome, dir, db = ocHome(t, 0o755, 0o644, 10, 0)
	code := h.run("--config", h.f.cfg)
	out := h.out.String()
	if code != 2 {
		t.Fatalf("exit %d, want 2 (a refusal)\n%s", code, out)
	}
	for _, want := range []string{"the directory " + dir + " is mode 0755", "the file " + db + " is mode 0644", "cirak doctor --fix"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestDoctorWarnsAboutAnOpenCodeDatabaseOverTwoGiBAndAFullFreelist(t *testing.T) {
	h := newDH(t)
	h.ocHome, _, _ = ocHome(t, 0o700, 0o600, 10, 2<<30+4096)
	code := h.run("--config", h.f.cfg)
	if code != 1 || !strings.Contains(h.out.String(), "larger than 2 GiB") || !strings.Contains(h.out.String(), "VACUUM") {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	h2 := newDH(t)
	h2.ocHome, _, _ = ocHome(t, 0o700, 0o600, 600, 0)
	if code := h2.run("--config", h2.f.cfg); code != 1 || !strings.Contains(h2.out.String(), "free pages") {
		t.Fatalf("freelist: exit %d\n%s", code, h2.all())
	}
}

func TestDoctorFixTightensTheOpenCodeDataModes(t *testing.T) {
	h := newDH(t)
	var dir, db string
	h.ocHome, dir, db = ocHome(t, 0o755, 0o644, 10, 0)
	if code := h.run("--config", h.f.cfg, "--fix", "--yes"); code != 0 {
		t.Fatalf("exit %d after the fix\n%s", code, h.all())
	}
	if ocPermOf(t, dir) != 0o700 || ocPermOf(t, db) != 0o600 {
		t.Fatalf("modes after --fix: dir %04o db %04o", ocPermOf(t, dir), ocPermOf(t, db))
	}
	if !strings.Contains(h.out.String(), "fixed: "+dir+" 0755 -> 0700") || !strings.Contains(h.out.String(), "re-check after the fix") {
		t.Fatalf("%s", h.out.String())
	}
}

func TestDoctorFixDryRunAndANoAnswerChangeNothing(t *testing.T) {
	h := newDH(t)
	var dir, db string
	h.ocHome, dir, db = ocHome(t, 0o755, 0o644, 10, 0)
	if code := h.run("--config", h.f.cfg, "--fix", "--dry-run"); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if ocPermOf(t, dir) != 0o755 || ocPermOf(t, db) != 0o644 || !strings.Contains(h.out.String(), "would chmod go-rwx "+dir) {
		t.Fatalf("dry-run changed %04o %04o\n%s", ocPermOf(t, dir), ocPermOf(t, db), h.out.String())
	}
	h2 := newDH(t)
	h2.ocHome, dir, db = ocHome(t, 0o755, 0o644, 10, 0)
	h2.stdin = "n\nn\n"
	h2.run("--config", h2.f.cfg, "--fix")
	if ocPermOf(t, dir) != 0o755 || ocPermOf(t, db) != 0o644 {
		t.Fatalf("a 'no' changed the modes: %04o %04o", ocPermOf(t, dir), ocPermOf(t, db))
	}
	h3 := newDH(t)
	h3.ocHome, dir, db = ocHome(t, 0o755, 0o644, 10, 0)
	h3.stdin = "y\ny\n"
	h3.run("--config", h3.f.cfg, "--fix")
	if ocPermOf(t, dir) != 0o700 || ocPermOf(t, db) != 0o600 {
		t.Fatalf("a 'yes' did not tighten: %04o %04o", ocPermOf(t, dir), ocPermOf(t, db))
	}
}

// The check is off unless the doctor is wired for it, so no other test (and no run without a service home) reads a real home.
func TestDoctorWithoutTheOpenCodeDataWiringSaysNothingOfIt(t *testing.T) {
	h := newDH(t)
	if h.run("--config", h.f.cfg); strings.Contains(h.out.String(), "opencode data:") {
		t.Fatalf("%s", h.out.String())
	}
}

func TestDoctorXDGDataHomeOfTheServiceEnvironmentIsUsed(t *testing.T) {
	h := newDH(t)
	home, _, _ := ocHome(t, 0o700, 0o600, 10, 0)
	xdg := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(filepath.Join(xdg, "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(xdg, "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.ocHome = home
	h.env["XDG_DATA_HOME"] = xdg
	if code := h.run("--config", h.f.cfg); code != 2 || !strings.Contains(h.out.String(), filepath.Join(xdg, "opencode")+" is mode 0755") {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
}

func TestDataNoticeFuncSummarizesCachesAndNeverShowsAPath(t *testing.T) {
	home, dir, _ := ocHome(t, 0o755, 0o644, 10, 0)
	now := time.Unix(1_800_000_000, 0)
	calls := 0
	fsys := &countFS{FS: ocdata.OS{}, n: &calls}
	f := dataNoticeFunc(func(string) string { return "" }, func() (string, error) { return home, nil }, os.Getuid(), fsys, func() time.Time { return now })
	got := f()
	if len(got) != 1 || got[0].Level != "refuse" || got[0].Label != "OpenCode data" || strings.Contains(got[0].Text, dir) || strings.Contains(got[0].Text, home) {
		t.Fatalf("%+v", got)
	}
	first := calls
	f()
	if calls != first {
		t.Fatalf("the check ran again inside a minute (%d -> %d lstats)", first, calls)
	}
	now = now.Add(61 * time.Second)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "opencode.db"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := f(); calls == first || got[0].Level != "ok" {
		t.Fatalf("after the cache expired: %+v (%d lstats)", got, calls)
	}
}

type countFS struct {
	ocdata.FS
	n *int
}

func (c *countFS) Lstat(p string) (fs.FileInfo, error) { *c.n++; return c.FS.Lstat(p) }

// Review #1094 F1: one stdin feeds every prompt of a `doctor --fix` run. Two readers on the same pipe would let the first buffer the answers of the second
// (printf 'y\ny\ny\ny\n' | cirak doctor --fix), and the OpenCode data prompts would see end of input and skip.
func TestDoctorFixSharesOneStdinBetweenTheChainAndTheOpenCodeData(t *testing.T) {
	h := newDH(t)
	local, state, _ := chainedLockDir(t, h)
	var dir, db string
	h.ocHome, dir, db = ocHome(t, 0o755, 0o644, 10, 0)
	h.stdin = "y\ny\ny\ny\n" // two chain components, then the data directory and the database
	if code := h.run("--config", h.f.cfg, "--fix"); code != 0 {
		t.Fatalf("exit %d: not every prompt got its answer\n%s", code, h.all())
	}
	if permOf(t, local) != 0o755 || permOf(t, state) != 0o755 {
		t.Fatalf("the chain fixes were not applied: %04o %04o", permOf(t, local), permOf(t, state))
	}
	if ocPermOf(t, dir) != 0o700 || ocPermOf(t, db) != 0o600 {
		t.Fatalf("the OpenCode data fixes lost their answers: dir %04o db %04o\n%s", ocPermOf(t, dir), ocPermOf(t, db), h.out.String())
	}
	// a 'no' for the first chain component and 'y' for the rest still reaches the data prompts, in order
	h2 := newDH(t)
	local2, state2, _ := chainedLockDir(t, h2)
	h2.ocHome, dir, db = ocHome(t, 0o755, 0o644, 10, 0)
	h2.stdin = "n\ny\nn\ny\n"
	h2.run("--config", h2.f.cfg, "--fix")
	if permOf(t, local2) != 0o775 || permOf(t, state2) != 0o755 || ocPermOf(t, dir) != 0o755 || ocPermOf(t, db) != 0o600 {
		t.Fatalf("the answers were not read in order: local %04o state %04o dir %04o db %04o", permOf(t, local2), permOf(t, state2), ocPermOf(t, dir), ocPermOf(t, db))
	}
}
