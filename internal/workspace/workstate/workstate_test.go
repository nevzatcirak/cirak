package workstate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCleanMakesTheAgentsTextOneThatAPageMayShow(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"a.txt", "a.txt"},
		{"a\x1b[31m\u202ex\u2028y\n\tz", "a [31m x y z"},
		{"\xff\xfe", ""},
		{"  many   spaces ", "many spaces"},
		{strings.Repeat("é", 100), strings.Repeat("é", 80) + "…"},
		{"zero\u200bwidth", "zero width"},
	} {
		if got := Clean(c.in, 80); got != c.want {
			t.Errorf("Clean(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestParseStatusCountsEveryFileAndKeepsFiveCleanNames(t *testing.T) {
	var b strings.Builder
	for _, n := range []string{"a.go", "b.go", "c\u202e.go", "d.go", "e.go", "f.go", "g.go"} {
		b.WriteString(" M " + n + "\x00")
	}
	b.WriteString("?? new dir/x\x00")
	f := ParseStatus([]byte(b.String()), false)
	if !f.Known || f.Count != 8 || f.Many || len(f.Names) != MaxNames || f.Names[2] != "c .go" {
		t.Errorf("%+v", f)
	}
	if g := ParseStatus([]byte(""), false); !g.Known || g.Count != 0 {
		t.Errorf("clean tree: %+v", g)
	}
	// a cut answer is "many", and its half entry is not counted
	if g := ParseStatus([]byte(" M a\x00 M b\x00 M c"), true); g.Count != 2 || !g.Cut || g.Many {
		t.Errorf("cut answer: %+v", g)
	}
	// FIX-2809 P2-3: a count over the bound and an answer cut at the bound are two things
	var big strings.Builder
	for i := 0; i < MaxCount+3; i++ {
		big.WriteString(" M f\x00")
	}
	if g := ParseStatus([]byte(big.String()), false); g.Count != MaxCount || !g.Many || g.Cut {
		t.Errorf("a count over the bound: %+v", g)
	}
}

func TestParseCountAndTitles(t *testing.T) {
	if n, many, ok := ParseCount([]byte("12\n")); n != 12 || many || !ok {
		t.Error("12")
	}
	if n, many, ok := ParseCount([]byte("123456")); n != MaxCount || !many || !ok {
		t.Error("many")
	}
	for _, bad := range []string{"", "x", "-1", "1 2", "99999999999"} {
		if _, _, ok := ParseCount([]byte(bad)); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	got := ParseTitles([]byte("one\x00two\u202e\x00\xff\x00four\x00five\x00"))
	if len(got) != MaxTitles || got[1] != "two" || got[2] != "?" {
		t.Errorf("%q", got)
	}
}

func TestTheSentencesSayWhatIsKnownAndWhatIsNot(t *testing.T) {
	ok := Work{Repo: RepoOK, Branch: "feat/x", Head: strings.Repeat("a", 40), Files: Files{Known: true}, Commits: Commits{Known: true}}
	for _, c := range []struct {
		name, got, want string
	}{
		{"clean", ok.FilesSentence(), "Everything is committed."},
		{"none", Work{Repo: RepoNone}.FilesSentence(), "There is no repository here."},
		{"nested", Work{Repo: RepoNested}.CommitsSentence(), "Not known: the folder is not a repository of its own."},
		{"nogit", Work{Repo: RepoNoGit}.FilesSentence(), "Not known: this workspace has no git."},
		{"rebase", Work{Repo: RepoOK, Rebase: true}.FilesSentence(), "A rebase is in progress; the files are not counted."},
		{"nocommit", Work{Repo: RepoOK, NoCommit: true}.CommitsSentence(), "No commit yet."},
		{"detached", Work{Repo: RepoOK, Detached: true}.CommitsSentence(), "Not known: the work is not on a branch."},
		{"nobase", Work{Repo: RepoOK, NoBase: true}.CommitsSentence(), "Not known: where the work began cannot be found."},
		{"no commit since", ok.CommitsSentence(), "No commit since the work began."},
		{"branch", ok.BranchSentence(), "feat/x"},
		{"detached branch", Work{Repo: RepoOK, Detached: true}.BranchSentence(), "No branch: the work is on a commit of its own."},
		{"never", Work{Pub: PubNever}.GitHubSentence(), "Not on GitHub: this work was never published."},
		{"same", Work{Pub: PubSame}.GitHubSentence(), "Everything committed is on GitHub."},
		{"same with files", Work{Pub: PubSame, Files: Files{Known: true, Count: 1}}.GitHubSentence(), "The last commit is on GitHub; the files not committed are not."},
		{"ahead", Work{Pub: PubAhead, Ahead: 2}.GitHubSentence(), "2 commits came after what is on GitHub."},
		{"ahead one", Work{Pub: PubAhead, Ahead: 1}.GitHubSentence(), "1 commit came after what is on GitHub."},
		{"diverge", Work{Pub: PubDiverge}.GitHubSentence(), "What is on GitHub is not in this copy's history any more: the work was rewritten."},
		{"unknown", Work{}.GitHubSentence(), "Not known"},
	} {
		if c.got != c.want {
			t.Errorf("%s: %q, want %q", c.name, c.got, c.want)
		}
	}
	w := ok
	w.Files = Files{Known: true, Count: 7, Names: []string{"a", "b", "c", "d", "e"}}
	if got := w.FilesSentence(); got != "7 files are not committed: a, b, c, d, e and 2 more." {
		t.Error(got)
	}
	w.Files = Files{Known: true, Count: 1, Names: []string{"a"}}
	if got := w.FilesSentence(); got != "1 file is not committed: a." {
		t.Error(got)
	}
	w.Commits = Commits{Known: true, Count: 2, Titles: []string{"fix", "add"}}
	if got := w.CommitsSentence(); got != "2 commits since the work began: “fix”, “add”." {
		t.Error(got)
	}
	w.Files = Files{Known: true, Count: MaxCount, Many: true}
	if got := w.FilesSentence(); !strings.HasPrefix(got, "more than 9999 files are not committed") {
		t.Error(got)
	}
	// an answer cut at the bound does not know a number: it says "many", never "more than 9999"
	w.Files = Files{Known: true, Count: 40, Cut: true, Names: []string{"a", "b"}}
	if got := w.FilesSentence(); got != "many files are not committed: a, b and more." || strings.Contains(got, "9999") {
		t.Error(got)
	}
	w.Files = Files{Known: true, Cut: true}
	if got := w.FilesSentence(); got != "many files are not committed." {
		t.Error(got)
	}
	if got := Chat("portfolio", "Nightingale", Work{Repo: RepoOK, Files: Files{Known: true, Cut: true}}); got != "In portfolio, ask Nightingale to commit its changes." {
		t.Error(got)
	}
}

func TestChatAsksForTheNextThing(t *testing.T) {
	ok := Work{Repo: RepoOK, Files: Files{Known: true}, Commits: Commits{Known: true}}
	dirty := ok
	dirty.Files = Files{Known: true, Count: 2}
	unpub := ok
	unpub.Commits = Commits{Known: true, Count: 1}
	unpub.Pub = PubNever
	ahead := ok
	ahead.Pub, ahead.Ahead = PubAhead, 1
	rebase := dirty
	rebase.Rebase = true
	for _, c := range []struct {
		name string
		w    Work
		want string
	}{
		{"files first", dirty, "In portfolio, ask Nightingale to commit its changes."},
		{"never published", unpub, "In portfolio, ask Nightingale to publish Nightingale's branch."},
		{"ahead", ahead, "In portfolio, ask Nightingale to publish Nightingale's branch."},
		{"nothing to ask", ok, ""},
		{"never published but no commit", Work{Repo: RepoOK, Pub: PubNever, NoCommit: true, Files: Files{Known: true}}, ""},
		{"rebase", rebase, ""},
		{"no repository", Work{Repo: RepoNone}, ""},
	} {
		if got := Chat("portfolio", "Nightingale", c.w); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if Chat("", "Nightingale", dirty) != "" || Chat("portfolio", "\xff", dirty) != "" {
		t.Error("a name that is not text asks something")
	}
	if got := Chat("po\u202ertfolio", "Night\x1bingale", dirty); strings.ContainsAny(got, "\u202e\x1b") {
		t.Errorf("the sentence holds a control: %q", got)
	}
}

func TestTheRecordIsKeptPrivateAndReadBackOnlyInItsClosedShape(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	w := Work{Repo: RepoOK, Branch: "b\u202e", Head: strings.Repeat("a", 40), Files: Files{Known: true, Count: 2, Names: []string{"x\x1by"}}}
	if err := Save(dir, at, map[string]Work{"/work": w}); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dir, FileName)); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", st, err)
	}
	rec, err := Load(dir)
	if err != nil || !rec.At.Equal(at) || rec.Work["/work"].Branch != "b" || rec.Work["/work"].Files.Names[0] != "x y" {
		t.Fatalf("%+v %v", rec, err)
	}
	Forget(dir)
	if _, err := Load(dir); err == nil {
		t.Error("a forgotten record is read")
	}
	// FIX-2809 P3-3: the directory is synced after the rename, so a crash does not lose the name
	synced := ""
	old := syncDir
	syncDir = func(d string) error {
		if _, err := os.Stat(filepath.Join(d, FileName)); err != nil {
			t.Errorf("the directory was synced before the rename: %v", err)
		}
		synced = d
		return nil
	}
	if err := Save(dir, at, map[string]Work{"/work/a1": w}); err != nil || synced != dir {
		t.Errorf("synced %q: %v", synced, err)
	}
	syncDir = old
	if _, err := Load(dir); err != nil {
		t.Errorf("an agent folder: %v", err)
	}
	Forget(dir)
	put := func(body string, mode os.FileMode) {
		Forget(dir)
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(filepath.Join(dir, FileName), mode)
	}
	good := `{"v":1,"at":"2026-12-30T10:00:00Z","work":{"/work":{"repo":"ok","files":{"known":true,"count":0,"many":false},"commits":{"known":false,"count":0,"many":false}}}}`
	put(good, 0o600)
	if _, err := Load(dir); err != nil {
		t.Fatalf("the good record: %v", err)
	}
	for name, c := range map[string]struct {
		body string
		mode os.FileMode
	}{
		"group readable":             {good, 0o640},
		"unknown field":              {strings.Replace(good, `"repo":"ok"`, `"repo":"ok","x":1`, 1), 0o600},
		"version":                    {strings.Replace(good, `"v":1`, `"v":2`, 1), 0o600},
		"two documents":              {good + good, 0o600},
		"a folder that is not /work": {strings.Replace(good, `"/work"`, `"/etc"`, 1), 0o600},
		"a name that only begins":    {strings.Replace(good, `"/work"`, `"/workshop"`, 1), 0o600},
		"a folder two deep":          {strings.Replace(good, `"/work"`, `"/work/a/b"`, 1), 0o600},
		"a folder with a dot dot":    {strings.Replace(good, `"/work"`, `"/work/.."`, 1), 0o600},
		"an empty agent":             {strings.Replace(good, `"/work"`, `"/work/"`, 1), 0o600},
		"an agent with a space":      {strings.Replace(good, `"/work"`, `"/work/a b"`, 1), 0o600},
		"oversize":                   {good + strings.Repeat(" ", MaxBytes), 0o600},
		"not json":                   {"x", 0o600},
	} {
		put(c.body, c.mode)
		if _, err := Load(dir); err == nil {
			t.Errorf("%s is read", name)
		}
	}
	Forget(dir)
	if err := os.Symlink(filepath.Join(t.TempDir(), "x"), filepath.Join(dir, FileName)); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Error("a link is read")
	}
	// a Work with a word outside its set is made a known word, a count is held to its bound
	var raw Work
	_ = json.Unmarshal([]byte(`{"repo":"zzz","pub":"zzz","head":"nothex","files":{"count":-5},"commits":{"count":99999999},"ahead":-1}`), &raw)
	c := raw.Cleaned()
	if c.Repo != RepoNone || c.Pub != PubUnknown || c.Head != "" || c.Files.Count != 0 || c.Commits.Count != MaxCount || c.Ahead != 0 {
		t.Errorf("%+v", c)
	}
}
