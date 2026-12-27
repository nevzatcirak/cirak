package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// G2-CAT (task #2181, G2 of #2163): when the OpenCode listing cannot be read, list_catalog and list_sessions give what they can and say in a closed field which part is missing and why.
// An empty list with no such entry is a list that was read; a list that was not read never looks like one.

var apiProject = []CatalogProject{{Name: "api", State: "bound", Workspaces: []CatalogWorkspace{{Name: "main", State: "running", Agents: []CatalogAgent{{Name: "main", Directory: "/work/main"}}}}}}

func openCodeDown(w http.ResponseWriter, r *http.Request) bool {
	w.WriteHeader(http.StatusServiceUnavailable)
	return true
}

func wantUnavailable(t *testing.T, got []Unavailable, want ...Unavailable) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unavailable = %+v, want %+v", got, want)
	}
}

func TestCatalogWithOpenCodeDownGivesTheProjectsAndNamesTheMissingPart(t *testing.T) {
	e := newCatalogEnv(t, nil)
	e.s.Catalog.Projects = fakeProjectList{in: apiProject}
	e.hook = openCodeDown
	c, err := e.call(args{})
	if err != nil {
		t.Fatalf("the projects are not told when OpenCode is down: %v", err)
	}
	if len(c.Projects) != 1 || c.Projects[0].Name != "api" || len(c.Projects[0].Workspaces) != 1 {
		t.Fatalf("projects %+v", c.Projects)
	}
	if len(c.Sessions) != 0 || c.Sessions == nil {
		t.Fatalf("sessions %+v: want an empty list that is not null", c.Sessions)
	}
	wantUnavailable(t, c.Unavailable, Unavailable{PartOpenCodeSessions, ReasonUpstreamUnavailable})
	b, _ := json.Marshal(c)
	if !strings.Contains(string(b), `"unavailable":[{"part":"opencode_sessions","reason":"upstream_unavailable"}]`) {
		t.Fatalf("the answer on the wire: %s", b)
	}
}

func TestCatalogWithAHungOpenCodeAnswersWithinItsDeadlineAndSaysTimeout(t *testing.T) {
	old := catalogDeadline
	catalogDeadline = 500 * time.Millisecond
	t.Cleanup(func() { catalogDeadline = old })
	e := newCatalogEnv(t, nil)
	e.s.Catalog.Projects = fakeProjectList{in: apiProject}
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	e.hook = func(w http.ResponseWriter, r *http.Request) bool {
		select {
		case <-release:
		case <-r.Context().Done():
		}
		return true
	}
	start := time.Now()
	c, err := e.call(args{})
	if err != nil {
		t.Fatalf("a hung OpenCode fails the whole catalog: %v", err)
	}
	if time.Since(start) > 2*time.Second || len(c.Projects) != 1 {
		t.Fatalf("answered in %s with %+v", time.Since(start), c.Projects)
	}
	wantUnavailable(t, c.Unavailable, Unavailable{PartOpenCodeSessions, ReasonTimeout})
}

func TestCatalogHasNothingElseToGiveKeepsItsError(t *testing.T) {
	e := newCatalogEnv(t, nil) // no projects, no profiles
	e.hook = openCodeDown
	c, err := e.call(args{})
	if err == nil || envelope(err).Code != "UPSTREAM_FAILURE" || len(c.Sessions) != 0 {
		t.Fatalf("want UPSTREAM_FAILURE as before, got %+v / %v", c, err)
	}
}

func TestACatalogCallerThatGaveUpGetsItsErrorNotAnAnswerWithAMissingPart(t *testing.T) {
	e := newCatalogEnv(t, nil)
	e.s.Catalog.Projects = fakeProjectList{in: apiProject}
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	e.hook = func(w http.ResponseWriter, r *http.Request) bool {
		select {
		case <-release:
		case <-r.Context().Done():
		}
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if v, err := e.s.call(ctx, "list_catalog", args{}); err == nil {
		t.Fatalf("a caller that gave up got an answer: %+v", v)
	}
}

func TestACatalogThatWasReadHasNoUnavailableEntryEvenWhenEmpty(t *testing.T) {
	e := newCatalogEnv(t, nil)
	e.s.Catalog.Projects = fakeProjectList{in: apiProject}
	c := e.mustCall(args{})
	if c.Unavailable != nil || len(c.Sessions) == 0 {
		t.Fatalf("a healthy catalog: %+v", c)
	}
	b, _ := json.Marshal(c)
	if strings.Contains(string(b), "unavailable") {
		t.Fatalf("the field is on the wire of a healthy answer: %s", b)
	}
	// a filter that matches nothing is an empty list that was read
	c = e.mustCall(args{State: "waiting_for_permission", Root: "/nowhere"})
	if len(c.Sessions) != 0 || c.Unavailable != nil {
		t.Fatalf("an empty read: %+v", c)
	}
}

func TestCatalogFilteredByClaudecodeSaysTheHarnessIsNotListedHere(t *testing.T) {
	e := newCatalogEnv(t, nil)
	c := e.mustCall(args{HarnessName: "claudecode"})
	if len(c.Sessions) != 0 {
		t.Fatalf("sessions %v", ids(c))
	}
	wantUnavailable(t, c.Unavailable, Unavailable{PartClaudeSessions, ReasonNotListed})
	if c = e.mustCall(args{HarnessName: "opencode"}); c.Unavailable != nil || len(c.Sessions) == 0 {
		t.Fatalf("opencode filter: %+v", c)
	}
	// both at once: OpenCode down and the Claude filter, in a fixed order
	e.s.Catalog.Projects = fakeProjectList{in: apiProject}
	e.hook = openCodeDown
	c, err := e.call(args{HarnessName: "claudecode"})
	if err != nil {
		t.Fatal(err)
	}
	wantUnavailable(t, c.Unavailable, Unavailable{PartOpenCodeSessions, ReasonUpstreamUnavailable}, Unavailable{PartClaudeSessions, ReasonNotListed})
}

func TestListSessionsNamesTheOpenCodePartWhenItIsLeftOut(t *testing.T) {
	for hang, reason := range map[bool]string{true: ReasonTimeout, false: ReasonUpstreamUnavailable} {
		s := downServer(t, hang)
		enableClaude(t, s)
		out, err := s.call(context.Background(), "list_sessions", args{})
		if err != nil {
			t.Fatalf("hang=%v: %v", hang, err)
		}
		v := out.(Sessions)
		if len(v.Sessions) != 1 {
			t.Fatalf("hang=%v: %+v", hang, v.Sessions)
		}
		wantUnavailable(t, v.Unavailable, Unavailable{PartOpenCodeSessions, reason})
	}
}

func TestListSessionsThatWasReadHasNoUnavailableEntry(t *testing.T) {
	e := newDiscoveryEnv(t, false)
	out, err := e.s.call(context.Background(), "list_sessions", args{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), "unavailable") {
		t.Fatalf("a healthy list_sessions carries the field: %s", b)
	}
}

func TestListSessionsNamesTheClaudePartWhenItsDiscoveryFails(t *testing.T) {
	e := newDiscoveryEnv(t, false)
	dir := filepath.Join(e.root, "claudeproj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	id := claudecode.SessionPrefix + rootClaudeUUID
	base := newFakeClaude()
	base.sess = nil
	f := &fakeRootClaude{fakeClaude: base, admit: map[string]claudecode.Session{id: {ID: id, Root: dir}}, list: []claudecode.Session{{ID: id, Root: dir}}}
	e.s.Claude = f
	e.s.Policy.EnableClaudeRootAdmission()
	for err, reason := range map[error]string{claudecode.ErrBudget: ReasonTimeout, os.ErrInvalid: ReasonError} {
		f.listErr = err
		out, cerr := e.s.call(context.Background(), "list_sessions", args{})
		if cerr != nil {
			t.Fatal(cerr)
		}
		wantUnavailable(t, out.(Sessions).Unavailable, Unavailable{PartClaudeSessions, reason})
	}
	f.listErr = nil
	out, _ := e.s.call(context.Background(), "list_sessions", args{})
	if u := out.(Sessions).Unavailable; u != nil {
		t.Fatalf("a healthy discovery: %+v", u)
	}
}

// The words are closed: nothing of an upstream's text can reach the field.
func TestTheUnavailableWordsAreAClosedSet(t *testing.T) {
	parts := map[string]bool{PartOpenCodeSessions: true, PartClaudeSessions: true}
	reasons := map[string]bool{ReasonUpstreamUnavailable: true, ReasonTimeout: true, ReasonError: true, ReasonNotListed: true}
	for _, err := range []error{execution.Fail("UPSTREAM_FAILURE", "dial tcp 10.0.0.1:4096: secret-token-abc"), context.DeadlineExceeded, os.ErrInvalid, execution.Fail("UPSTREAM_TIMEOUT", "x")} {
		if r := openCodeReason(err); !reasons[r] {
			t.Errorf("reason %q of %v is outside the closed set", r, err)
		}
	}
	if !parts[PartOpenCodeSessions] || !parts[PartClaudeSessions] {
		t.Fatal("parts")
	}
}
