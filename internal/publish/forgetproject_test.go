package publish

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// PROJECT-REMOVE: what publishing keeps of a project goes with the project, and only that.

func TestForgetProjectDropsTheSwitchAndTheThreeFilesAndOnlyThose(t *testing.T) {
	s, dir, _ := newSwitches(t, false)
	if err := s.SetProject("shyntr", true, true, "ada"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProject("other", true, false, "ada"); err != nil {
		t.Fatal(err)
	}
	pd := filepath.Join(dir, "shyntr")
	od := filepath.Join(dir, "other")
	for _, d := range []string{pd, od} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{recordFile, ledgerFile, asksFile} {
			if err := os.WriteFile(filepath.Join(d, f), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(pd, "foreign.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetProject("shyntr"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{recordFile, ledgerFile, asksFile} {
		if _, err := os.Lstat(filepath.Join(pd, f)); !os.IsNotExist(err) {
			t.Errorf("%s stays", f)
		}
		if _, err := os.Lstat(filepath.Join(od, f)); err != nil {
			t.Errorf("another project's %s went", f)
		}
	}
	if _, err := os.Lstat(filepath.Join(pd, "foreign.txt")); err != nil {
		t.Error("a file the Bridge does not know went")
	}
	if v, _ := s.View("other"); !v.ProjectOn {
		t.Error("another project's switch went")
	}
	if v, _ := s.View("shyntr"); v.ProjectOn || v.PublicOK {
		t.Errorf("its switch stays: %+v", v)
	}
	if err := os.Remove(filepath.Join(pd, "foreign.txt")); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetProject("shyntr"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(pd); !os.IsNotExist(err) {
		t.Error("an empty folder stays")
	}
	if err := s.ForgetProject("shyntr"); err != nil {
		t.Errorf("twice: %v", err)
	}
}

func TestForgetProjectNeverTouchesTheKeyTheOperatorsSwitchOrAFileOfThatName(t *testing.T) {
	s, dir, cred := newSwitches(t, false)
	if err := s.SetToken(fgTok, "2027-06-01", "ada"); err != nil {
		t.Fatal(err)
	}
	// a project named like a file of the registry directory
	if err := os.WriteFile(filepath.Join(dir, "projects.json"), []byte("PROJECTS"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetProject("projects.json"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "projects.json")); err != nil || string(b) != "PROJECTS" {
		t.Errorf("a file named like the project was touched: %q %v", b, err)
	}
	if _, err := os.Stat(cred); err != nil {
		t.Error("the key went")
	}
	if st, _ := s.Status(); !st.TokenSet {
		t.Error("the token's record went")
	}
	// a link where the project's folder would be: never followed
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, recordFile), []byte("KEEP"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetProject("linked"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(other, recordFile)); err != nil || string(b) != "KEEP" {
		t.Errorf("a link was followed: %q %v", b, err)
	}
	var ref *Refusal
	if err := s.ForgetProject("../x"); !errors.As(err, &ref) {
		t.Errorf("a bad name: %v", err)
	}
}

// D230 (4): the publishing records go with the project, the History keeps its lines. The History is another store (harness.claude.history_dir, ADR-045), never inside the project's own folder of the
// registry; and even a file of that kind next to it, or in it, is not one of the three files this removes.
func TestForgettingAProjectLeavesTheHistoryAndEveryOtherFileAlone(t *testing.T) {
	s, dir, _ := newSwitches(t, false)
	pd := filepath.Join(dir, "shyntr")
	if err := os.Mkdir(pd, 0o700); err != nil {
		t.Fatal(err)
	}
	hist := t.TempDir() // the History store of the Bridge: another directory altogether
	keep := map[string]string{
		filepath.Join(hist, "shyntr.jsonl"):         `{"project":"shyntr","line":1}`,
		filepath.Join(hist, "index"):                "idx",
		filepath.Join(dir, "history.jsonl"):         "H",
		filepath.Join(pd, "history.jsonl"):          "H2",
		filepath.Join(pd, "audit.log"):              "A",
		filepath.Join(dir, "shyntr.published.json"): "near-miss name",
	}
	for p, c := range keep {
		if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{recordFile, ledgerFile, asksFile} {
		if err := os.WriteFile(filepath.Join(pd, f), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.ForgetProject("shyntr"); err != nil {
		t.Fatal(err)
	}
	for p, c := range keep {
		if b, err := os.ReadFile(p); err != nil || string(b) != c {
			t.Errorf("%s: %q %v", p, b, err)
		}
	}
	for _, f := range []string{recordFile, ledgerFile, asksFile} {
		if _, err := os.Lstat(filepath.Join(pd, f)); !os.IsNotExist(err) {
			t.Errorf("%s stays", f)
		}
	}
}
