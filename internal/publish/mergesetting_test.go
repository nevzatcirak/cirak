package publish

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// MRG-2 (ADR-022 A4 section 2): the merge setting of a project, in the console's switch. Off until a person sets it; bound to the repository and the token it was made with.

func mergeRig(t *testing.T) *Switches {
	t.Helper()
	s, _, _ := newSwitches(t, false)
	if err := s.SetOperator(true, Statement{}, "op"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetToken(fgTok, "2027-01-20", "op"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProject("shyntr", true, false, "op"); err != nil {
		t.Fatal(err)
	}
	return s
}

func level(t *testing.T, s *Switches, remote string) (string, string) {
	t.Helper()
	l, m, err := s.MergeSetting("shyntr", remote)
	if err != nil {
		t.Fatal(err)
	}
	return l, m
}

func TestMergingIsOffUntilAPersonSetsItAndAskIsTheOnlyLevelOffered(t *testing.T) {
	s := mergeRig(t)
	if l, _ := level(t, s, "org/repo"); l != "" {
		t.Fatalf("the default is %q", l)
	}
	if got := reason(s.SetMerge("shyntr", "allow", "squash", "org/repo", "op")); got != ReasonAllowLater {
		t.Errorf("allow: %q", got)
	}
	for name, c := range map[string][3]string{"a level of nobody's": {"always", "squash", "org/repo"}, "a method of nobody's": {"ask", "fast-forward", "org/repo"}} {
		if got := reason(s.SetMerge("shyntr", c[0], c[1], c[2], "op")); got != ReasonBadMerge {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := reason(s.SetMerge("shyntr", "ask", "squash", "", "op")); got != ReasonNoRemote {
		t.Errorf("no remote: %q", got)
	}
	if got := reason(s.SetMerge("Bad Name", "ask", "squash", "org/repo", "op")); got != ReasonUnknownPrj {
		t.Errorf("bad name: %q", got)
	}
	if l, _ := level(t, s, "org/repo"); l != "" {
		t.Fatalf("a refused setting changed the level: %q", l)
	}
	if err := s.SetMerge("shyntr", "ask", "", "org/repo", "op"); err != nil {
		t.Fatal(err)
	}
	if l, m := level(t, s, "org/repo"); l != "ask" || m != "squash" {
		t.Errorf("%q %q", l, m)
	}
	if err := s.SetMerge("shyntr", "ask", "rebase", "org/repo", "op"); err != nil {
		t.Fatal(err)
	}
	if _, m := level(t, s, "org/repo"); m != "rebase" {
		t.Errorf("the method %q", m)
	}
	if err := s.SetMerge("shyntr", "off", "", "", "op"); err != nil {
		t.Fatal(err)
	}
	if l, _ := level(t, s, "org/repo"); l != "" {
		t.Errorf("off: %q", l)
	}
}

func TestMergingCannotBeSetWherePublishingIsOff(t *testing.T) {
	s := mergeRig(t)
	if got := reason(s.SetMerge("other", "ask", "squash", "org/repo", "op")); got != ReasonProjectOff {
		t.Errorf("%q", got)
	}
}

func TestTheSettingIsDroppedWhenPublishingIsSwitchedOffTheRemoteChangesOrTheTokenIsSetAgain(t *testing.T) {
	set := func(s *Switches) {
		t.Helper()
		if err := s.SetMerge("shyntr", "ask", "squash", "org/repo", "op"); err != nil {
			t.Fatal(err)
		}
		if l, _ := level(t, s, "org/repo"); l != "ask" {
			t.Fatal("not set")
		}
	}
	s := mergeRig(t)
	set(s)
	if l, _ := level(t, s, "org/other"); l != "" {
		t.Errorf("another remote: %q", l)
	}
	if err := s.SetProject("shyntr", true, true, "op"); err != nil { // a person edits the public yes: merging stays
		t.Fatal(err)
	}
	if l, _ := level(t, s, "org/repo"); l != "ask" {
		t.Errorf("an edit of the publishing switch dropped the merge setting")
	}
	if err := s.SetProject("shyntr", false, false, "op"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProject("shyntr", true, false, "op"); err != nil {
		t.Fatal(err)
	}
	if l, _ := level(t, s, "org/repo"); l != "" {
		t.Errorf("publishing was off and on again: %q", l)
	}
	set(s)
	s.SetClock(func() time.Time { return time.Date(2026, 12, 27, 12, 0, 1, 0, time.UTC) }) // a token set again is another moment
	if err := s.SetToken(fgTok, "2027-01-21", "op"); err != nil {
		t.Fatal(err)
	}
	if l, _ := level(t, s, "org/repo"); l != "" {
		t.Errorf("the token was set again: %q", l)
	}
	set(s)
	if err := s.ClearToken("op"); err != nil {
		t.Fatal(err)
	}
	if l, _ := level(t, s, "org/repo"); l != "" {
		t.Errorf("the token was cleared: %q", l)
	}
	set2 := mergeRig(t)
	set(set2)
	if err := set2.SetOperator(false, Statement{}, "op"); err != nil {
		t.Fatal(err)
	}
	if l, _ := level(t, set2, "org/repo"); l != "" {
		t.Errorf("the operator's key is off: %q", l)
	}
}

func TestAnUnreadableSwitchesFileMeansMergingIsOff(t *testing.T) {
	s := mergeRig(t)
	if err := s.SetMerge("shyntr", "ask", "squash", "org/repo", "op"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.dir, switchesFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if l, _, err := s.MergeSetting("shyntr", "org/repo"); err == nil || l != "" {
		t.Errorf("%q %v", l, err)
	}
}
