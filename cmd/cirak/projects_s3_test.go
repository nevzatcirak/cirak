package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-033 S3 (D55): the wiring of the session step. The clone root must ALSO be a lifecycle root with the mode create and max_depth 1, because the
// OpenCode session of an onboarded project is created through the ordinary create_session path for <clone_root>/<name>.

func writeLifecycle(t *testing.T, f *onboardFixture, body string) {
	t.Helper()
	if err := os.WriteFile(f.lifecycle, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSessionRootNeedsTheCreateModeAndADepthOfOne(t *testing.T) {
	f := newOnboardFixture(t, false)
	uid := os.Geteuid()
	for name, tc := range map[string]struct {
		body string
		ok   bool
		why  string
	}{
		"onboard only":         {`{"roots":[{"path":"` + f.root + `","modes":["onboard"]}]}`, false, "no create mode"},
		"create without depth": {`{"roots":[{"path":"` + f.root + `","modes":["onboard","create"]}]}`, false, "max_depth 0"},
		"create with depth":    {`{"roots":[{"path":"` + f.root + `","modes":["onboard","create"],"max_depth":1}]}`, true, ""},
		"deeper is fine":       {`{"roots":[{"path":"` + f.root + `","modes":["onboard","create"],"max_depth":3}]}`, true, ""},
	} {
		writeLifecycle(t, f, tc.body)
		ok, why := sessionRoot(fn(f.env), uid, f.root)
		if ok != tc.ok || !strings.Contains(why, tc.why) {
			t.Errorf("%s: ok=%v why=%q", name, ok, why)
		}
	}
	if ok, why := sessionRoot(fn(f.env), uid, f.root+"/other"); ok || !strings.Contains(why, "not a lifecycle root") {
		t.Errorf("another path: ok=%v why=%q", ok, why)
	}
	delete(f.env, "CIRAK_LIFECYCLE_CONFIG")
	if ok, why := sessionRoot(fn(f.env), uid, f.root); ok || !strings.Contains(why, "no lifecycle configuration") {
		t.Errorf("no lifecycle configuration: ok=%v why=%q", ok, why)
	}
}

func TestConfigCheckWarnsWhenTheCloneRootCannotCreateSessions(t *testing.T) {
	f := newOnboardFixture(t, false) // the fixture's root has the mode onboard only
	var buf bytes.Buffer
	rep := &report{out: &buf}
	checkProjects(rep, fn(f.env), false)
	if rep.refused != 0 || rep.warnings == 0 || !strings.Contains(buf.String(), "sessions of onboarded projects are not created") {
		t.Fatalf("refused=%d warned=%d\n%s", rep.refused, rep.warnings, buf.String())
	}
	writeLifecycle(t, f, `{"roots":[{"path":"`+f.root+`","modes":["onboard","create"],"max_depth":1}]}`)
	buf.Reset()
	rep = &report{out: &buf}
	checkProjects(rep, fn(f.env), false)
	if rep.refused != 0 || strings.Contains(buf.String(), "are not created") {
		t.Fatalf("a root that can create sessions was warned about:\n%s", buf.String())
	}
}

func TestProjectSessionsAreEnabledOnlyForAWriterWithACreatingRoot(t *testing.T) {
	f := newOnboardFixture(t, false)
	w, err := openProjects(fn(f.env), false, false)
	if err != nil || w == nil {
		t.Fatalf("open: %v", err)
	}
	defer w.Close()
	if projectSessionsEnabled(fn(f.env), w) {
		t.Fatal("sessions enabled for a root that has no create mode")
	}
	writeLifecycle(t, f, `{"roots":[{"path":"`+f.root+`","modes":["onboard","create"],"max_depth":1}]}`)
	if !projectSessionsEnabled(fn(f.env), w) {
		t.Fatal("sessions not enabled for a root with onboard, create and max_depth 1")
	}
	if projectSessionsEnabled(fn(f.env), nil) {
		t.Fatal("sessions enabled without projects")
	}
	ro, err := openProjects(fn(f.env), false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if projectSessionsEnabled(fn(f.env), ro) {
		t.Fatal("sessions enabled in a read-only process")
	}
}

func TestTrustProjectConfigIsAFileKeyThatReachesTheValidator(t *testing.T) {
	f := newOnboardFixture(t, false)
	f.env[projects.EnvTrustProjectConfig] = "shyntr,docs"
	cfg, err := projects.FromEnv(fn(f.env))
	if err != nil || !cfg.Trusts("docs") {
		t.Fatalf("trust key: %+v %v", cfg, err)
	}
	f.env[projects.EnvTrustProjectConfig] = "../etc"
	var buf bytes.Buffer
	rep := &report{out: &buf}
	checkProjects(rep, fn(f.env), false)
	if rep.refused == 0 {
		t.Fatalf("a bad trust list checks clean:\n%s", buf.String())
	}
}
