package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/audit"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/overlay"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-036 S1 against a FAKE OpenCode 1.19.x server. Nothing here is live.

// delLog orders the audit lines and the native requests of one test.
type delLog struct {
	mu sync.Mutex
	ev []string
}

func (l *delLog) add(s string) { l.mu.Lock(); l.ev = append(l.ev, s); l.mu.Unlock() }
func (l *delLog) events() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.ev...)
}

type delSess struct {
	dir, parent, title string
	busy, unfinished   bool
	unlisted           bool // never returned by GET /session (past the list limit, another project)
}

type delNative struct {
	t        *testing.T
	log      *delLog
	mu       sync.Mutex
	sess     map[string]*delSess
	perm     []string
	fail     map[string]bool
	kids     map[string][]string // a children override (a cycle)
	stale    map[string]string   // id -> directory still listed by GET /session after the delete (a cached copy)
	deleteAs string              // "" (remove the tree, true), "false", "hang", "404", "keep:<id>"
	reread   map[string]string   // id -> "500", "403" or "hang": how GET /session/<id> answers once a DELETE was made (the proof re-read)
	hook     func(method, path string)
	deletes  int
	lastDir  string
}

func (n *delNative) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n.log.add("native:" + r.Method + " " + r.URL.Path)
	n.mu.Lock()
	hook, failed := n.hook, n.fail[r.URL.Path]
	n.mu.Unlock()
	if hook != nil {
		hook(r.Method, r.URL.Path)
	}
	if failed {
		w.WriteHeader(500)
		return
	}
	if r.Method == http.MethodGet {
		n.mu.Lock()
		how := ""
		if n.deletes > 0 {
			how = n.reread[strings.TrimPrefix(r.URL.Path, "/session/")]
		}
		n.mu.Unlock()
		switch how {
		case "500", "403":
			code := 500
			if how == "403" {
				code = 403
			}
			w.WriteHeader(code)
			return
		case "hang":
			<-r.Context().Done()
			return
		}
	}
	if r.Method == http.MethodDelete {
		n.serveDelete(w, r)
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	p := r.URL.Path
	switch {
	case p == "/session/status":
		out := map[string]opencode.Status{}
		for id, s := range n.sess {
			if s.busy {
				out[id] = opencode.Status{Type: "busy"}
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	case p == "/permission":
		out := []opencode.Permission{}
		for _, id := range n.perm {
			out = append(out, opencode.Permission{SessionID: id})
		}
		_ = json.NewEncoder(w).Encode(out)
	case p == "/session":
		out := []opencode.Session{}
		for _, id := range n.sortedIDs() {
			if s := n.sess[id]; s != nil && !s.unlisted {
				out = append(out, opencode.Session{ID: id, Directory: s.dir, ParentID: s.parent, Title: s.title})
			}
		}
		for id, dir := range n.stale {
			if n.sess[id] == nil {
				out = append(out, opencode.Session{ID: id, Directory: dir})
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	case strings.HasSuffix(p, "/children"):
		id := strings.TrimSuffix(strings.TrimPrefix(p, "/session/"), "/children")
		out := []opencode.Session{}
		ids, override := n.kids[id]
		if !override {
			for _, c := range n.sortedIDs() {
				if n.sess[c].parent == id {
					ids = append(ids, c)
				}
			}
		}
		for _, c := range ids {
			if s := n.sess[c]; s != nil {
				out = append(out, opencode.Session{ID: c, Directory: s.dir, ParentID: s.parent})
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	case strings.HasSuffix(p, "/message"):
		id := strings.TrimSuffix(strings.TrimPrefix(p, "/session/"), "/message")
		msgs := []opencode.Message{}
		if s := n.sess[id]; s != nil && s.unfinished {
			a := opencode.Message{Parts: []json.RawMessage{}}
			a.Info.ID, a.Info.Role, a.Info.SessionID = "msg_unfinished", "assistant", id
			msgs = append(msgs, a)
		}
		_ = json.NewEncoder(w).Encode(msgs)
	case strings.HasPrefix(p, "/session/"):
		id := strings.TrimPrefix(p, "/session/")
		s, ok := n.sess[id]
		if !ok {
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(opencode.Session{ID: id, Directory: s.dir, ParentID: s.parent, Title: s.title})
	default:
		w.WriteHeader(404)
	}
}

func (n *delNative) serveDelete(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	n.deletes++
	n.lastDir = r.URL.Query().Get("directory")
	id := strings.TrimPrefix(r.URL.Path, "/session/")
	mode := n.deleteAs
	n.mu.Unlock()
	switch {
	case mode == "hang":
		<-r.Context().Done()
		return
	case mode == "404":
		w.WriteHeader(404)
		return
	}
	n.mu.Lock()
	keep := strings.TrimPrefix(mode, "keep:")
	for _, x := range n.treeLocked(id) {
		if x != keep || !strings.HasPrefix(mode, "keep:") {
			delete(n.sess, x)
		}
	}
	n.mu.Unlock()
	if mode == "false" {
		_, _ = w.Write([]byte(`false`))
		return
	}
	_, _ = w.Write([]byte(`true`))
}

func (n *delNative) treeLocked(id string) []string {
	out := []string{id}
	for i := 0; i < len(out) && i < 1000; i++ {
		for _, c := range n.sortedIDs() {
			if n.sess[c].parent == out[i] {
				out = append(out, c)
			}
		}
	}
	return out
}

func (n *delNative) sortedIDs() []string {
	ids := make([]string, 0, len(n.sess))
	for id := range n.sess {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (n *delNative) set(f func(n *delNative)) { n.mu.Lock(); f(n); n.mu.Unlock() }
func (n *delNative) deleteCount() int         { n.mu.Lock(); defer n.mu.Unlock(); return n.deletes }
func (n *delNative) exists(id string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.sess[id] != nil
}

// delAttempts is the attempt writer of the tests: it accepts exactly what the real writer accepts
// (audit.CheckForTesting), records the order against the native requests, and can fail or latch.
type delAttempts struct {
	log       *delLog
	mu        sync.Mutex
	latched   bool
	failPhase string // the phase whose write fails (and latches)
	lines     []audit.Fields
	phases    []string
}

func (a *delAttempts) Write(ctx context.Context, f audit.Fields) error {
	return a.WritePhase(ctx, audit.PhaseAttempt, f)
}

func (a *delAttempts) WritePhase(_ context.Context, phase string, f audit.Fields) error {
	if _, err := audit.CheckForTesting(phase, f); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.latched {
		return audit.ErrUnavailable
	}
	if a.failPhase == phase {
		a.latched = true
		return audit.ErrUnavailable
	}
	a.log.add("audit:" + phase + ":" + f["outcome"])
	cp := audit.Fields{}
	for k, v := range f {
		cp[k] = v
	}
	a.lines, a.phases = append(a.lines, cp), append(a.phases, phase)
	return nil
}

func (a *delAttempts) Unavailable() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.latched }

type delEnv struct {
	t        *testing.T
	s        *Server
	nat      *delNative
	log      *delLog
	att      *delAttempts
	dc       *DeleteConfig
	store    *overlay.Store
	policy   *security.Policy
	root     string // delete + archive, a Git top level
	noDel    string // archive only
	nonGit   string // delete + archive, NOT a Git top level (the live shape of PR #1005)
	clock    time.Time
	clockMu  sync.Mutex
	ovDir    string
	t0       time.Time
	keyCount int
}

func (e *delEnv) now() time.Time { e.clockMu.Lock(); defer e.clockMu.Unlock(); return e.clock }
func (e *delEnv) advance(d time.Duration) {
	e.clockMu.Lock()
	e.clock = e.clock.Add(d)
	e.clockMu.Unlock()
}

func newDelEnv(t *testing.T, mod func(*lifecycle.Config)) *delEnv {
	t.Helper()
	canon := func(d string) string {
		r, err := filepath.EvalSymlinks(d)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	e := &delEnv{t: t, log: &delLog{}, t0: time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)}
	e.clock = e.t0
	e.root, e.noDel, e.nonGit = canon(t.TempDir()), canon(t.TempDir()), canon(t.TempDir())
	gitAt(t, e.root)
	gitAt(t, e.noDel)
	e.nat = &delNative{t: t, log: e.log, fail: map[string]bool{}, kids: map[string][]string{}, stale: map[string]string{}, sess: map[string]*delSess{
		"ses_d1": {dir: e.root, title: "secret title one"}, "ses_d1c": {dir: e.root, parent: "ses_d1"}, "ses_d1g": {dir: e.root, parent: "ses_d1c"},
		"ses_d2": {dir: e.root, title: "two"}, "ses_d3": {dir: e.root}, "ses_d4": {dir: e.root}, "ses_d5": {dir: e.root}, "ses_d6": {dir: e.root},
		"ses_nodel": {dir: e.noDel}, "ses_nongit": {dir: e.nonGit},
	}}
	upstream := httptest.NewServer(e.nat)
	t.Cleanup(upstream.Close)
	client, err := opencode.New(upstream.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	cfg := &lifecycle.Config{Roots: []lifecycle.Root{
		{Path: e.root, Modes: []string{lifecycle.ModeArchive, lifecycle.ModeDelete}, MaxSessions: 9},
		{Path: e.noDel, Modes: []string{lifecycle.ModeArchive}, MaxSessions: 9},
		{Path: e.nonGit, Modes: []string{lifecycle.ModeArchive, lifecycle.ModeDelete}, MaxSessions: 9},
	}, CreatePerHour: 5, ArchivePerHour: 5, MaxTotalSessions: 9, DeletePerHour: 20, DeleteMinArchivedHours: 24}
	if mod != nil {
		mod(cfg)
	}
	e.ovDir = filepath.Join(t.TempDir(), "ov")
	_ = os.Mkdir(e.ovDir, 0o700)
	store, err := overlay.Open(e.ovDir, overlay.Options{Writer: true, Now: e.now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	e.store = store
	e.att = &delAttempts{log: e.log}
	dc, err := NewDeleteConfig(cfg, store, e.att)
	if err != nil {
		t.Fatal(err)
	}
	dc.now = e.now
	e.dc = dc
	e.policy, err = security.NewRootAdmitting([]string{e.root, e.noDel, e.nonGit})
	if err != nil {
		t.Fatal(err)
	}
	runs := execution.NewWithTiming(client, 3*time.Second, 5*time.Millisecond)
	t.Cleanup(runs.Close)
	runs.SetAttemptWriter(e.att)
	roots, err := security.NewLifecycleRoots([]string{e.root, e.noDel, e.nonGit})
	if err != nil {
		t.Fatal(err)
	}
	e.s = &Server{Client: client, Runs: runs, Policy: e.policy, Delete: dc, Catalog: &CatalogConfig{Roots: roots, Overlay: store}}
	t.Cleanup(func() {
		deleteHook = nil
		deleteBudget = 10 * time.Second
		previewBudget = 2 * time.Second
		deleteWriteBound = 30 * time.Second
	})
	return e
}

// archiveAt overlay-archives ids at the current fake time (no native call; the overlay is Bridge state).
func (e *delEnv) archiveAt(ids ...string) {
	e.t.Helper()
	for _, id := range ids {
		if _, _, err := e.store.Archive(context.Background(), "opencode:"+id, "op"); err != nil {
			e.t.Fatal(err)
		}
	}
}

// ready is the state of an eligible session: delete enabled at t0, archived at t0, 25 h later.
func (e *delEnv) ready(ids ...string) {
	e.t.Helper()
	if err := e.dc.Enable(context.Background()); err != nil {
		e.t.Fatal(err)
	}
	e.archiveAt(ids...)
	e.advance(25 * time.Hour)
}

func (e *delEnv) key() string { e.keyCount++; return fmt.Sprintf("key-%08d", e.keyCount) }

func (e *delEnv) del(id string, size int) (DeleteOutput, error) {
	return e.delArgs(args{SessionID: "opencode:" + id, ConfirmSessionID: "opencode:" + id, ConfirmTreeSize: size, IdempotencyKey: e.key()})
}

func (e *delEnv) delArgs(a args) (DeleteOutput, error) {
	e.t.Helper()
	if err := validateArgs("delete_session", a); err != nil {
		return DeleteOutput{}, err
	}
	v, err := e.s.call(context.Background(), "delete_session", a)
	if err != nil {
		return DeleteOutput{}, err
	}
	return v.(DeleteOutput), nil
}

func reasonOf(err error) string {
	if err == nil {
		return ""
	}
	return envelope(err).Reason
}

// wantNoDelete asserts a refused call: the code (and reason), zero DELETE, no tombstone, no reservation, no unit spent.
func (e *delEnv) wantNoDelete(err error, code, reason string, ids ...string) {
	e.t.Helper()
	if codeOf(err) != code || (reason != "" && reasonOf(err) != reason) {
		e.t.Fatalf("got %v (code %s reason %s), want %s %s", err, codeOf(err), reasonOf(err), code, reason)
	}
	if n := e.nat.deleteCount(); n != 0 {
		e.t.Fatalf("%d DELETE requests on a refused call", n)
	}
	for _, id := range ids {
		if e.store.Tombstoned("opencode:" + id) {
			e.t.Fatalf("a refused call tombstoned %s", id)
		}
		if e.s.Runs.LifecycleGuard(id) {
			e.t.Fatalf("the reservation of %s was not released", id)
		}
	}
	if u := e.dc.unitsUsed(); u != 0 {
		e.t.Fatalf("%d cap units kept by a refused call", u)
	}
}

func hasTool(t *testing.T, s *Server, name string) bool {
	t.Helper()
	if s.Token == "" {
		s.Token = strings.Repeat("t", 32)
	}
	ts := httptest.NewServer(s)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client, err := mcpConnect(ctx, ts.URL, s.Token)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		if tl.Name == name {
			return true
		}
	}
	return false
}

func (n *delNative) lastDeleteDirectory() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.lastDir
}
