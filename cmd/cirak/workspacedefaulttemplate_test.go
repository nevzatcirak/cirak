package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-022 A1 WP1 (task #1810, D117): the configuration check says what workspace.default_template means.
func TestTheConfigCheckSaysWhatTheDefaultTemplateMeans(t *testing.T) {
	for _, c := range []struct {
		name, tpl string
		warn      bool
		want      []string
	}{
		{"unset", "", false, []string{"not set", "already bound"}},
		{"untrusted", "untrusted", false, []string{"untrusted", "ignores its own build files", "no login"}},
		{"another template", "go-worker", true, []string{"go-worker is not untrusted", "build files", "trust them", "projects.remote_allow"}},
	} {
		var out bytes.Buffer
		rep := &report{out: &out}
		defaultTemplateLines(rep, workspace.Settings{DefaultTemplate: c.tpl})
		if (rep.warnings > 0) != c.warn || rep.refused != 0 {
			t.Errorf("%s: warnings %d refused %d\n%s", c.name, rep.warnings, rep.refused, out.String())
		}
		for _, w := range c.want {
			if !strings.Contains(out.String(), w) {
				t.Errorf("%s: no %q in\n%s", c.name, w, out.String())
			}
		}
		if c.warn != strings.Contains(out.String(), "warning") {
			t.Errorf("%s: the warning word: %s", c.name, out.String())
		}
	}
}

// A docker start with workspace.default_template naming a template that is not in the file is refused, in words that say what to fix; with a template of the file, or unset, it starts.
func TestAStartWithADefaultTemplateThatIsNotInTheFileIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		tpl string
		bad bool
	}{"a template of the file": {"go-worker", false}, "unset": {"", false}, "a name that is not there": {"missing", true}} {
		env, _, sock := wireEnv(t, map[string]string{"CIRAK_WORKSPACE_DEFAULT_TEMPLATE": c.tpl})
		_, ts, err := workspaceStartupFull(env, os.Geteuid(), workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")})
		switch {
		case c.bad && (err == nil || !strings.Contains(err.Error(), "workspace.default_template names a template that is not in workspace.templates_file")):
			t.Errorf("%s: %v", name, err)
		case !c.bad && (err != nil || ts == nil):
			t.Errorf("%s: %v", name, err)
		}
	}
}
