package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-029 A1 (D39), slice S1: with no acl.sessions the Bridge admits a session by its LIVE directory under an
// allowed root, per call, from native data. These tests are the negative tests of the security-critical slice
// and use fakes only: a fake OpenCode over httptest, a fake session locker, temp directories.

type rootUpstream struct {
	mu       sync.Mutex
	sessions map[string]opencode.Session
	gets     []string
	lists    int
	posts    int
}

func (u *rootUpstream) set(s opencode.Session) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.sessions[s.ID] = s
}

func (u *rootUpstream) getCalls() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.gets...)
}

func (u *rootUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	defer u.mu.Unlock()
	switch {
	case r.URL.Path == "/session" && r.Method == "GET":
		u.lists++
		out := make([]opencode.Session, 0, len(u.sessions))
		for _, s := range u.sessions {
			out = append(out, s)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		_ = json.NewEncoder(w).Encode(out)
	case r.URL.Path == "/session/status":
		_, _ = w.Write([]byte(`{}`))
	case r.URL.Path == "/permission":
		_, _ = w.Write([]byte(`[]`))
	case strings.HasSuffix(r.URL.Path, "/prompt_async"):
		u.posts++
		w.WriteHeader(204)
	case strings.HasSuffix(r.URL.Path, "/message"):
		_, _ = w.Write([]byte(`[]`))
	case strings.HasPrefix(r.URL.Path, "/session/") && r.Method == "GET":
		id := strings.TrimPrefix(r.URL.Path, "/session/")
		u.gets = append(u.gets, id)
		s, ok := u.sessions[id]
		if !ok {
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(s)
	default:
		http.Error(w, "unexpected endpoint "+r.Method+" "+r.URL.Path, 404)
	}
}

func newRootServer(t *testing.T) (*Server, *rootUpstream, string, string) {
	t.Helper()
	root, outside := t.TempDir(), t.TempDir()
	u := &rootUpstream{sessions: map[string]opencode.Session{}}
	ts := httptest.NewServer(u)
	t.Cleanup(ts.Close)
	c, err := opencode.New(ts.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := security.NewRootAdmitting([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	return &Server{Client: c, Policy: p, ReadOnly: true}, u, root, outside
}

func forbidden(err error) bool { return err != nil && envelope(err).Code == "FORBIDDEN" }

func TestRootModeAuthorizesBySessionDirectoryPerCall(t *testing.T) {
	s, u, root, outside := newRootServer(t)
	u.set(opencode.Session{ID: "ses_in", Directory: root})
	u.set(opencode.Session{ID: "ses_out", Directory: outside})
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	u.set(opencode.Session{ID: "ses_link", Directory: link})
	u.set(opencode.Session{ID: "ses_rel", Directory: "relative/dir"})
	ctx := context.Background()
	if _, _, err := s.authorized(ctx, "ses_in"); err != nil {
		t.Fatalf("a session under the root was refused: %v", err)
	}
	for _, id := range []string{"ses_out", "ses_link", "ses_rel"} {
		if _, _, err := s.authorized(ctx, id); !forbidden(err) {
			t.Errorf("%s was not refused with FORBIDDEN: %v", id, err)
		}
	}
	if _, _, err := s.authorized(ctx, "ses_unknown"); err == nil || envelope(err).Code != "NOT_FOUND" {
		t.Errorf("an unknown session must stay NOT_FOUND: %v", err)
	}
	// the live directory moves out of the root: the next call must refuse, nothing is remembered
	u.set(opencode.Session{ID: "ses_in", Directory: outside})
	if _, _, err := s.authorized(ctx, "ses_in"); !forbidden(err) {
		t.Fatalf("an admission was cached across calls: the directory moved out and the session was still admitted: %v", err)
	}
	u.set(opencode.Session{ID: "ses_in", Directory: root})
	if _, _, err := s.authorized(ctx, "ses_in"); err != nil {
		t.Fatalf("a session back under the root must be admitted again: %v", err)
	}
}

func TestRootModeRefusesAReplacedRoot(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "ws")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	u := &rootUpstream{sessions: map[string]opencode.Session{"ses_in": {ID: "ses_in", Directory: root}}}
	ts := httptest.NewServer(u)
	defer ts.Close()
	c, _ := opencode.New(ts.URL, "", "")
	p, err := security.NewRootAdmitting([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Client: c, Policy: p, ReadOnly: true}
	if _, _, err := s.authorized(context.Background(), "ses_in"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, root+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.authorized(context.Background(), "ses_in"); !forbidden(err) {
		t.Fatalf("a replaced root was admitted: %v", err)
	}
}

// The H6 host: an explicit list keeps today's conjunction, and an unlisted session makes no native call at all.
func TestExplicitListIsUnchangedAtTheServer(t *testing.T) {
	s, u, root, _ := newRootServer(t)
	p, err := security.New([]string{root}, []string{"ses_listed"})
	if err != nil {
		t.Fatal(err)
	}
	s.Policy = p
	u.set(opencode.Session{ID: "ses_listed", Directory: root})
	u.set(opencode.Session{ID: "ses_unlisted", Directory: root})
	if _, _, err := s.authorized(context.Background(), "ses_listed"); err != nil {
		t.Fatal(err)
	}
	before := len(u.getCalls())
	if _, _, err := s.authorized(context.Background(), "ses_unlisted"); !forbidden(err) {
		t.Fatalf("an unlisted session was admitted in explicit mode: %v", err)
	}
	if len(u.getCalls()) != before {
		t.Error("an unlisted session in explicit mode must make no native call")
	}
	list, err := s.discover(context.Background())
	if err != nil || len(list) != 1 || list[0].NativeID != "ses_listed" {
		t.Fatalf("explicit discovery iterates the list only: %v %v", list, err)
	}
	if u.lists != 0 {
		t.Error("explicit discovery must not list the native sessions")
	}
}

func TestRootModeDiscoveryListsOnlySessionsUnderTheRoot(t *testing.T) {
	s, u, root, outside := newRootServer(t)
	sub := filepath.Join(root, "proj")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	u.set(opencode.Session{ID: "ses_b", Directory: sub})
	u.set(opencode.Session{ID: "ses_a", Directory: root})
	u.set(opencode.Session{ID: "ses_child", Directory: sub, ParentID: "ses_a"})
	u.set(opencode.Session{ID: "ses_out", Directory: outside})
	u.set(opencode.Session{ID: "ses_rel", Directory: "relative"})
	u.set(opencode.Session{ID: "not-a-session-id", Directory: root})
	u.set(opencode.Session{ID: "claudecode:00000000-0000-4000-8000-000000000000", Directory: root})
	list, err := s.discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, v := range list {
		ids = append(ids, v.NativeID)
	}
	if got := strings.Join(ids, ","); got != "ses_a,ses_b,ses_child" {
		t.Fatalf("discovered %s, want exactly the sessions under the root, sorted", got)
	}
	for _, v := range list {
		if v.NativeID == "ses_child" && v.ParentSessionID != "opencode:ses_a" {
			t.Errorf("a child under the root is independently authorized and keeps its parent link: %q", v.ParentSessionID)
		}
	}
	for _, id := range u.getCalls() {
		if id == "ses_out" || id == "ses_rel" || strings.HasPrefix(id, "claudecode") || id == "not-a-session-id" {
			t.Errorf("a per-session native call was made for %q, which cannot be admitted", id)
		}
	}
	// discovery is per call: a session that moved out disappears from the next listing
	u.set(opencode.Session{ID: "ses_b", Directory: outside})
	again, err := s.discover(context.Background())
	if err != nil || len(again) != 2 {
		t.Fatalf("a moved session must leave the listing: %v %v", again, err)
	}
	if u.lists != 2 {
		t.Errorf("each discovery lists the native sessions again: %d lists", u.lists)
	}
}

// The listing is revalidated at its end, like the explicit one: a session whose directory moved out of the root
// between the first check and the projection is dropped, never listed (the guard-window of discovery).
func TestRootModeDiscoveryRevalidatesBeforeProjecting(t *testing.T) {
	s, u, root, outside := newRootServer(t)
	sub := filepath.Join(root, "moves")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	u.set(opencode.Session{ID: "ses_stay", Directory: root})
	u.set(opencode.Session{ID: "ses_moves", Directory: sub})
	guardWindowHook = func() {
		// after the per-session authorization and before the final revalidation
		if err := os.Remove(sub); err != nil {
			t.Error(err)
			return
		}
		if err := os.Symlink(outside, sub); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { guardWindowHook = nil })
	list, err := s.discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].NativeID != "ses_stay" {
		t.Fatalf("a session that moved out during discovery was still listed: %+v", list)
	}
}

func TestRootModeDiscoveryFailsExplicitlyPastTheBound(t *testing.T) {
	s, u, root, _ := newRootServer(t)
	for i := 0; i <= 1000; i++ {
		u.set(opencode.Session{ID: fmt.Sprintf("ses_%05d", i), Directory: root})
	}
	list, err := s.discover(context.Background())
	if err == nil || envelope(err).Code != "INVALID_INPUT" || len(list) != 0 {
		t.Fatalf("1001 candidates must fail explicitly, never list a partial set: %d sessions, %v", len(list), err)
	}
	if n := len(u.getCalls()); n != 0 {
		t.Errorf("the bound is checked before any per-session call: %d calls", n)
	}
}

func TestRootCandidatesBoundary(t *testing.T) {
	s, _, root, outside := newRootServer(t)
	mk := func(n int, dir string) []opencode.Session {
		out := make([]opencode.Session, n)
		for i := range out {
			out[i] = opencode.Session{ID: fmt.Sprintf("ses_%05d", i), Directory: dir}
		}
		return out
	}
	if ids, err := s.rootCandidates(mk(1000, root)); err != nil || len(ids) != 1000 {
		t.Fatalf("exactly 1000 is the limit and must pass: %d %v", len(ids), err)
	}
	if _, err := s.rootCandidates(mk(1001, root)); err == nil || envelope(err).Code != "INVALID_INPUT" {
		t.Fatalf("1001 must fail explicitly: %v", err)
	}
	// sessions outside the root are not candidates, so they do not count against the bound
	if ids, err := s.rootCandidates(mk(5000, outside)); err != nil || len(ids) != 0 {
		t.Fatalf("outsiders are dropped before the bound: %d %v", len(ids), err)
	}
}

// ---- audit: the closed field admitted_by ---------------------------------------------------------------------

func TestAuditCarriesAdmittedByAndNoPath(t *testing.T) {
	buf := captureLog(t)
	client, f, bridge, _ := integration(t, true)
	seen := 0
	ctx := context.Background()
	// explicit list (the integration default): admitted_by=acl
	x, e := mcpclient.Call[execution.Execution](ctx, client, "send_prompt", PromptInput{"opencode:ses_existing", "first", "adm-key-1", "", "", 0, 0, false})
	if e != nil {
		t.Fatal(e)
	}
	want(t, lastAudit(t, buf, &seen), map[string]any{"outcome": "new", "accepted": true, "admitted_by": "acl", "execution_id": x.ID})
	awaitExecution(t, client, x.ID, "completed")

	// root admission: the same session, no list
	rp, err := security.NewRootAdmitting([]string{f.root})
	if err != nil {
		t.Fatal(err)
	}
	bridge.Policy = rp
	bridge.Locks = &fakeLocker{}
	y, e := mcpclient.Call[execution.Execution](ctx, client, "send_prompt", PromptInput{"opencode:ses_existing", "second", "adm-key-2", "", "", 0, 0, false})
	if e != nil {
		t.Fatal(e)
	}
	line := lastAudit(t, buf, &seen)
	want(t, line, map[string]any{"outcome": "new", "accepted": true, "admitted_by": "root", "execution_id": y.ID})
	awaitExecution(t, client, y.ID, "completed")
	// refused by the workspace rule: no admission rule is claimed
	bridge.Policy, _ = security.NewRootAdmitting([]string{t.TempDir()})
	invoke(t, client, "send_prompt", PromptInput{"opencode:ses_existing", "third", "adm-key-3", "", "", 0, 0, false}, true)
	want(t, lastAudit(t, buf, &seen), map[string]any{"outcome": "rejected", "error_code": "FORBIDDEN", "admitted_by": ""})

	log := buf.String()
	for _, secret := range []string{f.root, "adm-key-1", "adm-key-2", "adm-key-3", `"first"`, `"second"`} {
		if strings.Contains(log, secret) {
			t.Errorf("the audit log contains %q", secret)
		}
	}
}

// ---- writer ownership: one writer per session, taken at the first mutation --------------------------------

type fakeLocker struct {
	mu    sync.Mutex
	calls []string
	err   error
}

func (l *fakeLocker) Acquire(session string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, session)
	return l.err
}

func (l *fakeLocker) taken() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.calls...)
}

func TestRootModeTakesTheSessionLockBeforeTheFirstMutation(t *testing.T) {
	client, f, bridge, _ := integration(t, true)
	rp, err := security.NewRootAdmitting([]string{f.root})
	if err != nil {
		t.Fatal(err)
	}
	locker := &fakeLocker{}
	bridge.Policy, bridge.Locks = rp, locker
	ctx := context.Background()
	// reads take no lock
	if _, e := mcpclient.Call[Session](ctx, client, "get_session", SessionInput{"opencode:ses_existing"}); e != nil {
		t.Fatal(e)
	}
	if got := locker.taken(); len(got) != 0 {
		t.Fatalf("a read took a writer lock: %v", got)
	}
	x, e := mcpclient.Call[execution.Execution](ctx, client, "send_prompt", PromptInput{"opencode:ses_existing", "go", "lock-key-1", "", "", 0, 0, false})
	if e != nil {
		t.Fatal(e)
	}
	if got := locker.taken(); len(got) != 1 || got[0] != "ses_existing" {
		t.Fatalf("the first mutation must take the lock of its session: %v", got)
	}
	awaitExecution(t, client, x.ID, "completed")
}

func TestRootModeRefusesTheMutationWhenTheLockIsUnavailable(t *testing.T) {
	client, f, bridge, _ := integration(t, true)
	rp, _ := security.NewRootAdmitting([]string{f.root})
	bridge.Policy, bridge.Locks = rp, &fakeLocker{err: errors.New("writer ownership unavailable: held by another writer")}
	f.mu.Lock()
	before := f.posts
	f.mu.Unlock()
	invoke(t, client, "send_prompt", PromptInput{"opencode:ses_existing", "go", "lock-key-2", "", "", 0, 0, false}, true)
	f.mu.Lock()
	after := f.posts
	f.mu.Unlock()
	if after != before {
		t.Fatalf("a prompt reached the native session although another writer owns it (%d -> %d)", before, after)
	}
}

// A root-admission writer with no locker must fail closed: it can read, never write.
func TestRootModeWithoutALockerNeverMutates(t *testing.T) {
	client, f, bridge, _ := integration(t, true)
	rp, _ := security.NewRootAdmitting([]string{f.root})
	bridge.Policy, bridge.Locks = rp, nil
	f.mu.Lock()
	before := f.posts
	f.mu.Unlock()
	invoke(t, client, "send_prompt", PromptInput{"opencode:ses_existing", "go", "lock-key-3", "", "", 0, 0, false}, true)
	f.mu.Lock()
	after := f.posts
	f.mu.Unlock()
	if after != before {
		t.Fatal("a root-admission writer without session locks sent a prompt")
	}
	if _, e := mcpclient.Call[Session](context.Background(), client, "get_session", SessionInput{"opencode:ses_existing"}); e != nil {
		t.Fatalf("reads must keep working without a locker: %v", e)
	}
}

// In explicit mode ownership was taken for the whole list at start; the lazy locker is never consulted.
func TestExplicitModeNeverUsesTheLazyLocker(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	locker := &fakeLocker{}
	bridge.Locks = locker
	x, e := mcpclient.Call[execution.Execution](context.Background(), client, "send_prompt", PromptInput{"opencode:ses_existing", "go", "lock-key-4", "", "", 0, 0, false})
	if e != nil {
		t.Fatal(e)
	}
	if got := locker.taken(); len(got) != 0 {
		t.Fatalf("explicit mode consulted the lazy locker: %v", got)
	}
	awaitExecution(t, client, x.ID, "completed")
}

// ---- the dashboard copy of the policy ---------------------------------------------------------------------

func TestDashboardSourceKeepsRootAdmission(t *testing.T) {
	s, u, root, outside := newRootServer(t)
	u.set(opencode.Session{ID: "ses_in", Directory: root})
	u.set(opencode.Session{ID: "ses_out", Directory: outside})
	src := s.DashboardSource(nil)
	rows, err := src.Sessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	if strings.Join(ids, ",") != "ses_in" {
		t.Fatalf("the dashboard lists %v, want only the session under the root", ids)
	}
}
