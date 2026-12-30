package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/publish"
)

// PUB-3 part 2: what the console's project pages are told of publishing comes from the Bridge's own two files only.

func TestTheProjectPagesTellPublishingFromTheStoreAndTheRecordAndNothingWithoutThem(t *testing.T) {
	var none *projectPages
	if none.publishPage() != nil || none.projectPublish("api", "org/repo") != nil {
		t.Fatal("a nil source told something")
	}
	if (&projectPages{}).publishPage() != nil || (&projectPages{}).projectPublish("api", "org/repo") != nil {
		t.Fatal("a Bridge without the store told something")
	}
	dir := t.TempDir()
	reg := filepath.Join(dir, "reg")
	if err := os.Mkdir(reg, 0o700); err != nil {
		t.Fatal(err)
	}
	cred := filepath.Join(dir, "tok")
	sw := publish.NewSwitches(reg, cred, true)
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	sw.SetClock(func() time.Time { return now })
	p := &projectPages{sw: sw, registryDir: reg}
	pg := p.publishPage()
	if pg == nil || pg.OperatorOn || pg.TokenSet || !pg.SameUser || pg.Problem {
		t.Fatalf("fresh: %+v", pg)
	}
	if err := sw.SetToken("github_pat_"+strings.Repeat("B", 40), "2027-03-01", "op"); err != nil {
		t.Fatal(err)
	}
	if err := sw.SetOperator(true, publish.Statement{OneRepository: true, MainRuleset: true}, "op"); err != nil {
		t.Fatal(err)
	}
	pg = p.publishPage()
	if !pg.OperatorOn || !pg.SameUserStated || !pg.TokenSet || pg.TokenExpires != "2027-03-01" || pg.TokenExpired {
		t.Fatalf("set: %+v", pg)
	}
	if err := sw.SetProject("api", true, true, "op"); err != nil {
		t.Fatal(err)
	}
	seedPublished(t, reg, "api")
	pp := p.projectPublish("api", "org/repo")
	if pp == nil || !pp.On || !pp.PublicOK || pp.Problem || len(pp.Published) != 2 || pp.Published[0].Commit != c40[:12] || pp.Published[0].Agent != "a2" {
		t.Fatalf("project: %+v", pp)
	}
	// CONSOLE-FIT-5: the list's rows say which project has publishing on, for Settings
	p.reg = listRegStub{{Name: "api", Remote: "org/api", State: "cloned"}, {Name: "db", Remote: "org/db", State: "cloned"}}
	p.tpls = policyOf(t, 6144, 12288).templates
	if m, err := p.ProjectPages(context.Background()); err != nil || len(m.Rows) != 2 || !m.Rows[0].PublishOn || m.Rows[1].PublishOn {
		t.Errorf("PublishOn: %+v %v", m.Rows, err)
	}
	if (&projectPages{}).projectOn("api") {
		t.Error("a Bridge without the store says on")
	}
	// a damaged state file: Problem, never a guess
	if err := os.WriteFile(filepath.Join(reg, "publish_switches.json"), []byte("{x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if pg := p.publishPage(); pg == nil || !pg.Problem || pg.OperatorOn {
		t.Errorf("damaged page: %+v", pg)
	}
	if pp := p.projectPublish("api", "org/repo"); pp == nil || !pp.Problem || pp.On {
		t.Errorf("damaged project: %+v", pp)
	}
}
