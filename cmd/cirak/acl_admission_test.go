package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ADR-029 A1 (D39), slice S1, at the process boundary: how the daemon and `config check` read acl.sessions.
// An ABSENT list admits by root; a present non-empty list is today's conjunction; a present-but-empty list is
// refused and never reads as "absent".

const rootAdmissionConfig = `{"token":{"file":"@TOKEN@","expires":"2099-01-01T00:00:00Z"},"acl":{"roots":["@WS@"]},"writer":{"lock_dir":"@LOCKS@"}}`

func TestNewPolicyAbsentListAdmitsByRoot(t *testing.T) {
	ws := t.TempDir()
	env := envFn(map[string]string{"CIRAK_ALLOWED_ROOTS": ws})
	p, err := newPolicy(env)
	if err != nil {
		t.Fatal(err)
	}
	if !p.RootAdmission() || p.Allows("ses_a", t.TempDir()) || !p.Allows("ses_a", ws) {
		t.Errorf("root admission: %v", p.RootAdmission())
	}
}

func TestNewPolicyAListIsTheConjunction(t *testing.T) {
	ws := t.TempDir()
	p, err := newPolicy(envFn(map[string]string{"CIRAK_ALLOWED_ROOTS": ws, "CIRAK_ALLOWED_SESSIONS": "ses_a,ses_b"}))
	if err != nil {
		t.Fatal(err)
	}
	if p.RootAdmission() || !p.Allows("ses_a", ws) || p.Allows("ses_unlisted", ws) {
		t.Error("an explicit list must stay today's conjunction")
	}
}

// A value that is set but yields no session must be an error: it must never fall through to root admission.
func TestNewPolicyANonEmptyValueWithoutASessionIsRefused(t *testing.T) {
	ws := t.TempDir()
	for _, raw := range []string{",", ",,", " , "} {
		p, err := newPolicy(envFn(map[string]string{"CIRAK_ALLOWED_ROOTS": ws, "CIRAK_ALLOWED_SESSIONS": raw}))
		if err == nil && p.RootAdmission() {
			t.Errorf("CIRAK_ALLOWED_SESSIONS=%q widened into root admission", raw)
		}
		if err == nil && p.Allows("ses_a", ws) && len(p.Sessions) == 0 {
			t.Errorf("CIRAK_ALLOWED_SESSIONS=%q admitted a session with no listed ID", raw)
		}
	}
	if _, err := newPolicy(envFn(map[string]string{"CIRAK_ALLOWED_ROOTS": ws, "CIRAK_ALLOWED_SESSIONS": ","})); err == nil {
		t.Error("a list of only separators must be refused")
	}
	if _, err := newPolicy(envFn(map[string]string{})); err == nil {
		t.Error("no roots must be refused in either mode")
	}
}

func TestCheckAbsentSessionsIsCleanAndNamesRootAdmission(t *testing.T) {
	f := newFixture(t)
	f.write(t, rootAdmissionConfig)
	out, code := check(t, f, nil, "--config", f.cfg)
	if code != 0 || !strings.Contains(out, "result: clean") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if !strings.Contains(out, "admission: root") || strings.Contains(out, "0 session(s)") {
		t.Errorf("the check must say the sessions are admitted by root, not that the list is empty:\n%s", out)
	}
	if strings.Contains(out, f.ws) {
		t.Errorf("a path must not be printed in the admission line:\n%s", out)
	}
}

func TestCheckListedSessionsNamesTheList(t *testing.T) {
	f := newFixture(t)
	f.write(t, cleanConfig)
	out, code := check(t, f, nil, "--config", f.cfg)
	if code != 0 || !strings.Contains(out, "admission: acl list (1 session(s))") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

func TestCheckPresentEmptySessionsIsRefused(t *testing.T) {
	f := newFixture(t)
	f.write(t, `{"token":{"file":"@TOKEN@","expires":"2099-01-01T00:00:00Z"},"acl":{"roots":["@WS@"],"sessions":[]},"writer":{"lock_dir":"@LOCKS@"}}`)
	out, code := check(t, f, nil, "--config", f.cfg)
	if code == 0 || !strings.Contains(out, "acl.sessions") || !strings.Contains(out, "present and empty") {
		t.Fatalf("a present empty list was not refused (exit %d):\n%s", code, out)
	}
	if strings.Contains(out, "admission: root") {
		t.Errorf("a refused list must not report root admission:\n%s", out)
	}
}

// The H6 host: an explicit list in the environment behaves exactly as before.
func TestCheckEnvironmentListBehavesAsBefore(t *testing.T) {
	f := newFixture(t)
	env := map[string]string{"CIRAK_ALLOWED_ROOTS": f.ws, "CIRAK_ALLOWED_SESSIONS": "ses_h6", "CIRAK_TOKEN_FILE": f.token, "CIRAK_TOKEN_EXPIRES": "2099-01-01T00:00:00Z", "CIRAK_WRITER_LOCK_DIR": f.locks,
		// no per-user config file may be discovered on the host running the test
		"XDG_CONFIG_HOME": filepath.Join(f.dir, "xdg")}
	out, code := check(t, f, env)
	if code != 0 || !strings.Contains(out, "admission: acl list (1 session(s))") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// A writer in root mode takes its session locks lazily, so the lock directory is still required.
func TestCheckRootAdmissionStillRequiresTheLockDirectoryForAWriter(t *testing.T) {
	f := newFixture(t)
	f.write(t, `{"token":{"file":"@TOKEN@","expires":"2099-01-01T00:00:00Z"},"acl":{"roots":["@WS@"]}}`)
	out, code := check(t, f, nil, "--config", f.cfg)
	if code == 0 || !strings.Contains(out, "writer.lock_dir is required") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	f.write(t, `{"token":{"file":"@TOKEN@","expires":"2099-01-01T00:00:00Z"},"server":{"read_only":true},"acl":{"roots":["@WS@"]}}`)
	if out, code := check(t, f, nil, "--config", f.cfg); code != 0 {
		t.Fatalf("a reader in root mode needs no lock directory (exit %d):\n%s", code, out)
	}
}

// Claude Code sessions stay admitted by the operator list alone (ADR-021 section 6): the adapter cannot be
// configured without a list.
func TestACLAdmissionLineNeverPrintsAPath(t *testing.T) {
	f := newFixture(t)
	f.write(t, rootAdmissionConfig)
	out, _ := check(t, f, nil, "--config", f.cfg)
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "admission:") && (strings.Contains(line, "/") || strings.Contains(line, filepath.Base(f.ws)+"/")) {
			t.Errorf("a path in the admission line: %s", line)
		}
	}
	_ = os.Stdout
}
