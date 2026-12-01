package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// ADR-029 S5 folds in rc.1 finding 5 (#117): init no longer prints the token on its own. It asks [y/N] (default no)
// or prints on --show-token, on a terminal only; --yes never prints.

func (h *ih) s5args(extra ...string) []string {
	ws := h.dir("ws", 0o755)
	args := []string{"--listen", "127.0.0.1:8080", "--opencode-url", "http://127.0.0.1:4096", "--root", ws, "--session", "ses_one",
		"--lifecycle-root", ws, "--config", h.cfgPath(), "--token-file", filepath.Join(h.base, "cfg", "token")}
	return append(args, extra...)
}

func TestS5InitDoesNotPrintTheTokenUnlessAsked(t *testing.T) {
	for _, c := range []struct {
		name, stdin string
		printed     int
	}{{"no", "n\n", 0}, {"Enter", "\n", 0}, {"end of input", "", 0}, {"yes", "y\n", 1}, {"typed yes", "yes\n", 1}} {
		t.Run(c.name, func(t *testing.T) {
			h := newIH(t)
			h.tty = true
			h.stdin = "\n" + c.stdin // Enter on the one-screen summary (ADR-029 S2), then the answer to the token question
			if code := h.init(h.s5args()...); code != 0 {
				t.Fatalf("exit %d: %s", code, h.all())
			}
			if n := strings.Count(h.all(), h.expectedToken()); n != c.printed {
				t.Errorf("the token appears %d times, want %d:\n%s", n, c.printed, h.all())
			}
			if !strings.Contains(h.out.String(), "Show the token now so you can paste it into Claude? [y/N]") {
				t.Errorf("the question is not asked:\n%s", h.out.String())
			}
			if c.printed == 0 && !strings.Contains(h.out.String(), "read it from") {
				t.Errorf("when the token is not printed, say where it is:\n%s", h.out.String())
			}
			if c.printed == 1 && !strings.Contains(h.out.String(), "set +o history") {
				t.Errorf("the history warning is missing:\n%s", h.out.String())
			}
		})
	}
}

func TestS5InitShowTokenFlagSkipsTheQuestionAndPrintsOnce(t *testing.T) {
	h := newIH(t)
	h.tty = true
	h.stdin = "\n" // Enter on the summary
	if code := h.init(h.s5args("--show-token")...); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if n := strings.Count(h.all(), h.expectedToken()); n != 1 {
		t.Errorf("the token appears %d times, want 1:\n%s", n, h.all())
	}
	if strings.Contains(h.out.String(), "Show the token now") {
		t.Errorf("--show-token must not ask:\n%s", h.out.String())
	}
}

func TestS5InitYesNeverPrintsAndRefusesShowToken(t *testing.T) {
	h := newIH(t)
	h.tty = true
	if code := h.init(h.yesArgs()...); code != 0 || strings.Contains(h.all(), h.expectedToken()) {
		t.Fatalf("--yes printed the token (exit %d)", code)
	}
	h2 := newIH(t)
	h2.tty = true
	if code := h2.init(h2.yesArgs("--show-token")...); code != 2 || !strings.Contains(h2.errb.String(), "--show-token") {
		t.Fatalf("--yes --show-token must be a usage error: exit %d: %s", code, h2.all())
	}
}

func TestS5InitNeverPrintsTheTokenWhenStdoutIsNotATerminal(t *testing.T) {
	h := newIH(t)
	h.tty = true
	h.stdoutRedirected = true
	h.stdin = "\n"
	if code := h.init(h.s5args("--show-token")...); code != 0 || strings.Contains(h.all(), h.expectedToken()) {
		t.Fatalf("the token reached a redirected stdout (exit %d)", code)
	}
}
