package audit

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// HOTFIX-HOLDER part B (#1930): the workspace_bind line goes through the REAL writer (the fakes of the callers took any line). One closed line, no path or URL.
func TestTheWorkspaceBindLineIsWrittenByTheRealWriterWithItsClosedFields(t *testing.T) {
	var buf bytes.Buffer
	capture(t, &buf)
	w := newWriter()
	f := Fields{"tool": "workspace_bind", "project": "api", "template": "go-worker", "origin": "chat"}
	if err := w.Write(context.Background(), f); err != nil {
		t.Fatalf("the real writer refused the bind line: %v", err)
	}
	want := "INFO workspace bind attempt event=workspace_bind tool=workspace_bind phase=attempt project=api template=go-worker origin=chat owner=default\n"
	if buf.String() != want {
		t.Fatalf("the line:\n%q\nwant\n%q", buf.String(), want)
	}
}

func TestTheWorkspaceBindLineRefusesWhatIsNotItsShape(t *testing.T) {
	good := func() Fields {
		return Fields{"tool": "workspace_bind", "project": "api", "template": "go-worker", "origin": "console"}
	}
	for name, mod := range map[string]func(Fields){
		"a path as the project":  func(f Fields) { f["project"] = "/srv/clones/api" },
		"a url as the project":   func(f Fields) { f["project"] = "https://github.com/acme/api" },
		"a remote slash":         func(f Fields) { f["project"] = "acme/api" },
		"an upper-case project":  func(f Fields) { f["project"] = "Api" },
		"a bad template":         func(f Fields) { f["template"] = "../go" },
		"another origin":         func(f Fields) { f["origin"] = "cron" },
		"an extra attribute":     func(f Fields) { f["path"] = "/x" },
		"no project":             func(f Fields) { delete(f, "project") },
		"no origin":              func(f Fields) { delete(f, "origin") },
		"a newline in a value":   func(f Fields) { f["template"] = "go\nINFO x" },
		"a result phase marker?": func(f Fields) { f["outcome"] = "done" },
	} {
		var buf bytes.Buffer
		capture(t, &buf)
		f := good()
		mod(f)
		if err := newWriter().Write(context.Background(), f); !errors.Is(err, ErrInvalid) || buf.Len() != 0 {
			t.Errorf("%s: err %v, written %q", name, err, buf.String())
		}
	}
	var buf bytes.Buffer
	capture(t, &buf)
	if err := newWriter().WritePhase(context.Background(), PhaseResult, good()); !errors.Is(err, ErrInvalid) || strings.TrimSpace(buf.String()) != "" {
		t.Errorf("a result line of a bind: %v %q", err, buf.String())
	}
}

// Every tool a caller names in an audit.Fields{...} literal anywhere in the tree is one the real writer knows: a tool it does not know falls through to the permission-reply field set and is
// refused only at run time (the bind of #1930 was; no test used the real writer). Closed list: add a tool to the writer before a caller.
func TestEveryAuditToolNamedInTheTreeIsKnownToTheWriter(t *testing.T) {
	known := map[string]bool{"reply_permission": true, deleteTool: true, workspaceTool: true, bindTool: true}
	re := regexp.MustCompile(`audit\.Fields\{[^}\n]*"tool":\s*(?:"([a-z_]+)"|([A-Za-z_.]+))`)
	consts := map[string]string{"deleteToolName": deleteTool}
	seen := 0
	err := filepath.WalkDir("../..", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			tool := m[1]
			if tool == "" {
				tool = consts[m[2]]
			}
			seen++
			if !known[tool] {
				t.Errorf("%s names audit tool %q (%q), which the writer does not know", p, tool, m[0])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen < 4 {
		t.Errorf("the scan saw %d audit.Fields literals with a tool; it no longer finds them", seen)
	}
}
