//go:build unix

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// ADR-021 A1 slice S2 at cmd/cirak: the resolved deny list rendered into the inline rules (#729 P3-2), the paths that
// cannot be rendered (config check refuses them), the parseOpenCodePaths separator (#742 P3-2) and the --yes wording.

func TestParseOpenCodePathsAcceptsTabsAndRepeatedSpaces(t *testing.T) {
	out := []byte("data\t/home/u/.local/share/opencode\nconfig:\t/home/u/.config/opencode\nstate    /home/u/.local/state/opencode\ndb \t /home/u/.local/share/opencode/opencode.db\ntmp\t/home/u/tmp\n")
	got := parseOpenCodePaths(out, "/home/u")
	want := "/home/u/.local/share/opencode,/home/u/.config/opencode,/home/u/.local/state/opencode,/home/u/.local/share/opencode/opencode.db"
	if strings.Join(got, ",") != want {
		t.Fatalf("got %v, want %s: the comment promises whitespace, the parser must accept it", got, want)
	}
}

func TestSingleUserRulesRenderTheCredentialLabelsAndTheV2Defaults(t *testing.T) {
	c := newCSCheck(t)
	home := c.f.home
	reported := []string{filepath.Join(home, "reloc/data"), filepath.Join(home, "reloc/cfg"), filepath.Join(home, "reloc/state"), filepath.Join(home, "reloc/data/oc.db")}
	defaults := []string{filepath.Join(home, ".config/opencode"), filepath.Join(home, ".local/share/opencode"), filepath.Join(home, ".local/state/opencode")}
	c.env["CIRAK_CLAUDE_DENY_PATHS"] = strings.Join(append(append([]string{}, reported...), defaults...), string(os.PathListSeparator))
	fixXDG(t, map[string]string{"XDG_RUNTIME_DIR": filepath.Join(home, "xrun")})
	rt, err := claudeSingleUserRuntime(func(k string) string { return c.env[k] }, nil, home, c.cfg, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if rt.Home != home || rt.UID != 1000 {
		t.Fatalf("runtime = %+v", rt)
	}
	uuid := "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	argv, err := claudecode.BuildArgv(claudecode.ArgvConfig{UUID: uuid, MaxTurns: 20, Root: filepath.Join(home, "work"), Tools: []string{"Read", "Glob", "Grep"},
		SingleUser: &claudecode.SingleUser{Home: home, Transcript: home + "/.claude/projects/-w/" + uuid + ".jsonl", Deny: rt.Deny}})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Permissions struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
	}
	for i, a := range argv {
		if a == "--settings" {
			if err := json.Unmarshal([]byte(argv[i+1]), &doc); err != nil {
				t.Fatal(err)
			}
		}
	}
	have := map[string]bool{}
	for _, r := range doc.Permissions.Deny {
		have[r] = true
	}
	must := append(append([]string{}, reported...), defaults...)
	must = append(must, filepath.Join(home, ".claude"), filepath.Join(home, ".config/anthropic"), "/proc", "/sys", filepath.Join(home, "xrun"), filepath.Dir(c.cfg))
	for _, p := range must {
		for _, tool := range []string{"Read", "Glob", "Grep"} {
			if !have[tool+"(/"+p+"/**)"] {
				t.Errorf("missing rule %s(/%s/**)", tool, p)
			}
		}
	}
	// an entry that cannot be rendered fails closed instead of being dropped
	c.env["CIRAK_WRITER_LOCK_DIR"] = filepath.Join(home, `bad"dir`)
	if _, err := claudeSingleUserRuntime(func(k string) string { return c.env[k] }, nil, home, c.cfg, 1000); err == nil {
		t.Error("an unrenderable protected path must refuse the runtime")
	}
}

func TestSingleUserConfigCheckRefusesAProtectedPathThatCannotBeRendered(t *testing.T) {
	c := newCSCheck(t)
	c.env["CIRAK_WRITER_LOCK_DIR"] = filepath.Join(c.f.home, `locks"x`)
	c.mustRefuse(t, "cannot be rendered into the inline deny rules")
	delete(c.env, "CIRAK_WRITER_LOCK_DIR")
	if n, out := c.run(); n != 0 {
		t.Fatalf("the baseline must pass:\n%s", out)
	}
}

func TestPathChangeWarningDoesNotAskForAnAnswerUnderYes(t *testing.T) {
	setup := func(t *testing.T) *pinEnv {
		p := newPinEnv(t)
		other := p.otherClaude("2.1.330")
		p.pathLookup(other)
		_ = os.Chmod(p.script, 0o775) // the pinned file is no longer trusted: the PATH one is the candidate
		return p
	}
	p := setup(t)
	if code := p.init("--update-claude-pin", "--yes", "--config", p.cfgPath()); code != 0 {
		t.Fatalf("exit %d:\n%s", code, p.all())
	}
	if out := p.out.String(); !strings.Contains(out, "WARNING: the claude path changes") || strings.Contains(out, "answer") {
		t.Fatalf("under --yes nobody answers; the warning must not say so:\n%s", out)
	}
	q := setup(t)
	q.tty, q.stdin = true, "y\n"
	if code := q.init("--update-claude-pin", "--config", q.cfgPath()); code != 0 || !strings.Contains(q.out.String(), "read it before you answer") {
		t.Fatalf("on a terminal the warning keeps the hint (exit %d):\n%s", code, q.out.String())
	}
}

// both spellings of a protected path reach the rendered inline rules (a symlinked directory resolves to another string
// than the rule, ADR-021 A1 section 2.5 item 2)
func TestSingleUserRulesCarryBothSpellingsOfASymlinkedPath(t *testing.T) {
	c := newCSCheck(t)
	home := c.f.home
	real := filepath.Join(home, "real-secrets")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "link-secrets")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	c.env["CIRAK_CLAUDE_DENY_PATHS"] = link
	rt, err := claudeSingleUserRuntime(func(k string) string { return c.env[k] }, nil, home, c.cfg, 1000)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, d := range rt.Deny {
		have[d] = true
	}
	if !have[link] || !have[real] {
		t.Fatalf("both spellings must be in the deny list: %v", rt.Deny)
	}
}

// R767 P3-1: the rendered --settings document is one argv element; a deny list whose document would exceed the
// kernel's single-argument limit is refused at config check and by the runtime builder with a message that says so
// (not the generic "cannot be rendered" one).
func TestSingleUserDenyListThatWouldOverflowTheArgumentLimitIsRefusedClearly(t *testing.T) {
	c := newCSCheck(t)
	var long []string
	for i := 0; i < 100; i++ {
		p := fmt.Sprintf("/srv/deny/%03d/", i)
		long = append(long, p+strings.Repeat("d", 130-len(p)))
	}
	c.env["CIRAK_CLAUDE_DENY_PATHS"] = strings.Join(long, string(os.PathListSeparator))
	c.mustRefuse(t, "over the argument-size limit")
	if _, err := claudeSingleUserRuntime(func(k string) string { return c.env[k] }, nil, c.f.home, c.cfg, 1000); err == nil || !strings.Contains(err.Error(), "argument-size limit") {
		t.Fatalf("runtime builder: %v", err)
	}
	delete(c.env, "CIRAK_CLAUDE_DENY_PATHS")
	if n, out := c.run(); n != 0 {
		t.Fatalf("the baseline must pass:\n%s", out)
	}
}
