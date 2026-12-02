package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// R3-LIVE (#809 P2): `config check` (and so `doctor` and `init --claude`) run the SAME validators the start runs on the command's
// directory chain and on the history directory (the resolved default or the configured one), name the offending path and print the
// exact fix. The live service exited 1 three times while `doctor` said ok: ~/.local and ~/.local/state were 0775 (history), and
// ~/.local/share was 0775 (the command's directory).

// overrideFS reads the real tree (tolerantChainFS) except for the paths a test sets.
type overrideFS struct {
	over map[string]claudecode.FileInfo
}

func (o overrideFS) Lstat(p string) (claudecode.FileInfo, error) {
	if i, ok := o.over[p]; ok {
		return i, nil
	}
	return tolerantChainFS{}.Lstat(p)
}

func TestConfigCheckRefusesAWritableAncestorOfTheCommandWithThePathAndTheFix(t *testing.T) {
	c := newCSCheck(t)
	binDir := filepath.Dir(c.env["CIRAK_CLAUDE_COMMAND"])
	// the directory ABOVE the command's own directory: the old doctor looked only at the immediate directory
	parent := filepath.Dir(binDir)
	withChainFS(t, overrideFS{over: map[string]claudecode.FileInfo{parent: cdir(0o775, uint32(fakeUID))}})
	c.mustRefuse(t, "chmod go-w "+parent)
	n, out := c.run()
	if n == 0 || !strings.Contains(out, parent) || !strings.Contains(out, "group or other writable") {
		t.Fatalf("the refusal must name %s:\n%s", parent, out)
	}
}

func TestConfigCheckRefusesTheHistoryAncestorsTheStartRefuses(t *testing.T) {
	c := newCSCheck(t)
	delete(c.env, "CIRAK_CLAUDE_HISTORY_DIR")
	local, state := filepath.Join(c.f.home, ".local"), filepath.Join(c.f.home, ".local", "state")
	for _, d := range []string{local, state} {
		// the directories exist (as on the live host); one of them is 0775
		over := map[string]claudecode.FileInfo{local: cdir(0o755, uint32(fakeUID)), state: cdir(0o755, uint32(fakeUID))}
		over[d] = cdir(0o775, uint32(fakeUID))
		withChainFS(t, overrideFS{over: over})
		c.mustRefuse(t, "chmod go-w "+d)
		if _, out := c.run(); !strings.Contains(out, "harness.claude.history_dir") || !strings.Contains(out, d) {
			t.Errorf("%s: the refusal does not name the history directory and the path:\n%s", d, out)
		}
	}
}

func TestConfigCheckRefusesAConfiguredHistoryDirWithTheWrongMode(t *testing.T) {
	c := newCSCheck(t)
	h := filepath.Join(c.f.home, "hist")
	c.env["CIRAK_CLAUDE_HISTORY_DIR"] = h
	withChainFS(t, overrideFS{over: map[string]claudecode.FileInfo{h: cdir(0o755, uint32(fakeUID))}})
	c.mustRefuse(t, "chmod 700 "+h)
}

// The refusal is the start's: openClaudeAt (the start path) returns the same text before anything is created or opened.
func TestTheStartRefusesWithTheSameTextAsConfigCheck(t *testing.T) {
	old := claudeCallerUID
	claudeCallerUID = func() int { return fakeUID }
	oldHome := claudeCallerHome
	t.Cleanup(func() { claudeCallerUID, claudeCallerHome = old, oldHome })
	c := newCSCheck(t)
	claudeCallerHome = func() (string, error) { return c.f.home, nil }
	c.env["CIRAK_CLAUDE_HOME"] = c.f.home
	c.env["CIRAK_WRITER_LOCK_DIR"] = filepath.Join(t.TempDir(), "locks")
	delete(c.env, "CIRAK_CLAUDE_HISTORY_DIR")
	bad := filepath.Join(c.f.home, ".local")
	withChainFS(t, overrideFS{over: map[string]claudecode.FileInfo{bad: cdir(0o775, uint32(fakeUID))}})
	envf := func(k string) string { return c.env[k] }
	_, err := openClaudeAtFS(envf, claudeGetenv, c.roots, nil, false, envf("CIRAK_CONFIG"), csTrustingFS{cmd: c.env["CIRAK_CLAUDE_COMMAND"], uid: fakeUID})
	if err == nil || !strings.Contains(err.Error(), "chmod go-w "+bad) {
		t.Fatalf("the start must refuse with the fix: %v", err)
	}
	_, out := c.run()
	if !strings.Contains(out, "chmod go-w "+bad) {
		t.Fatalf("config check says something else:\n%s", out)
	}
}

// A clean chain (the temp tree below its trusted ancestors) is not refused, and a missing default history directory is not an error.
func TestConfigCheckAcceptsACleanChainAndAMissingDefaultHistoryDir(t *testing.T) {
	c := newCSCheck(t)
	delete(c.env, "CIRAK_CLAUDE_HISTORY_DIR")
	if n, out := c.run(); n != 0 {
		t.Fatalf("a clean chain refused:\n%s", out)
	}
}
