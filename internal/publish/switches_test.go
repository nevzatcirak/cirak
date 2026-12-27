package publish

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// PUB-3 (ADR-022 A3 section 14): the console's two switches and the write-only token form's store.

const fgTok = "github_pat_11AAAAAAA0abcdefghijklmnopqrstuvwxyzABCDEF"

func newSwitches(t *testing.T, sameUser bool) (*Switches, string, string) {
	t.Helper()
	dir := t.TempDir()
	_ = os.Chmod(dir, 0o700)
	cred := filepath.Join(dir, "cred")
	s := NewSwitches(dir, cred, sameUser)
	s.SetClock(func() time.Time { return time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC) })
	return s, dir, cred
}

func reason(err error) string {
	var r *Refusal
	if errors.As(err, &r) {
		return r.Reason
	}
	if err != nil {
		return "other:" + err.Error()
	}
	return ""
}

func TestBothSwitchesAreOffUntilAPersonTurnsThemOnAndAPublicationReadsBoth(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	sw := NewSwitches(r.reg, r.cfg.CredentialFile, false)
	r.cfg.Switches = sw
	pub := func() string { _, err := r.pub.Publish(context.Background(), r.req()); return word(err) }
	if w := pub(); w != WordOff {
		t.Fatalf("nothing switched: %q", w)
	}
	if err := sw.SetProject("proj", true, true, "op"); err != nil {
		t.Fatal(err)
	}
	if w := pub(); w != WordOff {
		t.Fatalf("only the project's switch: %q", w)
	}
	if err := sw.SetOperator(true, Statement{}, "op"); err != nil {
		t.Fatal(err)
	}
	if err := sw.SetProject("proj", false, false, "op"); err != nil {
		t.Fatal(err)
	}
	if w := pub(); w != WordProjectOff {
		t.Fatalf("only the operator's switch: %q", w)
	}
	if len(r.g.specs) != 0 {
		t.Errorf("git ran for a refused publication: %v", r.g.specs[0].Argv)
	}
	if err := sw.SetProject("proj", true, true, "op"); err != nil {
		t.Fatal(err)
	}
	if w := pub(); w != "" {
		t.Fatalf("both on: %q", w)
	}
	if err := sw.SetOperator(false, Statement{}, "op"); err != nil {
		t.Fatal(err)
	}
	commit(t, r.agent, "f2.txt", "2\n")
	if w := pub(); w != WordOff {
		t.Fatalf("the operator's switch off again: %q", w)
	}
}

func TestAPublicOrUnreadableRepositoryNeedsTheProjectsOwnYes(t *testing.T) {
	for _, c := range []struct {
		name     string
		vis      VisibilityFunc
		publicOK bool
		want     string
	}{
		{"no client, no yes", nil, false, WordPublicRepo},
		{"no client, a yes", nil, true, ""},
		{"public, no yes", func(context.Context, projects.Remote) Visibility { return VisibilityPublic }, false, WordPublicRepo},
		{"unknown, no yes", func(context.Context, projects.Remote) Visibility { return VisibilityUnknown }, false, WordPublicRepo},
		{"private, no yes", func(context.Context, projects.Remote) Visibility { return VisibilityPrivate }, false, ""},
		{"public, a yes", func(context.Context, projects.Remote) Visibility { return VisibilityPublic }, true, ""},
	} {
		r := newRig(t)
		commit(t, r.agent, "f1.txt", "1\n")
		sw := NewSwitches(r.reg, r.cfg.CredentialFile, false)
		_ = sw.SetOperator(true, Statement{}, "op")
		_ = sw.SetProject("proj", true, c.publicOK, "op")
		r.cfg.Switches, r.cfg.Visibility = sw, c.vis
		if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != c.want {
			t.Errorf("%s: %q, want %q", c.name, word(err), c.want)
		}
		if c.want != "" && len(r.g.specs) != 0 {
			t.Errorf("%s: git ran", c.name)
		}
	}
}

func TestASwitchesFileThatCannotBeReadIsOffEverywhere(t *testing.T) {
	for _, body := range []string{"not json", `{"v":2}`, `{"v":1,"operator":{"on":true},"x":1}`, `{"v":1,"projects":{"BAD NAME":{"on":true}}}`, `{"v":1} {"v":1}`} {
		r := newRig(t)
		commit(t, r.agent, "f1.txt", "1\n")
		_ = os.WriteFile(filepath.Join(r.reg, switchesFile), []byte(body), 0o600)
		r.cfg.Switches = NewSwitches(r.reg, r.cfg.CredentialFile, false)
		if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordOff {
			t.Errorf("%q: %q", body, word(err))
		}
		if reason(r.cfg.Switches.(*Switches).SetOperator(true, Statement{}, "op")) != ReasonStore {
			t.Errorf("%q: a damaged file was written over", body)
		}
	}
}

func TestSwitchingOnWhereAHarnessSharesTheUserNeedsBothStatements(t *testing.T) {
	s, _, _ := newSwitches(t, true)
	for _, st := range []Statement{{}, {OneRepository: true}, {MainRuleset: true}} {
		if r := reason(s.SetOperator(true, st, "op")); r != ReasonStatement {
			t.Errorf("%+v: %q", st, r)
		}
	}
	if v, _ := s.View("p"); v.OperatorOn {
		t.Fatal("a refused switch turned on")
	}
	if err := s.SetOperator(true, Statement{OneRepository: true, MainRuleset: true}, "op"); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Status(); !st.OperatorOn || !st.SameUserStated {
		t.Errorf("%+v", st)
	}
	if err := s.SetOperator(false, Statement{}, "op"); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Status(); st.OperatorOn || st.SameUserStated {
		t.Errorf("switching off keeps the statement: %+v", st)
	}
	// a statement made with the switch OFF is not recorded either (the console's decoder refuses it; the store does not trust the decoder)
	if err := s.SetOperator(false, Statement{OneRepository: true, MainRuleset: true}, "op"); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Status(); st.OperatorOn || st.SameUserStated {
		t.Errorf("a statement recorded with the switch off: %+v", st)
	}
	// where no harness shares the user, nothing is asked and nothing is recorded as stated
	s2, _, _ := newSwitches(t, false)
	if err := s2.SetOperator(true, Statement{}, "op"); err != nil {
		t.Fatal(err)
	}
	if st, _ := s2.Status(); !st.OperatorOn || st.SameUserStated {
		t.Errorf("%+v", st)
	}
}

func TestTheTokenIsStoredOnlyInTheCredentialFileAndOnlyAFineGrainedOneWithAnExpiry(t *testing.T) {
	s, dir, cred := newSwitches(t, false)
	for _, c := range []struct{ tok, exp, want string }{
		{"ghp_" + strings.Repeat("a", 36), "2027-01-01", ReasonClassic},
		{"gho_" + strings.Repeat("a", 36), "2027-01-01", ReasonClassic},
		{"github_pat_short", "2027-01-01", ReasonBadToken},
		{fgTok + " x", "2027-01-01", ReasonBadToken},
		{fgTok + "\n", "2027-01-01", ReasonBadToken},
		{"", "2027-01-01", ReasonBadToken},
		{fgTok, "", ReasonBadExpiry},
		{fgTok, "2026-12-27", ReasonBadExpiry},
		{fgTok, "2026-12-26", ReasonBadExpiry},
		{fgTok, "2028-12-27", ReasonBadExpiry},
		{fgTok, "2027-02-30", ReasonBadExpiry},
	} {
		err := s.SetToken(c.tok, c.exp, "op")
		if reason(err) != c.want {
			t.Errorf("%q %q: %q, want %q", c.tok, c.exp, reason(err), c.want)
		}
		if err != nil && strings.Contains(err.Error(), "github_pat") {
			t.Errorf("the error holds the value: %v", err)
		}
	}
	if _, err := os.Lstat(cred); err == nil {
		t.Fatal("a refused token was stored")
	}
	if err := s.SetToken(fgTok, "2027-01-15", "op"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(cred)
	fi, _ := os.Lstat(cred)
	if string(b) != fgTok+"\n" || fi.Mode().Perm() != 0o600 || !fi.Mode().IsRegular() {
		t.Errorf("the credential file: %q %v", b, fi.Mode())
	}
	// the value is nowhere else under the registry directory
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() == "cred" {
			continue
		}
		if b, _ := os.ReadFile(filepath.Join(dir, e.Name())); strings.Contains(string(b), "github_pat") {
			t.Errorf("%s holds the token", e.Name())
		}
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("a temporary file was left: %s", e.Name())
		}
	}
	st, _ := s.Status()
	if !st.TokenSet || st.TokenExpires != "2027-01-15" || st.TokenExpired {
		t.Errorf("%+v", st)
	}
	// a replacement goes through and is again 0600
	other := "github_pat_22BBBBBBB0abcdefghijklmnopqrstuvwxyzABCDEF"
	if err := s.SetToken(other, "2027-03-01", "op"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(cred); string(b) != other+"\n" {
		t.Errorf("not replaced: %q", b)
	}
	if err := s.ClearToken("op"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(cred); err == nil {
		t.Error("the file stayed after a clear")
	}
	if st, _ := s.Status(); st.TokenSet || st.TokenExpires != "" {
		t.Errorf("%+v", st)
	}
}

func TestTheTokenIsNeverWrittenThroughALinkOrOverANonRegularFile(t *testing.T) {
	s, dir, cred := newSwitches(t, false)
	target := filepath.Join(dir, "elsewhere")
	_ = os.WriteFile(target, []byte("keep"), 0o600)
	if err := os.Symlink(target, cred); err != nil {
		t.Fatal(err)
	}
	if r := reason(s.SetToken(fgTok, "2027-01-15", "op")); r != ReasonStore {
		t.Errorf("a link: %q", r)
	}
	if b, _ := os.ReadFile(target); string(b) != "keep" {
		t.Errorf("written through the link: %q", b)
	}
	if r := reason(s.ClearToken("op")); r != ReasonStore {
		t.Errorf("clear over a link: %q", r)
	}
	if _, err := os.Lstat(target); err != nil {
		t.Error("the link's target was removed")
	}
	_ = os.Remove(cred)
	_ = os.Mkdir(cred, 0o700)
	if r := reason(s.SetToken(fgTok, "2027-01-15", "op")); r != ReasonStore {
		t.Errorf("a directory: %q", r)
	}
}

func TestAStoreWithoutACredentialFileHasNowhereToPutAToken(t *testing.T) {
	s := NewSwitches(t.TempDir(), "", false)
	if reason(s.SetToken(fgTok, "2027-01-15", "op")) != ReasonNoStore || reason(s.ClearToken("op")) != ReasonNoStore {
		t.Error("no refusal")
	}
}

func TestAnExpiredTokenIsSaidSoAndNeverBlocksWhatTheBridgeDoes(t *testing.T) {
	s, _, _ := newSwitches(t, false)
	if err := s.SetToken(fgTok, "2027-01-15", "op"); err != nil {
		t.Fatal(err)
	}
	s.SetClock(func() time.Time { return time.Date(2027, 1, 15, 23, 0, 0, 0, time.UTC) })
	if st, _ := s.Status(); st.TokenExpired {
		t.Error("expired on its last day")
	}
	s.SetClock(func() time.Time { return time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC) })
	if st, _ := s.Status(); !st.TokenExpired || !st.TokenSet {
		t.Errorf("%+v", st)
	}
}

func TestParseExpiry(t *testing.T) {
	now := time.Date(2026, 12, 27, 23, 59, 0, 0, time.UTC)
	for _, c := range []struct {
		in string
		ok bool
	}{{"2026-12-28", true}, {"2027-12-28", true}, {"2027-12-29", false}, {"2026-12-27", false}, {"2026-12-28 ", false}, {"28-12-2026", false}, {"2026-13-01", false}, {"", false}} {
		if _, ok := ParseExpiry(c.in, now); ok != c.ok {
			t.Errorf("%q: %v", c.in, ok)
		}
	}
}

func TestAProjectSwitchTakesOnlyAValidName(t *testing.T) {
	s, _, _ := newSwitches(t, false)
	for _, n := range []string{"", "..", "a/b", "A", "x y"} {
		if r := reason(s.SetProject(n, true, false, "op")); r != ReasonUnknownPrj {
			t.Errorf("%q: %q", n, r)
		}
	}
	if err := s.SetProject("shyntr", true, true, "op"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.View("shyntr"); !v.ProjectOn || !v.PublicOK {
		t.Errorf("%+v", v)
	}
	// switching off drops the project's public yes: a later switch on must say it again
	if err := s.SetProject("shyntr", false, true, "op"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProject("shyntr", true, false, "op"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.View("shyntr"); v.PublicOK {
		t.Errorf("a stale yes: %+v", v)
	}
}

func TestTheNewWordsHaveSentencesAndTheSwitchFileIs0600(t *testing.T) {
	if s := (&Error{Word: WordPublicRepo}).Sentence(); s == "" || s == WordPublicRepo {
		t.Error("no sentence")
	}
	s, dir, _ := newSwitches(t, false)
	_ = s.SetProject("shyntr", true, false, "op")
	if fi, err := os.Stat(filepath.Join(dir, switchesFile)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", fi, err)
	}
}

// A public yes belongs to a switch that is on: said while switching off (or sent by a careless caller), it is not kept, so the next switch-on must say it again.
func TestAPublicYesSaidWhileSwitchingOffIsNotKept(t *testing.T) {
	dir := t.TempDir()
	sw := NewSwitches(dir, filepath.Join(dir, "tok"), false)
	if err := sw.SetProject("api", false, true, "op"); err != nil {
		t.Fatal(err)
	}
	if v, err := sw.View("api"); err != nil || v.PublicOK || v.ProjectOn {
		t.Fatalf("off with a yes: %+v %v", v, err)
	}
	if err := sw.SetProject("api", true, false, "op"); err != nil {
		t.Fatal(err)
	}
	if v, _ := sw.View("api"); v.PublicOK {
		t.Fatalf("a yes that was never said on: %+v", v)
	}
}

// MERGE-2173: PUB-2 reads a token of at most 300 bytes from the helper, so the form saves up to 300 bytes in all and no more: a value PUB-2 would refuse is never stored.
func TestTheFormSavesATokenOfUpToThreeHundredBytesAndNoMore(t *testing.T) {
	dir := t.TempDir()
	sw := NewSwitches(dir, filepath.Join(dir, "tok"), false)
	exp := time.Now().AddDate(0, 3, 0).Format("2006-01-02")
	long := func(n int) string { return "github_pat_" + strings.Repeat("A", n-len("github_pat_")) }
	if err := sw.SetToken(long(300), exp, "op"); err != nil {
		t.Errorf("a token of 300 bytes: %v", err)
	}
	err := sw.SetToken(long(301), exp, "op")
	var rf *Refusal
	if !errors.As(err, &rf) || rf.Reason != ReasonBadToken {
		t.Errorf("a token of 301 bytes: %v, want bad_token", err)
	}
	if err := sw.SetToken("ghp_"+strings.Repeat("A", 296), exp, "op"); err == nil || !strings.Contains(err.Error(), "classic") && !errors.As(err, &rf) {
		t.Errorf("a classic token of 300 bytes: %v", err)
	}
}

// FIX-W25 place 1: an empty file (the operator's placeholder) and a removed one are "no token" on the card, and the form writes the file where none is.
func TestAnEmptyOrRemovedTokenFileIsNoTokenAndTheFormWritesItAfresh(t *testing.T) {
	dir := t.TempDir()
	cred := filepath.Join(dir, "tok")
	sw := NewSwitches(dir, cred, false)
	exp := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	if err := os.WriteFile(cred, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if st, err := sw.Status(); err != nil || st.TokenSet {
		t.Errorf("an empty file is a token: %+v %v", st, err)
	}
	if err := sw.SetToken("github_pat_"+strings.Repeat("A", 30), exp, "op"); err != nil {
		t.Fatal(err)
	}
	if st, _ := sw.Status(); !st.TokenSet {
		t.Error("the token just saved is not set")
	}
	if err := sw.ClearToken("op"); err != nil {
		t.Fatal(err)
	}
	if st, _ := sw.Status(); st.TokenSet {
		t.Error("the token just removed is set")
	}
	if err := sw.SetToken("github_pat_"+strings.Repeat("B", 30), exp, "op"); err != nil {
		t.Errorf("the form cannot write the file afresh after a removal: %v", err)
	}
	if fi, err := os.Lstat(cred); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the file: %v %v", fi, err)
	}
}

// FIX-W25 place 1: a token file the Bridge will not use (others can read it) is "set" but unusable on the card, and saving the token again repairs it.
func TestATokenFileTheBridgeWillNotUseIsToldAndTheFormRepairsIt(t *testing.T) {
	dir := t.TempDir()
	cred := filepath.Join(dir, "tok")
	sw := NewSwitches(dir, cred, false)
	if err := os.WriteFile(cred, []byte("github_pat_"+strings.Repeat("A", 30)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st, _ := sw.Status(); !st.TokenSet || st.TokenUnusable {
		t.Errorf("a good file: %+v", st)
	}
	if err := os.Chmod(cred, 0o644); err != nil {
		t.Fatal(err)
	}
	if st, _ := sw.Status(); !st.TokenSet || !st.TokenUnusable {
		t.Errorf("a file others can read: %+v", st)
	}
	if err := sw.SetToken("github_pat_"+strings.Repeat("B", 30), time.Now().AddDate(0, 1, 0).Format("2006-01-02"), "op"); err != nil {
		t.Fatal(err)
	}
	if st, _ := sw.Status(); st.TokenUnusable {
		t.Errorf("the form did not repair it: %+v", st)
	}
}

// FIX-2203: what the card is told for each present file: an empty 0644 file and a link are unusable, a link or a directory also "not a plain file".
func TestTheCardIsToldWhatIsWhereTheTokenFileBelongs(t *testing.T) {
	for _, c := range []struct {
		name                 string
		make                 func(p string) error
		set, unusable, plain bool // plain: reported as not a plain file
	}{
		{"absent", func(string) error { return nil }, false, false, false},
		{"empty 0600", func(p string) error { return os.WriteFile(p, nil, 0o600) }, false, false, false},
		{"empty 0644", func(p string) error { return os.WriteFile(p, nil, 0o644) }, false, true, false},
		{"a link", func(p string) error { return os.Symlink(os.Args[0], p) }, false, true, true},
		{"a directory", func(p string) error { return os.Mkdir(p, 0o700) }, false, true, true},
	} {
		dir := t.TempDir()
		cred := filepath.Join(dir, "tok")
		if err := c.make(cred); err != nil {
			t.Fatal(err)
		}
		st, err := NewSwitches(dir, cred, false).Status()
		if err != nil || st.TokenSet != c.set || st.TokenUnusable != c.unusable || st.TokenNotRegular != c.plain {
			t.Errorf("%s: %+v %v", c.name, st, err)
		}
	}
}
