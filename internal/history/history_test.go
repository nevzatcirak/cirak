package history

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// CONSOLE-S5a (task #2388, D182): the History store. One file per day, written as things happen, 90 days, who/when/which job/its state, never the conversation.

var t0 = time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "history")
	s, err := OpenAt(dir, func() time.Time { return t0 })
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func entry(at time.Time, exec, state string) Entry {
	return Entry{T: at, Exec: exec, Session: "opencode:ses_abc", Title: "Fix retry", State: state}
}

func TestAnEntryIsReadBackWithWhoWhenWhichJobAndState(t *testing.T) {
	s, _ := open(t)
	if err := s.Append(entry(t0, "exe_1", "running")); err != nil {
		t.Fatal(err)
	}
	r, err := s.Read(t0.Add(-time.Hour), t0.Add(time.Hour), "")
	if err != nil || len(r.Entries) != 1 {
		t.Fatalf("%v %+v", err, r)
	}
	e := r.Entries[0]
	if !e.T.Equal(t0) || e.Exec != "exe_1" || e.Session != "opencode:ses_abc" || e.Title != "Fix retry" || e.State != "running" || e.Owner != "default" {
		t.Fatalf("%+v", e)
	}
}

func TestOneFilePerDayWithPrivateRights(t *testing.T) {
	s, dir := open(t)
	for i, d := range []time.Time{t0, t0.Add(24 * time.Hour), t0.Add(26 * time.Hour)} {
		if err := s.Append(entry(d, fmt.Sprintf("exe_%d", i), "running")); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"2026-12-28.jsonl", "2026-12-29.jsonl"} {
		fi, err := os.Stat(filepath.Join(dir, f))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", f, fi, err)
		}
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", fi.Mode())
	}
	b, _ := os.ReadFile(filepath.Join(dir, "2026-12-29.jsonl"))
	if n := bytes.Count(b, []byte("\n")); n != 2 {
		t.Fatalf("second day has %d lines", n)
	}
}

func TestOnlyTheClosedWordsAreStored(t *testing.T) {
	s, dir := open(t)
	for name, bad := range map[string]Entry{
		"state":   {T: t0, Exec: "exe_1", Session: "opencode:ses_a", State: "painting"},
		"exec":    {T: t0, Exec: "has space", Session: "opencode:ses_a", State: "running"},
		"session": {T: t0, Exec: "exe_1", Session: "/etc/passwd\n", State: "running"},
		"owner":   {T: t0, Exec: "exe_1", Session: "opencode:ses_a", State: "running", Owner: "A B"},
		"empty":   {},
	} {
		if err := s.Append(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if es, _ := os.ReadDir(dir); len(onlyDays(es)) != 0 {
		t.Fatalf("an invalid entry made a file: %v", es)
	}
}

func onlyDays(es []os.DirEntry) []string {
	var out []string
	for _, e := range es {
		if strings.HasSuffix(e.Name(), ".jsonl") {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestNoFieldCanCarryTheConversation(t *testing.T) {
	var keys []string
	b, _ := json.Marshal(Entry{T: t0, Exec: "e", Session: "s", Title: "t", State: "running", Owner: "x"})
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	for k := range m {
		keys = append(keys, k)
	}
	for _, k := range keys {
		switch k {
		case "t", "owner", "exec", "session", "title", "state":
		default:
			t.Errorf("unexpected stored field %q", k)
		}
	}
}

func TestTheTitleKeepsOneShortLineOfPlainText(t *testing.T) {
	cases := map[string]string{
		"Fix retry":                         "Fix retry",
		"  two   spaces \t and tab ":        "two spaces and tab",
		"first line\nsecond line is hidden": "first line",
		"bell\x07 and esc\x1b[31m red":      "bell and esc[31m red",
		"rtl ‮ override ​ zero":             "rtl override zero",
		"":                                  "",
		"\n\nonly later":                    "only later",
	}
	for in, want := range cases {
		if got := CleanTitle(in); got != want {
			t.Errorf("CleanTitle(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("ö", 300)
	if got := CleanTitle(long); len([]rune(got)) != MaxTitleRunes || !strings.HasSuffix(got, "…") {
		t.Errorf("long title: %d runes %q", len([]rune(got)), got)
	}
}

func TestTheLongestPossibleEntryIsStillUnderTheLineBound(t *testing.T) {
	s, dir := open(t)
	id := "a" + strings.Repeat("b", 127)
	e := Entry{T: t0, Owner: "o" + strings.Repeat("w", 63), Exec: id, Session: id, Title: strings.Repeat("<", 400), State: "waiting_for_permission"} // "<" is the longest escape: 6 bytes
	if err := s.Append(e); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "2026-12-28.jsonl"))
	if len(b) > MaxLine || len(b) < 700 {
		t.Fatalf("line of %d bytes", len(b))
	}
	e.Title = strings.Repeat("日本語", 400)
	if err := s.Append(e); err != nil {
		t.Fatal(err)
	}
}

func TestRetentionIs90DaysByTheNameOfTheFileAndOnlyOurFiles(t *testing.T) {
	s, dir := open(t)
	now := t0
	s.Now = func() time.Time { return now }
	old := now.AddDate(0, 0, -91)
	edge := now.AddDate(0, 0, -90)
	young := now.AddDate(0, 0, -89)
	for _, d := range []time.Time{old, edge, young} {
		if err := os.WriteFile(filepath.Join(dir, d.Format("2006-01-02")+".jsonl"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		// the file's own modification time says nothing: a copy made yesterday must still go by its day
		_ = os.Chtimes(filepath.Join(dir, d.Format("2006-01-02")+".jsonl"), now, now)
	}
	foreign := filepath.Join(dir, "notes.txt")
	_ = os.WriteFile(foreign, []byte("x"), 0o600)
	odd := filepath.Join(dir, "2026-13-45.jsonl")
	_ = os.WriteFile(odd, []byte("x"), 0o600)
	n, err := s.Prune()
	if err != nil || n != 2 {
		t.Fatalf("pruned %d %v", n, err)
	}
	// the day exactly 90 days ago is removed: a day is kept while it is less than 90 days old
	if left := onlyDays(mustDir(t, dir)); len(left) != 2 { // the young day and the file whose name is not a date
		t.Errorf("left %v", left)
	}
	for _, name := range []string{old.Format("2006-01-02"), edge.Format("2006-01-02")} {
		if _, err := os.Stat(filepath.Join(dir, name+".jsonl")); err == nil {
			t.Errorf("%s survived", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, young.Format("2006-01-02")+".jsonl")); err != nil {
		t.Errorf("a young day went: %v", err)
	}
	for _, p := range []string{foreign, odd} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was removed", p)
		}
	}
}

func mustDir(t *testing.T, dir string) []os.DirEntry {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return es
}

func TestOpenPrunesAtTheStart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "history")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, time.Now().UTC().AddDate(0, 0, -120).Format("2006-01-02")+".jsonl")
	_ = os.WriteFile(old, []byte("{}\n"), 0o600)
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); err == nil {
		t.Fatal("an old day survived the start")
	}
}

func TestATornLastLineAfterACrashIsSkippedAndTheRestIsRead(t *testing.T) {
	s, dir := open(t)
	_ = s.Append(entry(t0, "exe_1", "running"))
	p := filepath.Join(dir, "2026-12-28.jsonl")
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(`{"t":"2026-12-28T10:01:00Z","exec":"exe_2","sess`) // the power went here
	_ = f.Close()
	r, err := s.Read(t0.Add(-time.Hour), t0.Add(time.Hour), "")
	if err != nil || len(r.Entries) != 1 || r.Skipped != 1 {
		t.Fatalf("%v %+v", err, r)
	}
	// the next write after the restart starts on a fresh line, so it is not glued to the torn one
	if err := s.Append(entry(t0.Add(time.Minute), "exe_3", "completed")); err != nil {
		t.Fatal(err)
	}
	r, _ = s.Read(t0.Add(-time.Hour), t0.Add(time.Hour), "")
	if len(r.Entries) != 2 || r.Entries[1].Exec != "exe_3" {
		t.Fatalf("%+v", r)
	}
}

func TestGarbageInAFileNeverFailsTheReading(t *testing.T) {
	s, dir := open(t)
	_ = os.WriteFile(filepath.Join(dir, "2026-12-28.jsonl"), []byte("not json\n{\"t\":\"x\"}\n\x00\x00\n"+`{"t":"2026-12-28T10:00:00Z","exec":"exe_1","session":"s1","state":"running","extra":1}`+"\n"), 0o600)
	r, err := s.Read(t0.Add(-time.Hour), t0.Add(time.Hour), "")
	if err != nil || len(r.Entries) != 0 || r.Skipped != 4 {
		t.Fatalf("%v %+v", err, r)
	}
}

func TestADayFileOverTheBoundStopsTakingEntriesAndSaysWhere(t *testing.T) {
	s, dir := open(t)
	s.MaxDayBytes = 600
	var full error
	i := 0
	for ; i < 50 && full == nil; i++ {
		full = s.Append(entry(t0.Add(time.Duration(i)*time.Second), fmt.Sprintf("exe_%d", i), "running"))
	}
	if !errors.Is(full, ErrFull) {
		t.Fatalf("never full after %d entries", i)
	}
	fi, _ := os.Stat(filepath.Join(dir, "2026-12-28.jsonl"))
	if fi.Size() > 600 {
		t.Fatalf("file of %d bytes over a bound of 600", fi.Size())
	}
	// the next day is a fresh file with its own bound; what was lost is a gap that the reading names
	if err := s.Append(entry(t0.Add(24*time.Hour), "exe_next", "running")); err != nil {
		t.Fatal(err)
	}
	r, _ := s.Read(t0.Add(-time.Hour), t0.Add(48*time.Hour), "")
	if len(r.Gaps) != 1 || r.Gaps[0].Why != "full" || r.Gaps[0].From.Before(t0) {
		t.Fatalf("gaps %+v", r.Gaps)
	}
	// a gap is put on record once: later writes do not repeat it
	if err := s.Append(entry(t0.Add(25*time.Hour), "exe_next2", "completed")); err != nil {
		t.Fatal(err)
	}
	if r, _ = s.Read(t0.Add(-time.Hour), t0.Add(48*time.Hour), ""); len(r.Gaps) != 1 {
		t.Fatalf("the gap was written again: %+v", r.Gaps)
	}
}

func TestTheWholeStoreHasABoundToo(t *testing.T) {
	s, dir := open(t)
	s.MaxTotalBytes = 900
	var err error
	for i := 0; i < 20 && err == nil; i++ {
		err = s.Append(entry(t0.Add(time.Duration(i)*24*time.Hour), fmt.Sprintf("exe_%d", i), "running"))
	}
	if !errors.Is(err, ErrFull) {
		t.Fatalf("%v", err)
	}
	var sum int64
	for _, e := range mustDir(t, dir) {
		if strings.HasSuffix(e.Name(), ".jsonl") {
			fi, _ := e.Info()
			sum += fi.Size()
		}
	}
	if sum > 900+int64(MaxLine) {
		t.Fatalf("store of %d bytes over 900", sum)
	}
}

func TestABrokenDirectoryIsAnErrorForTheCallerAndNeverAPanic(t *testing.T) {
	s, dir := open(t)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("a file where the directory was"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(entry(t0, "exe_1", "running")); err == nil {
		t.Fatal("want an error")
	}
	if _, err := s.Read(t0.Add(-time.Hour), t0.Add(time.Hour), ""); err == nil {
		t.Fatal("want an error")
	}
}

func TestADirectoryOthersCanWriteIsRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "history")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err != nil {
		t.Fatalf("a directory the owner can narrow is narrowed, not refused: %v", err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("mode %v", fi.Mode())
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(link); !errors.Is(err, ErrNotPrivate) {
		t.Fatalf("a symlink is refused: %v", err)
	}
}

func TestTheStoreSaysFromWhenItKnows(t *testing.T) {
	s, dir := open(t)
	r, _ := s.Read(t0.Add(-time.Hour), t0.Add(time.Hour), "")
	if !r.Since.Equal(t0) {
		t.Fatalf("since %v, want the first start %v", r.Since, t0)
	}
	// a second start does not move it
	s2, err := OpenAt(dir, func() time.Time { return t0.Add(48 * time.Hour) })
	if err != nil {
		t.Fatal(err)
	}
	r, _ = s2.Read(t0.Add(-time.Hour), t0.Add(time.Hour), "")
	if !r.Since.Equal(t0) {
		t.Fatalf("since moved to %v", r.Since)
	}
	if fi, err := os.Stat(filepath.Join(dir, "since")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("since file: %v %v", fi, err)
	}
}

func TestAnOwnerIsStoredOnlyWhenItIsNotTheFixedOneAndFiltersTheReading(t *testing.T) {
	s, dir := open(t)
	a := entry(t0, "exe_1", "running")
	b := entry(t0.Add(time.Second), "exe_2", "running")
	b.Owner = "ayse"
	if err := s.Append(a); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(b); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "2026-12-28.jsonl"))
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if strings.Contains(lines[0], "owner") || !strings.Contains(lines[1], `"owner":"ayse"`) {
		t.Fatalf("%s", raw)
	}
	// the fixed owner written out is the same as no owner at all
	c := entry(t0.Add(2*time.Second), "exe_3", "running")
	c.Owner = "default"
	if err := s.Append(c); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(filepath.Join(dir, "2026-12-28.jsonl"))
	if strings.Contains(strings.Split(strings.TrimSpace(string(raw)), "\n")[2], "owner") {
		t.Fatalf("the fixed owner was written: %s", raw)
	}
	for owner, want := range map[string][]string{"default": {"exe_1", "exe_3"}, "ayse": {"exe_2"}, "": {"exe_1", "exe_2", "exe_3"}, "nobody": nil} {
		r, _ := s.Read(t0.Add(-time.Hour), t0.Add(time.Hour), owner)
		var got []string
		for _, e := range r.Entries {
			got = append(got, e.Exec)
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("owner %q: %v, want %v", owner, got, want)
		}
	}
}

func TestReadWindowAndOrder(t *testing.T) {
	s, _ := open(t)
	for i := 0; i < 5; i++ {
		_ = s.Append(entry(t0.Add(time.Duration(i)*time.Hour), fmt.Sprintf("exe_%d", i), "running"))
	}
	r, _ := s.Read(t0.Add(time.Hour), t0.Add(3*time.Hour), "")
	if len(r.Entries) != 3 || r.Entries[0].Exec != "exe_1" || r.Entries[2].Exec != "exe_3" {
		t.Fatalf("%+v", r.Entries)
	}
}

func TestConcurrentAppendsAreAllWholeLines(t *testing.T) {
	s, _ := open(t)
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := s.Append(entry(t0.Add(time.Duration(i)*time.Second), fmt.Sprintf("exe_%d", i), "running")); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	r, _ := s.Read(t0.Add(-time.Hour), t0.Add(time.Hour), "")
	if len(r.Entries) != 40 || r.Skipped != 0 {
		t.Fatalf("%d entries, %d skipped", len(r.Entries), r.Skipped)
	}
}

func TestTheAuditJournalIsNotTouched(t *testing.T) {
	// The store writes only inside its own directory: a file next to it, as the audit journal is, is never opened, renamed or removed.
	root := t.TempDir()
	journal := filepath.Join(root, "journal.log")
	_ = os.WriteFile(journal, []byte("audit line\n"), 0o600)
	dir := filepath.Join(root, "history")
	s, err := OpenAt(dir, func() time.Time { return t0 })
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Append(entry(t0, "exe_1", "running"))
	_, _ = s.Prune()
	b, _ := os.ReadFile(journal)
	if string(b) != "audit line\n" {
		t.Fatalf("%q", b)
	}
	if es := mustDir(t, root); len(es) != 2 {
		t.Fatalf("unexpected files beside the store: %v", es)
	}
}

func TestTheRecordSaysWhatTheCodeDoes(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-045-history-store.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	for _, w := range []string{
		fmt.Sprintf("less than %d days old", RetentionDays), "at most **2 MiB**", "at most **64 MiB**", "at most 80 characters", "1 KiB", "`0700`", "`0600`",
		"`<workspace.state_dir>/history/`", "never kept", "DQ-HIST-1", "claudeDenyList", "torn last line", "without following a symbolic link", "hard link", "more than two days ahead",
	} {
		if !strings.Contains(strings.ToLower(doc), strings.ToLower(w)) {
			t.Errorf("the record does not say %q", w)
		}
	}
	if DefaultMaxDayBytes != 2<<20 || DefaultMaxTotalBytes != 64<<20 || MaxTitleRunes != 80 || MaxLine != 1024 || RetentionDays != 90 {
		t.Error("a bound changed: the record and this test must change with it")
	}
	for _, s := range []string{"submitting", "running", "waiting_for_permission", "completed", "failed", "interrupted", "unknown"} {
		if !strings.Contains(doc, "`"+s+"`") {
			t.Errorf("the record lacks the state %s", s)
		}
	}
}

// FIX-2392 (review #2402 P2-1): a day file is the store's own file or nothing. A link, a file of another user, a hard link and a file of wider rights are not written through.
func TestADayFileThatIsALinkIsNeverWrittenThrough(t *testing.T) {
	s, dir := open(t)
	journal := filepath.Join(t.TempDir(), "audit.journal")
	if err := os.WriteFile(journal, []byte("JOURNAL\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	day := filepath.Join(dir, "2026-12-28.jsonl")
	if err := os.Symlink(journal, day); err != nil {
		t.Skip("no symlinks here")
	}
	if err := s.Append(entry(t0, "exe_1", "running")); !errors.Is(err, ErrNotPrivate) {
		t.Fatalf("a day file that is a link: %v, want ErrNotPrivate", err)
	}
	if b, _ := os.ReadFile(journal); string(b) != "JOURNAL\n" {
		t.Fatalf("the link's target was written: %q", b)
	}
	// a link to a file that is not there is not made into a file either
	missing := filepath.Join(t.TempDir(), "elsewhere")
	day2 := filepath.Join(dir, "2026-12-29.jsonl")
	if err := os.Symlink(missing, day2); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(entry(t0.Add(24*time.Hour), "exe_2", "running")); err == nil {
		t.Fatal("a dangling link was written through")
	}
	if _, err := os.Lstat(missing); err == nil {
		t.Fatal("the link's target was created")
	}
	// the refusal is a gap on record once the store can write again
	_ = os.Remove(day)
	if err := s.Append(entry(t0.Add(time.Second), "exe_3", "completed")); err != nil {
		t.Fatal(err)
	}
	r, _ := s.Read(t0.Add(-time.Hour), t0.Add(time.Hour), "")
	if len(r.Gaps) != 1 || r.Gaps[0].Why != "error" {
		t.Fatalf("gaps %+v", r.Gaps)
	}
}

func TestADayFileThatIsAHardLinkToAnotherFileIsNotWritten(t *testing.T) {
	s, dir := open(t)
	other := filepath.Join(t.TempDir(), "audit.journal")
	if err := os.WriteFile(other, []byte("JOURNAL\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(other, filepath.Join(dir, "2026-12-28.jsonl")); err != nil {
		t.Skip("no hard links here")
	}
	if err := s.Append(entry(t0, "exe_1", "running")); !errors.Is(err, ErrNotPrivate) {
		t.Fatalf("a hard link: %v", err)
	}
	if b, _ := os.ReadFile(other); string(b) != "JOURNAL\n" {
		t.Fatalf("the other name's file was written: %q", b)
	}
}

func TestADayFileOfWiderRightsIsNarrowedAndADirectoryOfThatNameIsRefused(t *testing.T) {
	s, dir := open(t)
	day := filepath.Join(dir, "2026-12-28.jsonl")
	if err := os.WriteFile(day, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(day, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(entry(t0, "exe_1", "running")); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(day); fi.Mode().Perm() != 0o600 {
		t.Fatalf("an existing day file keeps mode %v", fi.Mode().Perm())
	}
	if err := os.Mkdir(filepath.Join(dir, "2026-12-30.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(entry(t0.Add(48*time.Hour), "exe_2", "running")); err == nil {
		t.Fatal("a directory with the name of a day file was written")
	}
}

func TestALinkedDayFileIsNeitherReadNorCounted(t *testing.T) {
	s, dir := open(t)
	other := filepath.Join(t.TempDir(), "elsewhere.jsonl")
	body := `{"t":"2026-12-28T09:00:00Z","exec":"exe_x","session":"opencode:ses_x","state":"running"}` + "\n"
	if err := os.WriteFile(other, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(dir, "2026-12-28.jsonl")); err != nil {
		t.Skip("no symlinks here")
	}
	r, err := s.Read(t0.Add(-24*time.Hour), t0.Add(time.Hour), "")
	if err != nil || len(r.Entries) != 0 {
		t.Fatalf("a linked file was read: %v %+v", err, r.Entries)
	}
	n, err := s.total()
	if err != nil || n != 0 {
		t.Fatalf("a linked file counts for %d bytes (%v)", n, err)
	}
	// a link of an old day is removed as a link; its target stays
	old := filepath.Join(dir, t0.AddDate(0, 0, -100).Format("2006-01-02")+".jsonl")
	if err := os.Symlink(other, old); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Prune(); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(other); err != nil || string(b) != body {
		t.Fatalf("the target of an old link was touched: %v %q", err, b)
	}
	if _, err := os.Lstat(old); err == nil {
		t.Fatal("the old link was kept")
	}
}

// FIX-2392 (review #2402 P3-3): letters that draw nothing and the line separators.
func TestATitleWithInvisibleLettersAndLineSeparatorsIsCleaned(t *testing.T) {
	cases := map[string]string{
		"aㅤb":               "ab", // hangul filler
		"aᅟᅠb":              "ab",
		"aﾠb":               "ab",
		"a⠀b":               "ab", // braille blank
		"a឴឵b":              "ab",
		"first second":      "first", // a line separator ends the line like a newline
		"first second":      "first",
		"first\u0085second": "first",
		"ㅤㅤ":                "",
		" only later":       "only later",
		"plain ㅤ spaced":    "plain spaced",
	}
	for in, want := range cases {
		if got := CleanTitle(in); got != want {
			t.Errorf("CleanTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

// FIX-2392 (review #2402 P3-4): a day file named far in the future (a clock that was wrong once) is not kept for ever, and the dead stop channel is gone.
func TestADayFileFarInTheFutureIsPrunedAndTomorrowsIsKept(t *testing.T) {
	s, dir := open(t)
	for _, d := range []time.Time{t0.AddDate(0, 0, 1), t0.AddDate(0, 0, 40)} {
		if err := os.WriteFile(filepath.Join(dir, d.Format("2006-01-02")+".jsonl"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.Prune()
	if err != nil || n != 1 {
		t.Fatalf("pruned %d %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(dir, t0.AddDate(0, 0, 1).Format("2006-01-02")+".jsonl")); err != nil {
		t.Errorf("tomorrow's file went: %v", err)
	}
}
