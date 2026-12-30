package overlay

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// K8S-6 (task #2640, D197 DQ-2633-2 (a)): a Kubernetes workspace's seed marker, layout and agents live in the registry, not in files of the host and not read by exec. A record
// without them writes none (every earlier file keeps its bytes); SetWorkspaceSeed sets them on a bound record and nothing else; the reader refuses what the writer never makes.
func TestTheSeedStateOfAWorkspaceIsKeptInItsRecord(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.PutWorkspace(ctx, boundRec(wsA)); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	for _, k := range []string{`"seed"`, `"layout"`, `"agents"`} {
		if strings.Contains(string(before), k) {
			t.Fatalf("a record without a seed state writes %s:\n%s", k, before)
		}
	}
	if err := s.SetWorkspaceSeed(ctx, wsA, "copying", 2, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SetWorkspaceSeed(ctx, wsA, "done", 2, []string{"main", "api"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	raw, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	if !strings.Contains(string(raw), `"seed":"done","layout":2,"agents":["api","main"]`) {
		t.Fatalf("the seed state:\n%s", raw)
	}
	s2, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	recs, err := s2.WorkspaceRecords()
	if err != nil || len(recs) != 1 || recs[0].Seed != "done" || recs[0].Layout != 2 || !slices.Equal(recs[0].Agents, []string{"api", "main"}) {
		t.Fatalf("read back %+v %v", recs, err)
	}
	// a plain Put of the record keeps the seed state (the callers of Put do not carry it)
	r := recs[0]
	r.Seed, r.Layout, r.Agents = "", 0, nil
	r.State = "stopped"
	if err := s2.PutWorkspace(ctx, r); err != nil {
		t.Fatal(err)
	}
	recs, _ = s2.WorkspaceRecords()
	if recs[0].Seed != "done" || recs[0].State != "stopped" || len(recs[0].Agents) != 2 {
		t.Errorf("a Put lost the seed state: %+v", recs[0])
	}
	for name, bad := range map[string]func() error{
		"a word":                  func() error { return s2.SetWorkspaceSeed(ctx, wsA, "half", 0, nil) },
		"a layout 3":              func() error { return s2.SetWorkspaceSeed(ctx, wsA, "done", 3, nil) },
		"agents in layout 1":      func() error { return s2.SetWorkspaceSeed(ctx, wsA, "done", 0, []string{"main"}) },
		"an agent that is a path": func() error { return s2.SetWorkspaceSeed(ctx, wsA, "done", 2, []string{"../x"}) },
		"a duplicate":             func() error { return s2.SetWorkspaceSeed(ctx, wsA, "done", 2, []string{"a", "a"}) },
		"no seed":                 func() error { return s2.SetWorkspaceSeed(ctx, wsA, "", 2, nil) },
		"done back to copying":    func() error { return s2.SetWorkspaceSeed(ctx, wsA, "copying", 2, nil) },
		"an unknown record":       func() error { return s2.SetWorkspaceSeed(ctx, wsB, "copying", 2, nil) },
	} {
		if bad() == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// an unbound record has no seed
	if err := s2.PutWorkspace(ctx, wsRec(wsB)); err != nil {
		t.Fatal(err)
	}
	if s2.SetWorkspaceSeed(ctx, wsB, "copying", 0, nil) == nil {
		t.Error("an unbound record seeded")
	}
	// the reader refuses a file the writer never makes
	s2.Close()
	p := filepath.Join(dir, WorkspacesFileName)
	raw, _ = os.ReadFile(p)
	for _, edit := range [][2]string{{`"seed":"done"`, `"seed":"half"`}, {`"layout":2`, `"layout":1`}, {`"agents":["api","main"]`, `"agents":["main","api"]`}, {`"seed":"done",`, ``}} {
		_ = os.WriteFile(p, []byte(strings.Replace(string(raw), edit[0], edit[1], 1)), 0o600)
		s3, err := Open(dir, clockAt(time.Now()))
		if err == nil {
			if _, err := s3.WorkspaceRecords(); err == nil {
				t.Errorf("%s read", edit[1])
			}
			s3.Close()
		}
	}
}
