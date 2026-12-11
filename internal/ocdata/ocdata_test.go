package ocdata

import (
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// Task #1090 (live findings 2026-12-10): the OpenCode database of the service user grew to 4.1 GB and sat in a 0755 directory as a 0644 file. Inspect
// reports a size over 2 GiB, a freelist over 25 %, and any group or other access to the data directory or to opencode.db, -wal and -shm. It reads
// nothing but the first 100 bytes of opencode.db (the SQLite header), never the rows.

func header(pageSize uint16, pages, free, counter, validFor uint32) []byte {
	h := make([]byte, 100)
	copy(h, "SQLite format 3\x00")
	binary.BigEndian.PutUint16(h[16:], pageSize)
	binary.BigEndian.PutUint32(h[24:], counter)
	binary.BigEndian.PutUint32(h[28:], pages)
	binary.BigEndian.PutUint32(h[36:], free)
	binary.BigEndian.PutUint32(h[92:], validFor)
	return h
}

func dataDir(t *testing.T, mode fs.FileMode) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "opencode")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d, mode); err != nil {
		t.Fatal(err)
	}
	return d
}

func put(t *testing.T, path string, mode fs.FileMode, data []byte, size int64) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if size > 0 {
		if err := os.Truncate(path, size); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func levels(fs []Finding) map[string][]string {
	m := map[string][]string{}
	for _, f := range fs {
		m[f.Level] = append(m[f.Level], f.Msg)
	}
	return m
}

func has(list []string, sub string) bool {
	for _, s := range list {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func TestAPrivateSmallDatabaseIsClean(t *testing.T) {
	d := dataDir(t, 0o700)
	put(t, filepath.Join(d, "opencode.db"), 0o600, header(4096, 1000, 10, 7, 7), 4096*1000)
	m := levels(Inspect(d, os.Getuid(), OS{}))
	if len(m["refuse"]) != 0 || len(m["warn"]) != 0 {
		t.Fatalf("a private small database was flagged: %v", m)
	}
	if !has(m["ok"], "opencode.db") {
		t.Fatalf("nothing said about the database: %v", m)
	}
}

func TestDirectoryAndFilesMustNotBeOpenToOthers(t *testing.T) {
	d := dataDir(t, 0o755)
	put(t, filepath.Join(d, "opencode.db"), 0o644, header(4096, 100, 1, 1, 1), 4096*100)
	put(t, filepath.Join(d, "opencode.db-wal"), 0o640, []byte("w"), 0)
	put(t, filepath.Join(d, "opencode.db-shm"), 0o604, []byte("s"), 0)
	fx := Inspect(d, os.Getuid(), OS{})
	m := levels(fx)
	for _, want := range []string{d + " is mode 0755", "opencode.db is mode 0644", "opencode.db-wal is mode 0640", "opencode.db-shm is mode 0604"} {
		if !has(m["refuse"], want) {
			t.Errorf("no refusal for %q: %v", want, m["refuse"])
		}
	}
	fixes := 0
	for _, f := range fx {
		if f.Fix != nil {
			fixes++
		}
	}
	if fixes != 4 {
		t.Fatalf("%d fixes offered, want the directory and the three files", fixes)
	}
	// 0400 and 0700 are private: nothing to say
	for _, p := range []string{"opencode.db", "opencode.db-wal", "opencode.db-shm"} {
		if err := os.Chmod(filepath.Join(d, p), 0o400); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	if m := levels(Inspect(d, os.Getuid(), OS{})); len(m["refuse"]) != 0 {
		t.Fatalf("private modes were refused: %v", m["refuse"])
	}
}

func TestSizeOverTwoGiBWarnsAndExactlyTwoGiBDoesNot(t *testing.T) {
	d := dataDir(t, 0o700)
	db := filepath.Join(d, "opencode.db")
	put(t, db, 0o600, header(4096, 524288, 0, 1, 1), 2<<30)
	if m := levels(Inspect(d, os.Getuid(), OS{})); has(m["warn"], "GiB") {
		t.Fatalf("exactly 2 GiB warned: %v", m["warn"])
	}
	if err := os.Truncate(db, 2<<30+1); err != nil {
		t.Fatal(err)
	}
	m := levels(Inspect(d, os.Getuid(), OS{}))
	if !has(m["warn"], "larger than 2 GiB") {
		t.Fatalf("a database over 2 GiB did not warn: %v", m)
	}
	for _, want := range []string{"archive_session", "delete_session", "VACUUM", "OpenCode stopped"} {
		if !has(m["warn"], want) {
			t.Errorf("the warning lacks the remediation %q: %v", want, m["warn"])
		}
	}
}

func TestFreelistOverAQuarterWarns(t *testing.T) {
	for name, tc := range map[string]struct {
		free uint32
		warn bool
	}{"25 percent exactly": {250, false}, "just over": {251, true}, "most of it": {900, true}, "none": {0, false}} {
		d := dataDir(t, 0o700)
		put(t, filepath.Join(d, "opencode.db"), 0o600, header(4096, 1000, tc.free, 3, 3), 4096*1000)
		m := levels(Inspect(d, os.Getuid(), OS{}))
		if got := has(m["warn"], "free pages"); got != tc.warn {
			t.Errorf("%s: warn=%v want %v (%v)", name, got, tc.warn, m)
		}
	}
}

func TestAStaleHeaderPageCountFallsBackToTheFileSize(t *testing.T) {
	d := dataDir(t, 0o700)
	// change counter != version-valid-for: the in-header page count is not trusted; the file holds 1000 pages of 4096
	put(t, filepath.Join(d, "opencode.db"), 0o600, header(4096, 5, 300, 9, 8), 4096*1000)
	if m := levels(Inspect(d, os.Getuid(), OS{})); !has(m["warn"], "free pages") {
		t.Fatalf("300 of 1000 pages free did not warn: %v", m)
	}
}

func TestANonSQLiteOrCorruptHeaderIsUnverifiedNotAGuess(t *testing.T) {
	d := dataDir(t, 0o700)
	put(t, filepath.Join(d, "opencode.db"), 0o600, []byte("not a database at all, just text that is long enough"), 0)
	m := levels(Inspect(d, os.Getuid(), OS{}))
	if !has(m["unverified"], "freelist") || len(m["warn"]) != 0 {
		t.Fatalf("%v", m)
	}
	put(t, filepath.Join(d, "opencode.db"), 0o600, header(4096, 10, 99, 1, 1), 4096*10) // more free pages than pages
	if m := levels(Inspect(d, os.Getuid(), OS{})); !has(m["unverified"], "freelist") || has(m["warn"], "free pages") {
		t.Fatalf("an impossible header was believed: %v", m)
	}
}

func TestASymbolicLinkIsNeverFollowedOrFixed(t *testing.T) {
	d := dataDir(t, 0o700)
	real := filepath.Join(t.TempDir(), "elsewhere.db")
	put(t, real, 0o644, header(4096, 100, 90, 1, 1), 4096*100)
	if err := os.Symlink(real, filepath.Join(d, "opencode.db")); err != nil {
		t.Fatal(err)
	}
	fx := Inspect(d, os.Getuid(), OS{})
	m := levels(fx)
	if !has(m["unverified"], "symbolic link") || len(m["refuse"]) != 0 || has(m["warn"], "free pages") {
		t.Fatalf("a symlinked database was followed: %v", m)
	}
	for _, f := range fx {
		if f.Fix != nil {
			t.Fatalf("a fix was offered for %v", f)
		}
	}
}

func TestAMissingDirectoryIsAHintNotAProblem(t *testing.T) {
	m := levels(Inspect(filepath.Join(t.TempDir(), "nope"), os.Getuid(), OS{}))
	if len(m["refuse"])+len(m["warn"]) != 0 || len(m["ok"]) != 1 {
		t.Fatalf("%v", m)
	}
}

func TestAnotherOwnersFileIsNamedAndNotOfferedForFixing(t *testing.T) {
	d := dataDir(t, 0o700)
	put(t, filepath.Join(d, "opencode.db"), 0o644, header(4096, 100, 1, 1, 1), 4096*100)
	fx := Inspect(d, os.Getuid()+12345, OS{}) // the service user is somebody else
	m := levels(fx)
	if !has(m["refuse"], "opencode.db is mode 0644") {
		t.Fatalf("%v", m)
	}
	for _, f := range fx {
		if f.Fix != nil {
			t.Fatalf("a fix offered for a file the service user does not own: %v", f)
		}
	}
	if !has(m["refuse"], "not owned by") {
		t.Fatalf("the foreign owner is not said: %v", m["refuse"])
	}
}

// recFS records every access: Inspect may stat the directory and the three database names and read the header of opencode.db, nothing else.
type recFS struct {
	OS
	lstat, header []string
}

func (r *recFS) Lstat(p string) (fs.FileInfo, error) {
	r.lstat = append(r.lstat, filepath.Base(p))
	return r.OS.Lstat(p)
}
func (r *recFS) ReadHeader(p string) ([]byte, error) {
	r.header = append(r.header, filepath.Base(p))
	return r.OS.ReadHeader(p)
}

func TestInspectTouchesOnlyTheDirectoryTheThreeNamesAndTheHeader(t *testing.T) {
	d := dataDir(t, 0o700)
	put(t, filepath.Join(d, "opencode.db"), 0o600, header(4096, 100, 1, 1, 1), 4096*100)
	put(t, filepath.Join(d, "opencode.db-wal"), 0o600, header(4096, 100, 90, 1, 1), 4096*100)
	put(t, filepath.Join(d, "opencode.db-shm"), 0o600, header(4096, 100, 90, 1, 1), 4096*100)
	put(t, filepath.Join(d, "auth.json"), 0o600, []byte(`{"key":"secret"}`), 0)
	put(t, filepath.Join(d, "other.db"), 0o600, header(4096, 100, 1, 1, 1), 4096*100)
	r := &recFS{}
	Inspect(d, os.Getuid(), r)
	for _, p := range append(append([]string{}, r.lstat...), r.header...) {
		if p != "opencode" && p != "opencode.db" && p != "opencode.db-wal" && p != "opencode.db-shm" {
			t.Fatalf("Inspect touched %s", p)
		}
	}
	if len(r.header) != 1 || r.header[0] != "opencode.db" {
		t.Fatalf("header reads: %v", r.header)
	}
}

func TestOSReadHeaderReadsAtMostOneHundredBytes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "opencode.db")
	put(t, p, 0o600, []byte(strings.Repeat("x", 5000)), 0)
	b, err := (OS{}).ReadHeader(p)
	if err != nil || len(b) != 100 {
		t.Fatalf("read %d bytes, %v", len(b), err)
	}
}

func TestDirResolvesXDGDataHomeThenTheHome(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	home := func() (string, error) { return "/home/svc", nil }
	if d, err := Dir(env(map[string]string{"XDG_DATA_HOME": "/srv/data"}), home); err != nil || d != "/srv/data/opencode" {
		t.Fatalf("%q %v", d, err)
	}
	if d, err := Dir(env(nil), home); err != nil || d != "/home/svc/.local/share/opencode" {
		t.Fatalf("%q %v", d, err)
	}
	if _, err := Dir(env(map[string]string{"XDG_DATA_HOME": "relative/path"}), home); err != nil {
		// a relative XDG_DATA_HOME is ignored by the XDG spec: the home default is used
		t.Fatalf("a relative XDG_DATA_HOME: %v", err)
	}
	if d, _ := Dir(env(map[string]string{"XDG_DATA_HOME": "relative/path"}), home); d != "/home/svc/.local/share/opencode" {
		t.Fatalf("a relative XDG_DATA_HOME was used: %q", d)
	}
}

// The console Health page shows one closed line per level: no path, no size, no message text of the doctor.
func TestSummarizeIsOneClosedLinePerWorstLevel(t *testing.T) {
	cases := []struct {
		fs    []Finding
		level string
		want  string
	}{
		{nil, OK, "no local OpenCode data"},
		{[]Finding{{Level: OK, Msg: "/home/x/.local/share/opencode/opencode.db is private"}}, OK, "private and within bounds"},
		{[]Finding{{Level: Warn, Msg: "x"}, {Level: Refuse, Msg: "y"}}, Refuse, "other local users can read"},
		{[]Finding{{Level: Unverified, Msg: "z"}, {Level: Warn, Msg: "w"}}, Warn, "large or mostly free pages"},
		{[]Finding{{Level: Unverified, Msg: "z"}}, Unverified, "could not be fully checked"},
	}
	for _, c := range cases {
		level, text := Summarize(c.fs)
		if level != c.level || !strings.Contains(text, c.want) {
			t.Errorf("%v: %s %q, want %s %q", c.fs, level, text, c.level, c.want)
		}
		if strings.Contains(text, "/") && !strings.Contains(text, "cirak doctor") {
			t.Errorf("a path leaked into %q", text)
		}
	}
}

// Review #1094 F2: ReadHeader checks the descriptor it opened, like FixPrivate: a regular file that is the same file the Lstat saw.
func TestReadHeaderRefusesAFileSwappedAfterTheLstatAndANonRegularFile(t *testing.T) {
	d := dataDir(t, 0o700)
	p := filepath.Join(d, "opencode.db")
	put(t, p, 0o600, header(4096, 10, 1, 1, 1), 4096*10)
	if b, err := (OS{}).ReadHeader(p); err != nil || len(b) != 100 {
		t.Fatalf("the plain read: %d bytes, %v", len(b), err)
	}
	other := filepath.Join(d, "other")
	put(t, other, 0o600, []byte(strings.Repeat("o", 300)), 0)
	headerHook = func() {
		_ = os.Remove(p)
		_ = os.Rename(other, p) // another file of the same user takes the name between the Lstat and the open
	}
	defer func() { headerHook = nil }()
	if b, err := (OS{}).ReadHeader(p); err == nil {
		t.Fatalf("a file swapped after the Lstat was read: %q", b[:10])
	}
	headerHook = nil
	fifo := filepath.Join(d, "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	// a FIFO that already holds 100 bytes (opened read-write so nothing blocks): they must not be read as a header
	w, err := os.OpenFile(fifo, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Write(header(4096, 10, 1, 1, 1)); err != nil {
		t.Fatal(err)
	}
	if b, err := (OS{}).ReadHeader(fifo); err == nil {
		t.Fatalf("a FIFO was read as a database header: %d bytes", len(b))
	}
}

type errFS struct{ OS }

func (errFS) Lstat(string) (fs.FileInfo, error) { return nil, errors.New("boom: not a path error") }

// Review #1094 F4: an error that is not a *PathError is still said, never "<nil>".
func TestAnUnwrappedErrorIsPrintedNotNil(t *testing.T) {
	fx := Inspect("/srv/x/opencode", os.Getuid(), errFS{})
	if len(fx) != 1 || fx[0].Level != Unverified || !strings.Contains(fx[0].Msg, "boom") || strings.Contains(fx[0].Msg, "<nil>") {
		t.Fatalf("%+v", fx)
	}
	if got := cause(errors.New("plain")); got.Error() != "plain" {
		t.Fatalf("cause = %v", got)
	}
	if got := cause(&fs.PathError{Op: "open", Path: "/x", Err: syscall.EACCES}); got != syscall.EACCES {
		t.Fatalf("cause of a path error = %v", got)
	}
}
