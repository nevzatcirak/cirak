package publish

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// PUB-3 part 2: the card's list, "Forget this branch", and the readiness that `can_publish` tells.

func seedRecord(t *testing.T, reg, project string, entries map[string]entry) {
	t.Helper()
	if err := writeRecord(reg, project, record{V: 2, Entries: entries}); err != nil {
		t.Fatal(err)
	}
}

const (
	c1 = "1111111111111111111111111111111111111111"
	c2 = "2222222222222222222222222222222222222222"
	c3 = "3333333333333333333333333333333333333333"
)

func TestTheCardListsTheLastPublishesNewestFirstWithoutAPathOrAnUrl(t *testing.T) {
	reg := t.TempDir()
	_ = os.Chmod(reg, 0o700)
	seedRecord(t, reg, "proj", map[string]entry{
		"ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/a1": {Name: "main", Commit: c1, At: "2026-12-27T10:00:00Z"},
		"ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/a2": {Name: "main", Commit: c2, At: "2026-12-27T12:00:00Z"},
		"ws_bbbbbbbbbbbbbbbbbbbbbbbbbb/a1": {Name: "other", Pending: c3, At: "2026-12-27T11:00:00Z"},
	})
	got, err := ListPublished(reg, "proj", 0)
	if err != nil || len(got) != 3 {
		t.Fatalf("%v %+v", err, got)
	}
	want := []Published{{"main", "a2", c2[:12], "2026-12-27T12:00:00Z", false, "cirak/main/a2"}, {"other", "a1", c3[:12], "2026-12-27T11:00:00Z", true, "cirak/other/a1"}, {"main", "a1", c1[:12], "2026-12-27T10:00:00Z", false, "cirak/main/a1"}}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %+v, want %+v", i, got[i], want[i])
		}
	}
	if two, _ := ListPublished(reg, "proj", 2); len(two) != 2 || two[0] != want[0] {
		t.Errorf("max 2: %+v", two)
	}
	if none, err := ListPublished(reg, "other-project", 5); err != nil || len(none) != 0 {
		t.Errorf("no record: %v %+v", err, none)
	}
	if _, err := ListPublished(reg, "../proj", 5); err == nil {
		t.Error("a path accepted as a project")
	}
	_ = os.WriteFile(filepath.Join(reg, "proj", recordFile), []byte("not json"), 0o600)
	if _, err := ListPublished(reg, "proj", 5); err == nil {
		t.Error("a damaged record read as empty")
	}
	// the cap on what a card reads
	many := map[string]entry{}
	for i := 0; i < 40; i++ {
		many["ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/a"+strings.Repeat("b", i%10)+string(rune('a'+i%26))] = entry{Name: "main", Commit: c1, At: time.Unix(int64(1000+i), 0).UTC().Format(time.RFC3339)}
	}
	seedRecord(t, reg, "big", many)
	if l, _ := ListPublished(reg, "big", 1000); len(l) != MaxPublishedListed {
		t.Errorf("%d lines", len(l))
	}
}

func TestForgetRemovesOnlyThisBranchesStatementAndSaysWhenThereWasNone(t *testing.T) {
	reg := t.TempDir()
	_ = os.Chmod(reg, 0o700)
	seedRecord(t, reg, "proj", map[string]entry{
		"ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/a1": {Name: "main", Commit: c1, At: "2026-12-27T10:00:00Z"},
		"ws_cccccccccccccccccccccccccc/a1": {Name: "main", Commit: c2, At: "2026-12-27T09:00:00Z"}, // a former id of the same workspace name: the same branch on GitHub
		"ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/a2": {Name: "main", Commit: c2, At: "2026-12-27T12:00:00Z"},
		"ws_bbbbbbbbbbbbbbbbbbbbbbbbbb/a1": {Name: "other", Commit: c3, At: "2026-12-27T11:00:00Z"},
	})
	n, err := ForgetRecord(reg, "proj", "main", "a1")
	if err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
	left, _ := ListPublished(reg, "proj", 0)
	if len(left) != 2 || left[0].Agent != "a2" || left[1].Workspace != "other" {
		t.Errorf("left %+v", left)
	}
	if n, err := ForgetRecord(reg, "proj", "main", "a1"); err != nil || n != 0 {
		t.Errorf("again: %d %v", n, err)
	}
	if n, err := ForgetRecord(reg, "nothing", "main", "a1"); err != nil || n != 0 {
		t.Errorf("no record: %d %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(reg, "nothing")); err == nil {
		t.Error("a forget created a record directory")
	}
	for _, bad := range [][3]string{{"../x", "main", "a1"}, {"proj", "Main", "a1"}, {"proj", "main", "a/1"}, {"proj", "", "a1"}, {"proj", "main", ""}} {
		if _, err := ForgetRecord(reg, bad[0], bad[1], bad[2]); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestForgetAndAPublicationOfTheSameProjectDoNotRunTogether(t *testing.T) {
	reg := t.TempDir()
	_ = os.Chmod(reg, 0o700)
	lk := lockFor(reg, "proj")
	lk.Lock()
	if _, err := ForgetRecord(reg, "proj", "main", "a1"); err != ErrBusy {
		t.Errorf("a publication holds the project: %v", err)
	}
	p := New(func() Config { return Config{RegistryDir: reg} }, nil, nil, nil)
	if _, e := p.Forget("proj", "main", "a1"); word(e) != WordBusy {
		t.Errorf("%q", word(e))
	}
	lk.Unlock()
	if n, e := p.Forget("proj", "main", "a1"); e != nil || n != 0 {
		t.Errorf("%d %v", n, e)
	}
	if _, e := p.Forget("../x", "main", "a1"); word(e) != WordNotFound {
		t.Errorf("%q", word(e))
	}
	_ = os.MkdirAll(filepath.Join(reg, "dmg"), 0o700)
	_ = os.WriteFile(filepath.Join(reg, "dmg", recordFile), []byte("not json"), 0o600)
	if _, e := p.Forget("dmg", "main", "a1"); word(e) != WordRecordDamaged {
		t.Errorf("%q", word(e))
	}
}

// What "Forget this branch" means, said by the code: the branch on GitHub stays and is no longer the Bridge's, so the next publication under that name is refused until a person deletes it.
func TestAForgottenBranchStaysOnGitHubAndIsRefusedAsATakenName(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	tip := git(t, r.agent, "rev-parse", "HEAD")
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	n, e := r.pub.Forget("proj", "main", "a1")
	if e != nil || n != 1 {
		t.Fatalf("%d %v", n, e)
	}
	if got := r.remoteRef("refs/heads/feat/cirak-main"); got != tip {
		t.Errorf("the branch on GitHub was touched: %q", got)
	}
	commit(t, r.agent, "f2.txt", "2\n")
	if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordNameTaken {
		t.Errorf("after a forget: %q", word(err))
	}
	if got := r.remoteRef("refs/heads/feat/cirak-main"); got != tip {
		t.Errorf("the refused publication moved the branch: %q", got)
	}
}

func TestReadyAndAPublicationAgreeOnEveryRefusalThatIsThePersons(t *testing.T) {
	type tcase struct {
		name string
		set  func(r *rig, sw *Switches)
		want string
	}
	cases := []tcase{
		{"all on", func(r *rig, sw *Switches) {
			_ = sw.SetOperator(true, Statement{}, "op")
			_ = sw.SetProject("proj", true, true, "op")
		}, ""},
		{"the key off", func(r *rig, sw *Switches) { r.cfg.Enabled = false }, WordOff},
		{"no operator switch", func(r *rig, sw *Switches) { _ = sw.SetProject("proj", true, true, "op") }, WordOff},
		{"no project switch", func(r *rig, sw *Switches) { _ = sw.SetOperator(true, Statement{}, "op") }, WordProjectOff},
		{"public, no yes", func(r *rig, sw *Switches) {
			_ = sw.SetOperator(true, Statement{}, "op")
			_ = sw.SetProject("proj", true, false, "op")
		}, WordPublicRepo},
		{"same user, not accepted", func(r *rig, sw *Switches) {
			_ = sw.SetOperator(true, Statement{}, "op")
			_ = sw.SetProject("proj", true, true, "op")
			r.cfg.SameUserHarness = true
		}, WordCredentialExposed},
		{"no credential file", func(r *rig, sw *Switches) {
			_ = sw.SetOperator(true, Statement{}, "op")
			_ = sw.SetProject("proj", true, true, "op")
			_ = os.Remove(r.cfg.CredentialFile)
		}, WordNoCredential},
	}
	for _, c := range cases {
		r := newRig(t)
		commit(t, r.agent, "f1.txt", "1\n")
		sw := NewSwitches(r.reg, r.cfg.CredentialFile, false)
		r.cfg.Switches = sw
		c.set(r, sw)
		ready := word(r.pub.Ready(context.Background(), r.req()))
		_, err := r.pub.Publish(context.Background(), r.req())
		if ready != c.want || word(err) != c.want {
			t.Errorf("%s: Ready %q, Publish %q, want %q", c.name, ready, word(err), c.want)
		}
	}
	_ = projects.Remote{}
}
