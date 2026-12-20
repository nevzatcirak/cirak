package overlay

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// ADR-038 A1 section 2 (TW1): workspaces.json records the template version a workspace was made from, the options it chose, and "asks again" after an update that
// removed one. The file stays version 1: a record without the new keys is what every earlier file holds and reads as template version 1.

func TestARecordWithoutTemplateStateKeepsTheOldBytesAndReadsAsVersionOne(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutWorkspace(context.Background(), wsRec(wsA)); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	for _, k := range []string{"template_version", "options", "asks_again"} {
		if strings.Contains(string(raw), k) {
			t.Errorf("a record with no template state writes %q:\n%s", k, raw)
		}
	}
	got, err := s.WorkspaceRecords()
	if err != nil || len(got) != 1 || got[0].TemplateVersion != 0 || got[0].EffectiveTemplateVersion() != 1 || len(got[0].Options) != 0 || len(got[0].AsksAgain) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestTemplateVersionOptionsAndAsksAgainRoundTrip(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	r := wsRec(wsA)
	r.TemplateVersion = 3
	r.Options = []string{"toolchain:preset:go", "app:agent", "registry:own:r.example:5000/a/b", "egress:github.com"}
	if err := s.PutWorkspace(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s2.WorkspaceRecords()
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	if got[0].TemplateVersion != 3 || got[0].EffectiveTemplateVersion() != 3 {
		t.Fatalf("version %d", got[0].TemplateVersion)
	}
	if want := []string{"app:agent", "egress:github.com", "registry:own:r.example:5000/a/b", "toolchain:preset:go"}; !reflect.DeepEqual(got[0].Options, want) {
		t.Fatalf("options are stored sorted: %v", got[0].Options)
	}
}

func TestInvalidTemplateStateIsRefusedOnPutAndOnRead(t *testing.T) {
	ctx := context.Background()
	bad := map[string]func(*WorkspaceRecord){
		"negative version":       func(r *WorkspaceRecord) { r.TemplateVersion = -1 },
		"version over the bound": func(r *WorkspaceRecord) { r.TemplateVersion = 1000001 },
		"option without a kind":  func(r *WorkspaceRecord) { r.TemplateVersion = 1; r.Options = []string{"go"} },
		"option with a space":    func(r *WorkspaceRecord) { r.TemplateVersion = 1; r.Options = []string{"app:a b"} },
		"option with a newline":  func(r *WorkspaceRecord) { r.TemplateVersion = 1; r.Options = []string{"app:a\nb"} },
		"option upper case":      func(r *WorkspaceRecord) { r.TemplateVersion = 1; r.Options = []string{"App:agent"} },
		"option too long": func(r *WorkspaceRecord) {
			r.TemplateVersion = 1
			r.Options = []string{"egress:" + strings.Repeat("a", 250)}
		},
		"duplicate option": func(r *WorkspaceRecord) { r.TemplateVersion = 1; r.Options = []string{"app:agent", "app:agent"} },
		"too many options": func(r *WorkspaceRecord) {
			r.TemplateVersion = 1
			for i := 0; i < 129; i++ {
				r.Options = append(r.Options, "egress:h"+strings.Repeat("a", i%5)+string(rune('a'+i%26))+string(rune('a'+i/26))+".example")
			}
		},
		"asks again with a bad option": func(r *WorkspaceRecord) { r.TemplateVersion = 1; r.AsksAgain = []string{"x"} },
		"asks again duplicate":         func(r *WorkspaceRecord) { r.TemplateVersion = 1; r.AsksAgain = []string{"app:a", "app:a"} },
	}
	for name, mut := range bad {
		dir := newDir(t)
		s, err := Open(dir, clockAt(time.Now()))
		if err != nil {
			t.Fatal(err)
		}
		r := wsRec(wsA)
		mut(&r)
		if err := s.PutWorkspace(ctx, r); err == nil {
			t.Errorf("%s: put accepted", name)
		}
		if recs, _ := s.WorkspaceRecords(); len(recs) != 0 {
			t.Errorf("%s: a refused put changed the file", name)
		}
		s.Close()
	}
	// the same fields in a file on disk: refused as an invalid file, never an empty state
	for name, entry := range map[string]string{
		"version string":   `"template_version":"3"`,
		"version negative": `"template_version":-2`,
		"options not list": `"options":"app:agent"`,
		"options unsorted": `"options":["egress:b.example","egress:a.example"]`,
		"options dup":      `"options":["app:a","app:a"]`,
		"unknown key":      `"template_vers":1`,
		"duplicate key":    `"template_version":1,"template_version":1`,
	} {
		dir := newDir(t)
		s, err := Open(dir, clockAt(time.Now()))
		if err != nil {
			t.Fatal(err)
		}
		body := `{"version":1,"workspaces":[{"id":"` + wsA + `","template":"go-worker","root":"/srv/work/proj","worker":"w1","state":"running","created_at":"2026-12-12T09:00:00Z","updated_at":"2026-12-12T09:01:00Z","receipt":"",` + entry + `}]}`
		if err := os.WriteFile(filepath.Join(dir, WorkspacesFileName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if recs, err := s.WorkspaceRecords(); err == nil {
			t.Errorf("%s: read as %v", name, recs)
		}
		s.Close()
	}
}

func TestMarkAsksAgainRecordsTheRemovalAndChangesNothingElse(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r := wsRec(wsA)
	r.TemplateVersion = 2
	r.Options = []string{"app:agent", "app:code_server", "toolchain:preset:go"}
	if err := s.PutWorkspace(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkAsksAgain(ctx, wsA, []string{"toolchain:preset:go", "app:code_server"}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.WorkspaceRecords()
	g := got[0]
	if !reflect.DeepEqual(g.AsksAgain, []string{"app:code_server", "toolchain:preset:go"}) {
		t.Fatalf("asks again %v", g.AsksAgain)
	}
	// no automatic change: version, options, state, times stay as they were
	if g.TemplateVersion != 2 || !reflect.DeepEqual(g.Options, []string{"app:agent", "app:code_server", "toolchain:preset:go"}) || g.State != "running" || !g.UpdatedAt.Equal(r.UpdatedAt) {
		t.Fatalf("marking changed the record: %+v", g)
	}
	// marking is idempotent and replaces
	if err := s.MarkAsksAgain(ctx, wsA, []string{"app:code_server"}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.WorkspaceRecords()
	if !reflect.DeepEqual(got[0].AsksAgain, []string{"app:code_server"}) {
		t.Fatalf("%v", got[0].AsksAgain)
	}
	if err := s.MarkAsksAgain(ctx, wsB, []string{"app:agent"}); err == nil {
		t.Fatal("an unknown workspace was marked")
	}
	if err := s.MarkAsksAgain(ctx, "nope", []string{"app:agent"}); err == nil {
		t.Fatal("a bad ID was accepted")
	}
	if err := s.MarkAsksAgain(ctx, wsA, []string{"bad option"}); err == nil {
		t.Fatal("a bad option was accepted")
	}
}

func TestAcceptTemplateUpdateIsTheOnlyWayTheVersionMovesAndItClearsTheQuestion(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r := wsRec(wsA)
	r.TemplateVersion = 2
	r.Options = []string{"app:agent", "toolchain:preset:go"}
	r.AsksAgain = []string{"toolchain:preset:go"}
	if err := s.PutWorkspace(ctx, r); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		v    int
		opts []string
	}{"same version": {2, []string{"app:agent"}}, "older version": {1, []string{"app:agent"}}, "over the bound": {1000001, nil}, "bad option": {3, []string{"x y"}}} {
		if err := s.AcceptTemplateUpdate(ctx, wsA, c.v, c.opts); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	got, _ := s.WorkspaceRecords()
	if got[0].TemplateVersion != 2 || len(got[0].AsksAgain) != 1 {
		t.Fatalf("a refused accept changed the record: %+v", got[0])
	}
	if err := s.AcceptTemplateUpdate(ctx, wsA, 4, []string{"toolchain:preset:node", "app:agent"}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.WorkspaceRecords()
	g := got[0]
	if g.TemplateVersion != 4 || !reflect.DeepEqual(g.Options, []string{"app:agent", "toolchain:preset:node"}) || len(g.AsksAgain) != 0 || g.State != "running" || g.Template != "go-worker" {
		t.Fatalf("%+v", g)
	}
	if err := s.AcceptTemplateUpdate(ctx, wsB, 5, nil); err == nil {
		t.Fatal("an unknown workspace was updated")
	}
	// a record that had no recorded version is version 1: accepting version 2 is allowed, accepting 1 is not
	if err := s.PutWorkspace(ctx, wsRec(wsB)); err != nil {
		t.Fatal(err)
	}
	if err := s.AcceptTemplateUpdate(ctx, wsB, 1, nil); err == nil {
		t.Fatal("version 1 over an unrecorded version (1)")
	}
	if err := s.AcceptTemplateUpdate(ctx, wsB, 2, nil); err != nil {
		t.Fatal(err)
	}
}

func TestTemplateStateNeedsTheWriteRole(t *testing.T) {
	dir := newDir(t)
	rw, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if err := rw.PutWorkspace(context.Background(), wsRec(wsA)); err != nil {
		t.Fatal(err)
	}
	rw.Close()
	ro, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if ro.MarkAsksAgain(context.Background(), wsA, []string{"app:agent"}) == nil || ro.AcceptTemplateUpdate(context.Background(), wsA, 2, nil) == nil {
		t.Fatal("a read-only process changed the record")
	}
}

// P3 roll-up (#1393), review #1329 P3-4: what an update removed is something the workspace had chosen; an option it never chose cannot be marked to ask again.
func TestMarkAsksAgainOnlyMarksOptionsTheWorkspaceChose(t *testing.T) {
	s, err := Open(newDir(t), clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r := wsRec(wsA)
	r.Options = []string{"app:agent", "toolchain:preset:go"}
	if err := s.PutWorkspace(ctx, r); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"app:code_server"}, {"app:agent", "app:code_server"}} {
		if err := s.MarkAsksAgain(ctx, wsA, bad); err == nil {
			t.Errorf("%v: an option the workspace never chose was marked", bad)
		}
	}
	if got, _ := s.WorkspaceRecords(); len(got[0].AsksAgain) != 0 {
		t.Errorf("a refused mark changed the record: %v", got[0].AsksAgain)
	}
	if err := s.MarkAsksAgain(ctx, wsA, []string{"toolchain:preset:go", "app:agent"}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkAsksAgain(ctx, wsA, nil); err != nil {
		t.Errorf("clearing the mark: %v", err)
	}
}
