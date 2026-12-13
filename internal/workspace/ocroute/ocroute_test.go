package ocroute

import (
	"context"
	"errors"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 section 4.3: a session's workspace comes from the discovery of the workspaces the provider reports, never from a tool argument; a client per endpoint; a stopped
// workspace is listed from the last snapshot and never called natively.

const (
	wsA workspace.ID = "ws_abcdefghijklmnopqrstuvwxyz"
	wsB workspace.ID = "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"
	wsC workspace.ID = "ws_cccccccccccccccccccccccccc"
)

type fakeNative struct {
	name     string
	mu       sync.Mutex
	sessions []opencode.Session
	lists    int
	gets     []string
	block    bool // List waits for its context
	err      error
}

func (f *fakeNative) List(ctx context.Context) ([]opencode.Session, error) {
	f.mu.Lock()
	f.lists++
	b, e := f.block, f.err
	out := append([]opencode.Session(nil), f.sessions...)
	f.mu.Unlock()
	if b {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return out, e
}

func (f *fakeNative) Get(_ context.Context, id string) (opencode.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets = append(f.gets, id)
	for _, s := range f.sessions {
		if s.ID == id {
			return s, nil
		}
	}
	return opencode.Session{}, errors.New("not found")
}

func (f *fakeNative) calls() int { f.mu.Lock(); defer f.mu.Unlock(); return f.lists + len(f.gets) }

type fakeSource struct {
	mu        sync.Mutex
	ws        []workspace.Workspace
	listErr   error
	openErr   map[workspace.ID]error
	endpoints map[workspace.ID]workspace.Endpoint
	opened    []workspace.ID
}

func (s *fakeSource) List(context.Context) ([]workspace.Workspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]workspace.Workspace(nil), s.ws...), s.listErr
}

func (s *fakeSource) OpenCode(_ context.Context, id workspace.ID) (workspace.Endpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opened = append(s.opened, id)
	if e := s.openErr[id]; e != nil {
		return workspace.Endpoint{}, e
	}
	for _, w := range s.ws {
		if w.ID == id && w.Status != workspace.StatusRunning {
			return workspace.Endpoint{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonUnavailable}
		}
	}
	return s.endpoints[id], nil
}

func (s *fakeSource) setStatus(id workspace.ID, st workspace.Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.ws {
		if s.ws[i].ID == id {
			s.ws[i].Status = st
		}
	}
}

type env struct {
	src      *fakeSource
	natives  map[string]*fakeNative // by endpoint URL
	built    []string
	r        *Router
	mu       sync.Mutex
	buildErr error
}

func ses(id string) opencode.Session { return opencode.Session{ID: id, Directory: "/work"} }

func newEnv(t *testing.T, o Options) *env {
	t.Helper()
	e := &env{natives: map[string]*fakeNative{}}
	e.src = &fakeSource{
		ws: []workspace.Workspace{
			{ID: wsA, Kind: "docker", Status: workspace.StatusRunning},
			{ID: wsB, Kind: "docker", Status: workspace.StatusRunning},
		},
		endpoints: map[workspace.ID]workspace.Endpoint{
			wsA: {URL: "unix:///s/ws_a/opencode.sock", Credential: "/s/ws_a/opencode.password"},
			wsB: {URL: "unix:///s/ws_b/opencode.sock", Credential: "/s/ws_b/opencode.password"},
			wsC: {URL: "unix:///s/ws_c/opencode.sock", Credential: "/s/ws_c/opencode.password"},
		},
	}
	e.natives["unix:///s/ws_a/opencode.sock"] = &fakeNative{name: "A", sessions: []opencode.Session{ses("ses_a1"), ses("ses_a2")}}
	e.natives["unix:///s/ws_b/opencode.sock"] = &fakeNative{name: "B", sessions: []opencode.Session{ses("ses_b1")}}
	e.natives["unix:///s/ws_c/opencode.sock"] = &fakeNative{name: "C", sessions: []opencode.Session{ses("ses_c1")}}
	factory := func(ep workspace.Endpoint) (Native, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.built = append(e.built, ep.URL)
		if e.buildErr != nil {
			return nil, e.buildErr
		}
		n := e.natives[ep.URL]
		if n == nil {
			return nil, errors.New("no such endpoint")
		}
		return n, nil
	}
	if o.Deadline == 0 {
		o.Deadline = 2 * time.Second
	}
	e.r = New(e.src, factory, o)
	return e
}

func ids(d Discovery) []string {
	var out []string
	for _, l := range d.Sessions {
		out = append(out, string(l.Workspace)+"/"+l.Session.ID+"/"+l.State)
	}
	sort.Strings(out)
	return out
}

func wantErr(t *testing.T, err error, code, reason string) {
	t.Helper()
	var we *workspace.Error
	if !errors.As(err, &we) || we.Code != code || we.Reason != reason {
		t.Fatalf("want %s %s, got %v", code, reason, err)
	}
}

func TestASessionRoutesOnlyToTheEndpointOfTheWorkspaceThatOwnsIt(t *testing.T) {
	e := newEnv(t, Options{})
	ctx := context.Background()
	for sid, want := range map[string]struct {
		ws workspace.ID
		n  string
	}{"ses_a1": {wsA, "A"}, "ses_a2": {wsA, "A"}, "ses_b1": {wsB, "B"}} {
		n, ws, err := e.r.For(ctx, Request{Session: sid})
		if err != nil || ws != want.ws || n.(*fakeNative).name != want.n {
			t.Fatalf("%s: workspace %s client %v err %v", sid, ws, n, err)
		}
		got, err := n.Get(ctx, sid)
		if err != nil || got.ID != sid {
			t.Fatalf("%s: %v %v", sid, got, err)
		}
	}
	// the client of one workspace never saw a session of another
	for _, g := range e.natives["unix:///s/ws_b/opencode.sock"].gets {
		if g != "ses_b1" {
			t.Errorf("workspace B's client was asked for %s", g)
		}
	}
}

func TestToolArgumentsNeverChooseTheWorkspace(t *testing.T) {
	e := newEnv(t, Options{})
	ctx := context.Background()
	for _, args := range []map[string]string{
		{"workspace": string(wsB)}, {"workspace_id": string(wsB)}, {"workspaceID": string(wsB)}, {"directory": "/s/ws_b"}, {"endpoint": "unix:///s/ws_b/opencode.sock"}, {"WORKSPACE": string(wsB)},
	} {
		n, ws, err := e.r.For(ctx, Request{Session: "ses_a1", ToolArgs: args})
		if err != nil || ws != wsA || n.(*fakeNative).name != "A" {
			t.Fatalf("args %v routed to %s (%v) %v", args, ws, n, err)
		}
	}
	// and an argument cannot make an unknown session known
	if _, _, err := e.r.For(ctx, Request{Session: "ses_zzz", ToolArgs: map[string]string{"workspace": string(wsA)}}); err == nil {
		t.Fatal("a session no workspace listed was routed because of an argument")
	}
}

func TestAStoppedWorkspaceIsListedFromTheSnapshotAndNeverCalledNatively(t *testing.T) {
	e := newEnv(t, Options{})
	ctx := context.Background()
	d, err := e.r.Discover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(d); len(got) != 3 || got[0] != string(wsA)+"/ses_a1/running" {
		t.Fatalf("discovery %v", got)
	}
	a := e.natives["unix:///s/ws_a/opencode.sock"]
	before := a.calls()
	e.src.setStatus(wsA, workspace.StatusStopped)
	d, err = e.r.Discover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := ids(d)
	want := []string{string(wsA) + "/ses_a1/stopped", string(wsA) + "/ses_a2/stopped", string(wsB) + "/ses_b1/running"}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("discovery %v, want %v", got, want)
	}
	if a.calls() != before {
		t.Fatalf("the stopped workspace's client was called (%d -> %d)", before, a.calls())
	}
	// a session of the stopped workspace is refused, and the client is not called
	_, _, err = e.r.For(ctx, Request{Session: "ses_a1"})
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	if a.calls() != before {
		t.Fatalf("the stopped workspace's client was called by For (%d -> %d)", before, a.calls())
	}
	// stopped between the discovery and the call: the provider refuses the endpoint, so the client is not called either
	e.src.setStatus(wsA, workspace.StatusRunning)
	if _, _, err := e.r.For(ctx, Request{Session: "ses_a1"}); err != nil {
		t.Fatalf("running again: %v", err)
	}
	e.src.setStatus(wsA, workspace.StatusStopped)
	n0 := a.calls()
	_, _, err = e.r.For(ctx, Request{Session: "ses_a1"})
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	if a.calls() != n0 {
		t.Fatal("a workspace stopped after the discovery was called natively")
	}
}

func TestASessionIdInTwoWorkspacesIsRoutedToNeither(t *testing.T) {
	e := newEnv(t, Options{})
	b := e.natives["unix:///s/ws_b/opencode.sock"]
	b.sessions = append(b.sessions, ses("ses_a1"))
	ctx := context.Background()
	d, err := e.r.Discover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Ambiguous) != 1 || d.Ambiguous[0] != "ses_a1" {
		t.Fatalf("ambiguous %v", d.Ambiguous)
	}
	_, _, err = e.r.For(ctx, Request{Session: "ses_a1"})
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonSessionAmbiguous)
	if _, ws, err := e.r.For(ctx, Request{Session: "ses_a2"}); err != nil || ws != wsA {
		t.Fatalf("an unambiguous session: %s %v", ws, err)
	}
}

func TestAnUnknownOrMalformedSessionIsRefusedBeforeAnyClientExists(t *testing.T) {
	e := newEnv(t, Options{})
	ctx := context.Background()
	for _, sid := range []string{"", "ses_", "opencode:ses_a1", "../ses_a1", "ses_a1/../x", "ses_a1 ", "ses_a1\n", "SES_a1", "xyz_a1"} {
		_, _, err := e.r.For(ctx, Request{Session: sid})
		wantErr(t, err, workspace.CodeInvalid, workspace.ReasonInvalidSpec)
	}
	if len(e.built) != 0 {
		t.Fatalf("a client was built for a malformed id: %v", e.built)
	}
	_, _, err := e.r.For(ctx, Request{Session: "ses_nobody"})
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonSessionUnknown)
}

func TestOneClientPerEndpointIsBuiltOnceAndRebuiltWhenTheEndpointChanges(t *testing.T) {
	e := newEnv(t, Options{})
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		for _, sid := range []string{"ses_a1", "ses_a2", "ses_b1"} {
			if _, _, err := e.r.For(ctx, Request{Session: sid}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(e.built) != 2 {
		t.Fatalf("clients built: %v", e.built)
	}
	// the endpoint of A changes (a restart gave it a new socket): a new client
	e.src.endpoints[wsA] = workspace.Endpoint{URL: "unix:///s/ws_a2/opencode.sock", Credential: "/s/ws_a/opencode.password"}
	e.natives["unix:///s/ws_a2/opencode.sock"] = &fakeNative{name: "A2", sessions: []opencode.Session{ses("ses_a1")}}
	n, _, err := e.r.For(ctx, Request{Session: "ses_a1"})
	if err != nil || n.(*fakeNative).name != "A2" || len(e.built) != 3 {
		t.Fatalf("after the change: %v %v built %v", n, err, e.built)
	}
	// a factory that fails makes the workspace unavailable, not a panic and not another workspace's client
	e.buildErr = errors.New("boom /secret/path")
	e.src.endpoints[wsB] = workspace.Endpoint{URL: "unix:///s/ws_b3/opencode.sock"}
	_, _, err = e.r.For(ctx, Request{Session: "ses_b1"})
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	if err != nil && (len(err.Error()) > 60 || contains(err.Error(), "secret")) {
		t.Fatalf("the factory's text leaked: %v", err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestADiscoveryEndpointThatHangsOrFailsDoesNotStopTheOthersAndTheDiscoveryIsBounded(t *testing.T) {
	e := newEnv(t, Options{Deadline: 150 * time.Millisecond, MaxSessionsPerWorkspace: 1})
	e.natives["unix:///s/ws_a/opencode.sock"].block = true
	start := time.Now()
	d, err := e.r.Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("discovery took %v", time.Since(start))
	}
	if len(d.Unavailable) != 1 || d.Unavailable[0] != wsA {
		t.Fatalf("unavailable %v", d.Unavailable)
	}
	if got := ids(d); len(got) != 1 || got[0] != string(wsB)+"/ses_b1/running" {
		t.Fatalf("discovery %v", got)
	}
	// the per-workspace cap truncates and says so
	e2 := newEnv(t, Options{MaxSessionsPerWorkspace: 1})
	d2, err := e2.r.Discover(context.Background())
	if err != nil || !d2.Truncated || len(d2.Sessions) != 2 {
		t.Fatalf("capped %+v %v", d2, err)
	}
	// the workspace cap
	e3 := newEnv(t, Options{MaxWorkspaces: 1})
	d3, err := e3.r.Discover(context.Background())
	if err != nil || !d3.Truncated || len(d3.Sessions) != 2 {
		t.Fatalf("workspace cap %+v %v", d3, err)
	}
}

func TestOrphansAndSourceFailuresAreNeverRouted(t *testing.T) {
	e := newEnv(t, Options{})
	e.src.ws = append(e.src.ws, workspace.Workspace{ID: wsC, Kind: "docker", Status: workspace.StatusRunning, Orphaned: true}) // even one that looks running
	d, err := e.r.Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range d.Sessions {
		if l.Workspace == wsC {
			t.Fatalf("an orphan's session was listed: %+v", l)
		}
	}
	if _, _, err := e.r.For(context.Background(), Request{Session: "ses_c1"}); err == nil {
		t.Fatal("an orphan's session was routed")
	}
	// the provider's list cannot be read: nothing is routed, the closed reason comes through
	e.src.listErr = &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonUnavailable}
	_, err = e.r.Discover(context.Background())
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	// a workspace whose endpoint is refused is unavailable, the rest is listed
	e2 := newEnv(t, Options{})
	e2.src.openErr = map[workspace.ID]error{wsA: &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonUnavailable}}
	d2, err := e2.r.Discover(context.Background())
	if err != nil || len(d2.Unavailable) != 1 || d2.Unavailable[0] != wsA || len(d2.Sessions) != 1 {
		t.Fatalf("%+v %v", d2, err)
	}
}

// F5 (P3): the package comment no longer says it is a stub, and Discover's comment does not claim the host: it walks Source.List and nothing else.
func TestTheSourceCommentsAreTrue(t *testing.T) {
	b, err := os.ReadFile("ocroute.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if strings.Contains(s, "STUB") || strings.Contains(s, "no behaviour yet") {
		t.Error("ocroute.go still calls itself a stub")
	}
	i := strings.Index(s, "// Discover is")
	if i < 0 {
		t.Fatal("no Discover comment")
	}
	c := s[i:]
	c = c[:strings.Index(c, "\nfunc ")]
	if strings.Contains(c, "host's") {
		t.Errorf("Discover's comment still claims the host's sessions: %q", c)
	}
}
