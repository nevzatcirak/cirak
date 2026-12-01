package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// R649-FIX-1 (#655): the owner rule holds for an EXPLICIT URL too, it is re-checked right before every
// credential-bearing probe, and init adopts S1 (the session list is optional, root admission is the default).

func noCreds(t *testing.T, h *ih) {
	t.Helper()
	for _, c := range h.probeCalls {
		if c.user != "" || c.password != "" {
			t.Errorf("a credential was sent: %+v", c)
		}
	}
}

// ---- P2-1: an explicit URL does not waive the owner check ----

// D40 (2026-12-01) amends this rule: an explicit URL does not by itself make a foreign or unknown listener a valid
// target for a credential. Only an explicit URL AND an explicit credential source do (see peruser_init_test.go);
// an explicit URL with no credential source is still refused, and nothing is sent.
func TestFix1ExplicitURLAloneNeverSendsCredentialsToAForeignOrUnknownOwner(t *testing.T) {
	for _, st := range []struct {
		name  string
		state ownerState
		want  string
	}{{"foreign", ownerForeign, "another user"}, {"unknown", ownerUnknown, "could not be verified"}} {
		for _, via := range []string{"flag", "env"} {
			t.Run(st.name+"/"+via, func(t *testing.T) {
				h := newIH(t)
				h.owner = map[int]ownerState{4097: st.state}
				h.server = authServer("envuser", "envpw")
				args := h.s2yes()
				if via == "flag" {
					args = h.s2yes("--opencode-url", "http://127.0.0.1:4097")
				} else {
					h.env["OPENCODE_URL"] = "http://127.0.0.1:4097"
				}
				if code := h.init(args...); code != 1 {
					t.Fatalf("exit %d: %s", code, h.all())
				}
				noCreds(t, h)
				if !strings.Contains(h.errb.String(), st.want) || !strings.Contains(h.errb.String(), "manually") {
					t.Errorf("the refusal must say why and what to do: %q", h.errb.String())
				}
				h.nothingWritten()
			})
		}
	}
}

func TestFix1ExplicitURLTypedPasswordNeedsAConfirmationForAForeignOrUnknownOwner(t *testing.T) {
	for _, state := range []ownerState{ownerForeign, ownerUnknown} {
		h := newIH(t)
		ws := h.dir("ws", 0o755)
		h.tty = true
		h.owner = map[int]ownerState{4097: state}
		h.server = authServer("ocuser", "good")
		h.passwords = []string{"good"}
		h.stdin = strings.Join([]string{ws, "ocuser", "", ""}, "\n") + "\n"
		if code := h.init("--opencode-url", "127.0.0.1:4097"); code != 1 {
			t.Fatalf("owner %d: exit %d: %s", state, code, h.all())
		}
		noCreds(t, h)
		if strings.Contains(h.out.String(), "OpenCode password (hidden)") {
			t.Errorf("a password was asked before the y/N confirmation was given (the stdin here answers it with a name)")
		}
	}
}

// A foreign or unknown owner may still be SELECTED by an explicit URL (ADR-029 B: "to use it deliberately") when it
// asks for no credential: the rule is about credentials.
func TestFix1ExplicitURLWithoutCredentialsStillWorksForAForeignOwner(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{4097: ownerForeign}
	if code := h.init(h.s2yes("--opencode-url", "http://127.0.0.1:4097")...); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	noCreds(t, h)
}

func TestFix1ExplicitURLOfTheInvokingUsersServerKeepsWorking(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{4097: ownerSame}
	h.server = authServer("envuser", "envpw")
	h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
	h.env["OPENCODE_SERVER_PASSWORD_FILE"] = h.pwFile("envpw\n")
	if code := h.init(h.s2yes("--opencode-url", "http://127.0.0.1:4097")...); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if len(h.probeCalls) != 2 || h.probeCalls[1].password != "envpw" {
		t.Errorf("the owned server must still get the environment credentials second: %+v", h.probeCalls)
	}
}

func TestFix1ExplicitURLPortComesFromTheURL(t *testing.T) {
	// a default port (no :port) is the scheme's port: the owner lookup is asked about THAT port, and (no credential
	// source being named) a foreign owner receives nothing
	for u, port := range map[string]int{"http://127.0.0.1": 80, "https://127.0.0.1": 443, "http://[::1]:4097": 4097, "http://localhost:4097": 4097} {
		h := newIH(t)
		var asked []int
		h.ownerFn = func(p int) ownerState { asked = append(asked, p); return ownerForeign }
		h.server = authServer("envuser", "envpw")
		if code := h.init(h.s2yes("--opencode-url", u)...); code != 1 {
			t.Errorf("%s: exit %d: %s", u, code, h.all())
		}
		seen := false
		for _, p := range asked {
			seen = seen || p == port
		}
		if !seen {
			t.Errorf("%s: the owner of port %d was never asked (asked %v)", u, port, asked)
		}
		noCreds(t, h)
	}
}

// ---- P3-1: the owner is read again right before a credential-bearing probe ----

func TestFix1OwnerIsRecheckedBeforeTheCredentialProbe(t *testing.T) {
	for _, via := range []string{"detected", "explicit"} {
		t.Run(via, func(t *testing.T) {
			h := newIH(t)
			h.server = authServer("envuser", "envpw")
			h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
			h.env["OPENCODE_SERVER_PASSWORD_FILE"] = h.pwFile("envpw\n")
			calls := map[int]int{}
			h.ownerFn = func(port int) ownerState {
				if port != 4097 {
					return ownerNone
				}
				calls[port]++
				if calls[port] == 1 {
					return ownerSame // the listener looks like ours at detection and at the signature probe
				}
				return ownerForeign // and then it changes hands
			}
			args := h.s2yes()
			if via == "explicit" {
				args = h.s2yes("--opencode-url", "http://127.0.0.1:4097")
			}
			if via == "detected" {
				calls[4097] = 0
			}
			if code := h.init(args...); code != 1 {
				t.Fatalf("exit %d: %s", code, h.all())
			}
			noCreds(t, h)
			if !strings.Contains(h.errb.String(), "changed") {
				t.Errorf("the refusal must say the owner changed: %q", h.errb.String())
			}
			h.nothingWritten()
		})
	}
}

func TestFix1TypedPasswordOwnerRecheckHappensOnEveryAttempt(t *testing.T) {
	h := newIH(t)
	ws := h.dir("ws", 0o755)
	h.tty = true
	h.server = authServer("ocuser", "good")
	h.passwords = []string{"bad", "good"}
	n := 0
	h.ownerFn = func(port int) ownerState {
		if port != 4096 {
			return ownerNone
		}
		n++
		if n <= 3 { // detection, the pre-credential check, the first typed attempt
			return ownerSame
		}
		return ownerForeign // the second typed attempt must see it
	}
	h.stdin = strings.Join([]string{ws, "ocuser", "", "", ""}, "\n") + "\n"
	if code := h.init(); code != 1 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	for _, c := range h.probeCalls {
		if c.password == "good" {
			t.Errorf("the good password was sent after the owner changed: %+v", c)
		}
	}
}

// ---- S1 adoption ----

func TestFix1InteractiveInitAsksNoSessionAndWritesNoACLSessions(t *testing.T) {
	h := newIH(t)
	ws := h.dir("ws", 0o755)
	h.cwd = ws
	h.tty = true
	h.stdin = strings.Join([]string{"", ""}, "\n") + "\n" // the root default, then Enter on the summary
	if code := h.init(); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if strings.Contains(h.out.String(), "Native session ID") {
		t.Errorf("init still asks for a session ID: %s", h.out.String())
	}
	cfg := readF(t, h.cfgPathDefault())
	if strings.Contains(cfg, `"sessions"`) {
		t.Errorf("an empty acl.sessions was written (S1 refuses a present-empty list): %s", cfg)
	}
	if !strings.Contains(h.out.String(), "admission: root") || !strings.Contains(h.out.String(), "result: clean") {
		t.Errorf("the generated config must check clean with root admission: %s", h.out.String())
	}
}

func TestFix1YesNeedsNoSession(t *testing.T) {
	h := newIH(t)
	ws := h.dir("ws", 0o755)
	args := []string{"--yes", "--root", ws, "--token-file", filepath.Join(h.base, "cfg", "token"), "--config", h.cfgPath()}
	if code := h.init(args...); code != 0 {
		t.Fatalf("--yes without --session: exit %d: %s", code, h.all())
	}
	if strings.Contains(h.configJSON(), `"sessions"`) || !strings.Contains(h.all(), "admission: root") {
		t.Errorf("expected root admission and no acl.sessions: %s", h.all())
	}
}

func TestFix1SessionFlagIsAnOptionalTightening(t *testing.T) {
	h := newIH(t)
	if code := h.init(h.s2yes()...); code != 0 { // yesArgs carries --session ses_one
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if !strings.Contains(h.configJSON(), `"ses_one"`) || !strings.Contains(h.all(), "acl list (1 session(s))") {
		t.Errorf("a given --session must stay the explicit list: %s", h.all())
	}
}

func TestFix1SummarySessionsRowTellsTheAdmissionRule(t *testing.T) {
	h := newIH(t)
	ws := h.dir("ws", 0o755)
	h.cwd = ws
	h.tty = true
	h.stdin = strings.Join([]string{"", ""}, "\n") + "\n"
	if code := h.init(); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if !strings.Contains(s2Summary(h), "sessions     every session under the root (root admission)") {
		t.Errorf("the sessions row does not name the rule:\n%s", s2Summary(h))
	}
}

// The owner changes hands only AFTER the check that opens the credential step: the read right before the
// environment credential probe is what catches it (a mutant without that read survives the early-flip test).
func TestFix1OwnerIsRecheckedBeforeTheEnvironmentCredentialProbe(t *testing.T) {
	for _, via := range []string{"detected", "explicit"} {
		t.Run(via, func(t *testing.T) {
			h := newIH(t)
			h.server = authServer("envuser", "envpw")
			h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
			h.env["OPENCODE_SERVER_PASSWORD_FILE"] = h.pwFile("envpw\n")
			n := 0
			h.ownerFn = func(port int) ownerState {
				if port != 4097 {
					return ownerNone
				}
				n++
				if n <= 2 { // the selection and the check that opens the credential step
					return ownerSame
				}
				return ownerForeign
			}
			args := h.s2yes()
			if via == "explicit" {
				args = h.s2yes("--opencode-url", "http://127.0.0.1:4097")
			}
			if code := h.init(args...); code != 1 {
				t.Fatalf("exit %d: %s", code, h.all())
			}
			noCreds(t, h)
			if !strings.Contains(h.errb.String(), "changed") {
				t.Errorf("the refusal must say the owner changed: %q", h.errb.String())
			}
		})
	}
}

// A host with no owner lookup at all (a nil dependency) is "unknown", never "ours".
func TestFix1NoOwnerLookupMeansNoCredentialIsSent(t *testing.T) {
	h := newIH(t)
	h.server = authServer("envuser", "envpw")
	// no explicit credential source (D40: an explicit URL plus a password file would be honoured with a notice)
	d := h.deps()
	d.listenOwner = nil
	if code := runInit(h.s2yes("--opencode-url", "http://127.0.0.1:4097"), d); code != 1 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	noCreds(t, h)
}
