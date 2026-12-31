package inbox

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// FILE-FOR-AGENT-1 (task #2883, D237 (6)): the folder and the store of an owner's file for one agent, over a real directory.

type recShaper struct {
	dirs, files []string
	failDir     bool
	failFile    bool
	wide        []string
	onFile      func(path string)
}

func (s *recShaper) Dir(p string) error {
	if s.failDir {
		return errors.New("acl")
	}
	s.dirs = append(s.dirs, p)
	return nil
}

func (s *recShaper) File(p string) error {
	if fi, err := os.Lstat(p); err != nil || fi.Mode().Perm() != 0o600 {
		s.wide = append(s.wide, p) // a temporary file is the Bridge's alone until it is shaped
	}
	if s.onFile != nil {
		s.onFile(p)
	}
	if s.failFile {
		return errors.New("acl")
	}
	s.files = append(s.files, p)
	return os.Chmod(p, 0o640) // what FileACL's mask makes of the mode
}

func rig(t *testing.T) (Folder, *recShaper, string) {
	t.Helper()
	d := t.TempDir()
	work := filepath.Join(d, "work")
	if err := os.MkdirAll(filepath.Join(work, "hopper"), 0o755); err != nil {
		t.Fatal(err)
	}
	sh := &recShaper{}
	return Folder{Work: work, Agent: "hopper", BridgeUID: uint32(os.Getuid()), Shape: sh}, sh, work
}

func code(t *testing.T, err error) (string, string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("not a closed refusal: %v", err)
	}
	return e.Outcome, e.Reason
}

func TestTheNameIsCleanedHereAndOfTheClosedShapeAndCleaningItAgainChangesNothing(t *testing.T) {
	good := map[string]string{
		"report.pdf": "report.pdf", "Annual Report (final).PDF": "Annual_Report_final.PDF", "rapör özeti.pdf": "rap_r_zeti.pdf", "a..b": "a.b", ".hidden": "hidden", "-rf": "rf", "x.tar.gz": "x.tar.gz",
		"a  b": "a_b", "a_-_b": "a_-_b", "trailing.": "trailing", "UPPER": "UPPER", "1": "1", "résumé": "r_sum",
	}
	for in, want := range good {
		got, ok := CleanName(in)
		if !ok || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, ok, want)
		}
		if again, ok := CleanName(got); !ok || again != got {
			t.Errorf("%q: cleaning %q again gave %q %v", in, got, again, ok)
		}
	}
	for _, in := range []string{"", "..", ".", "...", "___", "---", "a/b", "../x", `a\b`, "a\x00b", "a\nb", "a\tb", "a‮b", "a b", "a​b", "\xff\xfe", strings.Repeat("a", 256), "   ", "ü", "(((", "/etc/passwd"} {
		if got, ok := CleanName(in); ok {
			t.Errorf("%q was accepted as %q", in, got)
		}
	}
	long := strings.Repeat("a", 100) + ".pdf"
	got, ok := CleanName(long)
	if !ok || len(got) != MaxNameLen || !strings.HasSuffix(got, ".pdf") {
		t.Errorf("a long name: %q %v", got, ok)
	}
	got, ok = CleanName(strings.Repeat("b", 100))
	if !ok || len(got) != MaxNameLen {
		t.Errorf("a long name with no extension: %d %v", len(got), ok)
	}
	got, ok = CleanName(strings.Repeat("c", 70) + "." + strings.Repeat("d", 40))
	if !ok || len(got) > MaxNameLen {
		t.Errorf("a long extension: %q %v", got, ok)
	}
}

func TestAFileIsStoredInTheAgentsInboxOutsideItsRepositoryWithItsCountsAndAClosedShape(t *testing.T) {
	f, sh, work := rig(t)
	body := bytes.Repeat([]byte("pdf-bytes "), 1000)
	res, err := f.Put("Site brief.pdf", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	if res.Name != "Site_brief.pdf" || res.Size != int64(len(body)) || res.Sum12 != hex.EncodeToString(sum[:])[:12] {
		t.Errorf("result %+v", res)
	}
	p := filepath.Join(work, ".inbox", "hopper", "Site_brief.pdf")
	got, err := os.ReadFile(p)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("stored bytes: %v", err)
	}
	fi, _ := os.Lstat(p)
	if fi.Mode().Perm() != 0o640 || !fi.Mode().IsRegular() {
		t.Errorf("file mode %v", fi.Mode())
	}
	for _, d := range []string{".inbox", ".inbox/hopper"} {
		di, err := os.Lstat(filepath.Join(work, d))
		if err != nil || !di.IsDir() || di.Mode().Perm() != 0o750 {
			t.Errorf("%s: %v %v", d, di, err)
		}
	}
	if len(sh.dirs) != 2 || len(sh.files) != 1 {
		t.Errorf("shaped %v %v", sh.dirs, sh.files)
	}
	if es, _ := os.ReadDir(filepath.Join(work, "hopper")); len(es) != 0 {
		t.Error("something was written into the agent's repository folder")
	}
	if es, _ := os.ReadDir(filepath.Join(work, ".inbox", "hopper")); len(es) != 1 {
		t.Errorf("%d entries left: a temporary file stayed", len(es))
	}
	if ContainerPath("hopper", res.Name) != "/work/.inbox/hopper/Site_brief.pdf" {
		t.Error("the container path")
	}
	l, err := f.List()
	if err != nil || len(l) != 1 || l[0].Name != "Site_brief.pdf" || l[0].Size != int64(len(body)) {
		t.Errorf("list %+v %v", l, err)
	}
}

func TestANameThatIsTakenGetsANumberBeforeItsExtensionAndNothingIsEverReplaced(t *testing.T) {
	f, sh, work := rig(t)
	for i, want := range []string{"a.pdf", "a-2.pdf", "a-3.pdf"} {
		res, err := f.Put("a.pdf", strings.NewReader("x"+strings.Repeat("y", i)))
		if err != nil || res.Name != want {
			t.Fatalf("%d: %+v %v", i, res, err)
		}
	}
	first, _ := os.ReadFile(filepath.Join(work, ".inbox", "hopper", "a.pdf"))
	if string(first) != "x" {
		t.Errorf("the first file was replaced: %q", first)
	}
	// the agent takes the name between the count and the link
	sh.onFile = func(string) {
		_ = os.WriteFile(filepath.Join(work, ".inbox", "hopper", "b.txt"), []byte("the agent's"), 0o640)
	}
	_, err := f.Put("b.txt", strings.NewReader("owner's"))
	if o, _ := code(t, err); o != TooMany {
		t.Errorf("a name taken at the last moment: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(work, ".inbox", "hopper", "b.txt")); string(b) != "the agent's" {
		t.Errorf("a file the agent made was replaced: %q", b)
	}
	if es, _ := os.ReadDir(filepath.Join(work, ".inbox", "hopper")); len(es) != 4 {
		t.Errorf("%d entries: a temporary file stayed", len(es))
	}
}

func TestTheBoundsAreTheProposalsNumbers(t *testing.T) {
	if MaxFileBytes != 16<<20 || MaxEntries != 8 || MaxFolderBytes != 64<<20 || MaxNameLen != 64 {
		t.Errorf("bounds %d %d %d %d", MaxFileBytes, MaxEntries, MaxFolderBytes, MaxNameLen)
	}
}

func TestAFileIsTheBridgesAloneUntilItIsShaped(t *testing.T) {
	f, sh, _ := rig(t)
	if _, err := f.Put("a.txt", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if len(sh.wide) != 0 {
		t.Errorf("a temporary file was wider than 0600 before it was shaped: %v", sh.wide)
	}
}

func TestTheBoundsHoldAtTheirEdgesAndARefusalLeavesNothingBehind(t *testing.T) {
	f, _, work := rig(t)
	dir := filepath.Join(work, ".inbox", "hopper")
	left := func() int { es, _ := os.ReadDir(dir); return len(es) }
	if _, err := f.Put("exact.bin", io.LimitReader(zero{}, MaxFileBytes)); err != nil {
		t.Fatalf("exactly the bound: %v", err)
	}
	_, err := f.Put("over.bin", io.LimitReader(zero{}, MaxFileBytes+1))
	if o, _ := code(t, err); o != TooBig {
		t.Errorf("one byte over: %v", err)
	}
	if left() != 1 {
		t.Errorf("%d entries after a refused file", left())
	}
	_, err = f.Put("none.bin", strings.NewReader(""))
	if o, r := code(t, err); o != Refused || r != ReasonEmpty || left() != 1 {
		t.Errorf("an empty file: %v %d", err, left())
	}
	for i := 0; i < 3; i++ { // 4 files of 16 MiB are the folder's bound
		if _, err := f.Put("f"+string(rune('a'+i))+".bin", io.LimitReader(zero{}, MaxFileBytes)); err != nil {
			t.Fatalf("file %d: %v", i, err)
		}
	}
	_, err = f.Put("one-more.bin", strings.NewReader("x"))
	if o, _ := code(t, err); o != TooBig {
		t.Errorf("past the folder's bytes: %v", err)
	}
	_ = os.Remove(filepath.Join(dir, "exact.bin"))
	_ = os.Remove(filepath.Join(dir, "fa.bin"))
	_ = os.Remove(filepath.Join(dir, "fb.bin"))
	_ = os.Remove(filepath.Join(dir, "fc.bin"))
	for i := 0; i < MaxEntries; i++ {
		if _, err := f.Put("s"+string(rune('a'+i)), strings.NewReader("x")); err != nil {
			t.Fatalf("small %d: %v", i, err)
		}
	}
	_, err = f.Put("ninth", strings.NewReader("x"))
	if o, _ := code(t, err); o != TooMany || left() != MaxEntries {
		t.Errorf("the ninth entry: %v %d", err, left())
	}
}

type zero struct{}

func (zero) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestAnythingThatIsNotWhatTheBridgeMadeIsRefusedAndNothingIsWrittenThroughIt(t *testing.T) {
	// the old shape: /work is a repository
	f, _, work := rig(t)
	_ = os.Mkdir(filepath.Join(work, ".git"), 0o755)
	_, err := f.Put("a.txt", strings.NewReader("x"))
	if o, r := code(t, err); o != Refused || r != ReasonOldShape {
		t.Errorf("old shape: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(work, ".inbox")); err == nil {
		t.Error("the folder was made in an old-shape workspace")
	}
	// no such agent
	f2, _, _ := rig(t)
	f2.Agent = "nobody"
	if _, err := f2.Put("a.txt", strings.NewReader("x")); err == nil {
		t.Error("a file for an agent that has no folder")
	} else if o, _ := code(t, err); o != NotReady {
		t.Errorf("no agent: %v", err)
	}
	// an agent folder that is a link
	f3, _, work3 := rig(t)
	_ = os.Remove(filepath.Join(work3, "hopper"))
	_ = os.Mkdir(filepath.Join(work3, "real"), 0o755)
	_ = os.Symlink("real", filepath.Join(work3, "hopper"))
	if _, err := f3.Put("a.txt", strings.NewReader("x")); err == nil {
		t.Error("an agent folder that is a link was used")
	}
	// .inbox is a link to another agent's folder, inside the work directory
	f4, _, work4 := rig(t)
	_ = os.Mkdir(filepath.Join(work4, "other"), 0o755)
	_ = os.Symlink("other", filepath.Join(work4, ".inbox"))
	_, err = f4.Put("a.txt", strings.NewReader("x"))
	if o, r := code(t, err); o != Refused || r != ReasonFolder {
		t.Errorf(".inbox as a link: %v", err)
	}
	if es, _ := os.ReadDir(filepath.Join(work4, "other")); len(es) != 0 {
		t.Error("a file went through the link into another folder")
	}
	// .inbox/hopper is a link
	f5, _, work5 := rig(t)
	_ = os.MkdirAll(filepath.Join(work5, ".inbox"), 0o750)
	_ = os.Symlink("../hopper", filepath.Join(work5, ".inbox", "hopper"))
	_, err = f5.Put("a.txt", strings.NewReader("x"))
	if o, r := code(t, err); o != Refused || r != ReasonFolder {
		t.Errorf("the agent's inbox as a link: %v", err)
	}
	if es, _ := os.ReadDir(filepath.Join(work5, "hopper")); len(es) != 0 {
		t.Error("a file went into the agent's repository folder through the link")
	}
	// a folder that is not the Bridge's
	f6, _, work6 := rig(t)
	_ = os.MkdirAll(filepath.Join(work6, ".inbox", "hopper"), 0o750)
	f6.BridgeUID = uint32(os.Getuid()) + 1
	if _, err := f6.Put("a.txt", strings.NewReader("x")); err == nil {
		t.Error("a folder of another owner was used")
	}
	// the work directory itself is a link, or is not an absolute clean path, or the agent's name is not one
	f7, _, work7 := rig(t)
	ln := work7 + "-link"
	_ = os.Symlink(work7, ln)
	f7.Work = ln
	if _, err := f7.Put("a.txt", strings.NewReader("x")); err == nil {
		t.Error("a work directory that is a link was used")
	}
	f8, _, _ := rig(t)
	f8.Work = "relative/work"
	if _, err := f8.Put("a.txt", strings.NewReader("x")); err == nil {
		t.Error("a relative work directory")
	}
	f9, _, work9 := rig(t)
	f9.Work = work9 + "/../" + filepath.Base(work9)
	if _, err := f9.Put("a.txt", strings.NewReader("x")); err == nil {
		t.Error("an unclean work directory")
	}
	for _, a := range []string{"", "Hopper", "a/b", "..", "a b", strings.Repeat("a", 17), "1a"} {
		f10, _, _ := rig(t)
		f10.Agent = a
		if _, err := f10.Put("a.txt", strings.NewReader("x")); err == nil {
			t.Errorf("agent %q", a)
		}
	}
	f11, _, _ := rig(t)
	f11.Shape = nil
	if _, err := f11.Put("a.txt", strings.NewReader("x")); err == nil {
		t.Error("no shaper")
	}
}

func TestABadNameAReadErrorAndAShapeFailureEachLeaveNothing(t *testing.T) {
	f, sh, work := rig(t)
	if _, err := f.Put("../../etc/passwd", strings.NewReader("x")); err == nil {
		t.Error("a path as a name")
	} else if o, _ := code(t, err); o != BadName {
		t.Errorf("%v", err)
	}
	if _, err := os.Lstat(filepath.Join(work, ".inbox")); err == nil {
		t.Error("a bad name made the folder")
	}
	if _, err := f.Put("ok.txt", io.MultiReader(strings.NewReader("part"), errReader{})); err == nil {
		t.Error("a read error was stored")
	}
	sh.failFile = true
	_, err := f.Put("ok.txt", strings.NewReader("x"))
	if o, r := code(t, err); o != Refused || r != ReasonShape {
		t.Errorf("a shaping failure: %v", err)
	}
	if es, _ := os.ReadDir(filepath.Join(work, ".inbox", "hopper")); len(es) != 0 {
		t.Errorf("%d entries left after failures", len(es))
	}
	f2, sh2, work2 := rig(t)
	sh2.failDir = true
	_, err = f2.Put("ok.txt", strings.NewReader("x"))
	if o, r := code(t, err); o != Refused || r != ReasonShape {
		t.Errorf("a folder that could not be shaped: %v", err)
	}
	_ = work2
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("disk") }

func TestAStaleTemporaryFileIsSweptAndAFreshOneIsLeftAlone(t *testing.T) {
	f, _, work := rig(t)
	if _, err := f.Put("first.txt", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, ".inbox", "hopper")
	for _, n := range []string{".tmp-old", ".tmp-new"} {
		_ = os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600)
	}
	_ = os.Chtimes(filepath.Join(dir, ".tmp-old"), time.Now().Add(-2*time.Hour), time.Now().Add(-2*time.Hour))
	if _, err := f.Put("second.txt", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, ".tmp-old")); err == nil {
		t.Error("the stale temporary file stayed")
	}
	if _, err := os.Lstat(filepath.Join(dir, ".tmp-new")); err != nil {
		t.Error("a fresh temporary file (a write in flight) was removed")
	}
}

func TestTheListSeesOnlyRegularFilesBySortedNameAndSaysSoWhenTheFolderIsNotTheBridges(t *testing.T) {
	f, _, work := rig(t)
	if l, err := f.List(); err != nil || len(l) != 0 {
		t.Fatalf("no folder yet: %v %v", l, err)
	}
	for _, n := range []string{"b.txt", "a.txt", "c.txt"} {
		if _, err := f.Put(n, strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(work, ".inbox", "hopper")
	_ = os.Mkdir(filepath.Join(dir, "subdir"), 0o750)
	_ = os.Symlink("/etc/passwd", filepath.Join(dir, "link"))
	_ = os.WriteFile(filepath.Join(dir, ".tmp-x"), []byte("x"), 0o600)
	l, err := f.List()
	if err != nil || len(l) != 3 || l[0].Name != "a.txt" || l[1].Name != "b.txt" || l[2].Name != "c.txt" {
		t.Errorf("list %+v %v", l, err)
	}
	_ = os.Remove(dir)
	os.RemoveAll(dir)
	_ = os.Symlink("../hopper", dir)
	if _, err := f.List(); err == nil {
		t.Error("a folder that is a link was listed")
	}
}

func TestEveryCleanedNameIsOfTheClosedShapeWhateverWasSent(t *testing.T) {
	shape := regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?$`)
	alphabet := []rune(strings.Repeat("aZ09._- ()\u00fc\u00e9\u4e2d", 12) + "/\\\u202e\u200b\t\x00")
	rnd := rand.New(rand.NewSource(7))
	n := 0
	for i := 0; i < 20000; i++ {
		var b strings.Builder
		for j, l := 0, 1+rnd.Intn(90); j < l; j++ {
			b.WriteRune(alphabet[rnd.Intn(len(alphabet))])
		}
		in := b.String()
		got, ok := CleanName(in)
		if !ok {
			continue
		}
		n++
		if len(got) > MaxNameLen || !shape.MatchString(got) || strings.Contains(got, "..") || strings.Contains(got, "_.") || strings.Contains(got, "._") || strings.Contains(got, "__") {
			t.Fatalf("%q gave %q", in, got)
		}
		if again, ok := CleanName(got); !ok || again != got {
			t.Fatalf("%q -> %q -> %q %v", in, got, again, ok)
		}
		if numbered(got, 3) == got || len(numbered(got, 3)) > MaxNameLen || !shape.MatchString(numbered(got, 3)) {
			t.Fatalf("numbering %q gave %q", got, numbered(got, 3))
		}
	}
	if n < 1000 {
		t.Errorf("only %d names were accepted: the generator does not reach the cleaning", n)
	}
}

func TestAnAgentThatSwapsItsFolderForALinkWhileTheFileIsWrittenGetsNothingAnywhereElse(t *testing.T) {
	f, sh, work := rig(t)
	if _, err := f.Put("first.txt", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, ".inbox", "hopper")
	sh.onFile = func(string) { // the agent has write on the work directory: it replaces its folder by a link to its repository
		_ = os.Rename(dir, dir+"-gone")
		_ = os.Symlink("../hopper", dir)
	}
	_, err := f.Put("second.txt", strings.NewReader("owner's file"))
	if err != nil {
		t.Logf("refused: %v", err) // either is safe: the write went to the folder that was opened, or nothing was written
	}
	if es, _ := os.ReadDir(filepath.Join(work, "hopper")); len(es) != 0 {
		t.Errorf("a file reached the agent's repository folder through the swapped link: %v", es)
	}
}
