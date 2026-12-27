package main

import (
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/mcp"
)

// PUB-3 (ADR-022 A3 section 13, D155, D156): the sentences name BOTH conditions, the console's store exists only where publishing is on, and the publisher starts with both switches off.

func TestTheSameUserSentencesNameBothConditionsOfD156AndSayTheBridgeCannotVerifyThem(t *testing.T) {
	for _, want := range []string{"fine-grained", "ONE repository", "ruleset", "cannot verify", "publish.accept_same_user = 1"} {
		if !strings.Contains(publishExposedSentence, want) {
			t.Errorf("the refusal sentence lacks %q", want)
		}
	}
	f, _, _, env := publishFixture(t)
	f.env["CIRAK_CLAUDE_MODE"] = "single_user"
	f.env["CIRAK_CLAUDE_COMMAND"] = "/bin/true"
	f.env["CIRAK_PUBLISH_ACCEPT_SAME_USER"] = "1"
	var out strings.Builder
	rep := &report{out: &out}
	checkPublishHost(rep, env)
	if rep.warnings != 1 {
		t.Fatalf("warnings %d %q", rep.warnings, out.String())
	}
	for _, want := range []string{"fine-grained", "ONE repository", "ruleset", "cannot verify"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the doctor's line lacks %q: %q", want, out.String())
		}
	}
}

func TestTheConsolesStoreExistsOnlyWhereAPublicationCouldRunAndItsAdminIsNeverATypedNil(t *testing.T) {
	f, pw, _, env := publishFixture(t)
	if publishAdmin(env, pw) == nil || newPublishSwitches(env, pw.cfg) == nil {
		t.Fatal("no store for a complete configuration")
	}
	if publishAdmin(env, nil) != nil {
		t.Error("an admin without the projects service")
	}
	for _, k := range []string{"CIRAK_PUBLISH_ENABLED", "CIRAK_PUBLISH_CREDENTIAL_FILE"} {
		old := f.env[k]
		delete(f.env, k)
		if a := publishAdmin(env, pw); a != nil {
			t.Errorf("without %s the console has an admin: %T", k, a)
		}
		f.env[k] = old
	}
}

// A Bridge that was started with publishing on publishes nothing until a person has switched it on in the console.
func TestAFreshlyStartedBridgePublishesNothingUntilBothSwitchesAreOn(t *testing.T) {
	f, pw, rt, env := publishFixture(t)
	w := &projectsWiring{cfg: pw.cfg, reg: pw.reg}
	s := &mcp.Server{}
	w.apply(s, false, nil)
	if err := wirePublish(env, os.Geteuid(), s, pw, rt, false); err != nil || s.Projects.Publisher == nil {
		t.Fatalf("%v", err)
	}
	cfg := publishConfig(env, pw.cfg)
	if cfg.Switches == nil {
		t.Fatal("the publisher has no switches: it would publish as soon as the key is set")
	}
	v, err := cfg.Switches.View("shyntr")
	if err != nil || v.OperatorOn || v.ProjectOn || v.PublicOK {
		t.Errorf("a fresh store: %+v %v", v, err)
	}
	// without a store the field is a nil interface, not a typed nil that would panic
	delete(f.env, "CIRAK_PUBLISH_CREDENTIAL_FILE")
	if c := publishConfig(env, pw.cfg); c.Switches != nil {
		t.Errorf("a store without a credential file: %T", c.Switches)
	}
}

func TestTheConsolesAdapterPassesBothStatementsAndTheValueOnlyToTheStore(t *testing.T) {
	f, pw, _, env := publishFixture(t)
	f.env["CIRAK_CLAUDE_MODE"] = "single_user"
	f.env["CIRAK_CLAUDE_COMMAND"] = "/bin/true"
	f.env["CIRAK_PUBLISH_ACCEPT_SAME_USER"] = "1"
	a := publishAdmin(env, pw)
	if a == nil {
		t.Fatal("no admin")
	}
	if err := a.SetOperator(true, true, false, "op"); err == nil {
		t.Error("one statement of two was enough")
	}
	if err := a.SetOperator(true, false, true, "op"); err == nil {
		t.Error("the other statement of two was enough")
	}
	if err := a.SetOperator(true, true, true, "op"); err != nil {
		t.Errorf("both statements: %v", err)
	}
	if err := a.SetProject("shyntr", true, false, "op"); err != nil {
		t.Errorf("%v", err)
	}
	if err := a.SetToken("github_pat_11AAAAAAA0abcdefghijklmnopqrstuvwxyzABCDEF", "2999-01-01", "op"); err == nil {
		t.Error("an expiry far away accepted")
	}
}
