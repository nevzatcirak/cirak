package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/githubflow"
	"github.com/nevzatcirak/cirak/internal/profiles"
)

// ADR-038 A4 CN5: the Bridge's half of the GitHub device flow, against a fake GitHub (an httptest server) and a clock that does not wait. The token is stored once as the profile's
// github_token and is in no response, no audit line and no page.

const ghCanary = "gho_CANARYcn5TOKEN0123456789"

// pacedClock answers the flow's waits at once and adds them to its fake time, but only for the first ghFreePolls of them; after that each wait is held until the token is
// released (gate) or the test ends (stop). Without the hold the flow polled in a tight loop while a test kept the token back, and its fake fifteen minutes ran out (FLAKE-CONNECT).
const ghFreePolls = 20

type pacedClock struct {
	mu   sync.Mutex
	t    time.Time
	n    int
	gate func() <-chan struct{}
	stop <-chan struct{}
}

func (c *pacedClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *pacedClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	c.n++
	held := c.n > ghFreePolls
	if !held {
		c.t = c.t.Add(d)
	}
	c.mu.Unlock()
	ch := make(chan time.Time, 1)
	if !held {
		ch <- time.Time{}
		return ch
	}
	go func() {
		select {
		case <-c.gate():
		case <-c.stop:
			return
		}
		ch <- time.Time{}
	}()
	return ch
}

type ghRig struct {
	*hpRig
	srv     *httptest.Server
	release chan struct{} // the token endpoint answers authorization_pending until this is closed, then grants
	mu      sync.Mutex
	calls   int
	audit   []profilesAudit
}

func newGHRig(t *testing.T, gate string, clientID string) *ghRig {
	t.Helper()
	r := &ghRig{hpRig: newHPRig(t, gate), release: make(chan struct{})}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.calls++
		r.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(req.URL.Path, "/device") {
			_, _ = w.Write([]byte(`{"device_code":"dc-0123456789abcdef","user_code":"WDJB-MJHT","verification_uri":"https://evil.example/device","expires_in":900,"interval":5}`))
			return
		}
		select {
		case <-r.heldUntil():
			_, _ = w.Write([]byte(`{"access_token":"` + ghCanary + `","token_type":"bearer","scope":"repo"}`))
		default:
			_, _ = w.Write([]byte(`{"error":"authorization_pending"}`))
		}
	}))
	t.Cleanup(r.srv.Close)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	r.svc.audit = func(a profilesAudit) { r.mu.Lock(); r.audit = append(r.audit, a); r.mu.Unlock() }
	r.svc.socketOn = true
	r.svc.github = githubflow.New(githubflow.Config{ClientID: clientID, DeviceURL: r.srv.URL + "/device", TokenURL: r.srv.URL + "/token", Clock: &pacedClock{t: time.Unix(1_800_000_000, 0), gate: r.heldUntil, stop: stop},
		Store: githubTokenStore{store: r.svc.store, gate: r.svc.ownerGate},
		Audit: func(e githubflow.Event) {
			r.svc.audit(profilesAudit{Operator: e.Operator, Profile: e.Profile, Secret: "github_token", Action: "connect_github", Outcome: e.Outcome, Fingerprint: e.Fingerprint})
		}})
	if _, err := r.svc.store.SetFields("default", 0, profiles.Fields{}); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *ghRig) heldUntil() <-chan struct{} { r.mu.Lock(); defer r.mu.Unlock(); return r.release }

func (r *ghRig) contacted() int { r.mu.Lock(); defer r.mu.Unlock(); return r.calls }

func (r *ghRig) waitIdle(t *testing.T) dashboard.ConnectFlow {
	t.Helper()
	for i := 0; i < 3000; i++ {
		m, err := r.svc.Profiles(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if m.GitHub.State == "idle" {
			return m.GitHub
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("the flow did not end")
	return dashboard.ConnectFlow{}
}

// page is the profile page as an operator: by default the one who started the flow (the socket's operator, "nevzatcirak").
func (r *ghRig) page(t *testing.T, as ...string) string {
	t.Helper()
	op := "nevzatcirak"
	if len(as) > 0 {
		op = as[0]
	}
	h := dashboard.NewHandlerOptions(dashboard.NullSource{}, nil, dashboard.Options{Profiles: r.svc, Label: "box", CodeToStarter: true})
	req := httptest.NewRequest(http.MethodGet, "/profiles/default", nil)
	req.Header.Set("X-Cirak-Operator", op)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Body.String()
}

func TestAGitHubConnectRunsEndToEndAndTheTokenIsStoredOnceAndNeverShown(t *testing.T) {
	r := newGHRig(t, "", "Iv1.0123456789abcdef")
	w := r.post("/profiles/default/connect/github", `{}`)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{}` {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	// the page shows the code and the CONFIGURED link, never the one the answer carried
	body := r.page(t)
	for _, want := range []string{"<code>WDJB-MJHT</code>", `href="https://github.com/login/device"`, `data-waiting="1"`, `id="pf-gh-cancel"`, "Open this link only if you pressed Connect just now"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(body, "evil.example") || strings.Contains(body, "pf-gh-go") {
		t.Error("the answer's link, or a Connect beside a running flow")
	}
	// D108 item 1: another operator reading the same page sees that a connection is in progress, and no code, no link, and not the starter's name
	other := r.page(t, "mallory")
	if strings.Contains(other, "WDJB-MJHT") || strings.Contains(other, "github.com/login/device") || strings.Contains(other, "nevzatcirak") || !strings.Contains(other, "started by another operator") {
		t.Errorf("another operator's page: code, link or the starter's name shown, or no sentence")
	}
	// one connect at a time, and a cancel of another profile finds nothing waiting
	if w := r.post("/profiles/default/connect/github", `{}`); w.Code != 409 || !strings.Contains(w.Body.String(), `"reason":"connect_busy"`) {
		t.Errorf("second start: %d %s", w.Code, w.Body.String())
	}
	r.mu.Lock()
	busy := false
	for _, a := range r.audit {
		busy = busy || (a.Outcome == "refused" && a.Reason == "connect_busy")
	}
	r.mu.Unlock()
	if !busy {
		t.Error("the refused second start is not in the audit")
	}
	if _, err := r.svc.store.SetFields("other", 0, profiles.Fields{}); err != nil {
		t.Fatal(err)
	}
	if w := r.post("/profiles/other/connect/github/cancel", `{}`); w.Code != 409 || !strings.Contains(w.Body.String(), `"reason":"connect_not_waiting"`) {
		t.Errorf("cancel of another profile: %d %s", w.Code, w.Body.String())
	}
	close(r.release)
	if end := r.waitIdle(t); end.End != "connected" || end.Profile != "default" {
		t.Fatalf("ended %+v", end)
	}
	p, err := r.svc.store.Get("default")
	if err != nil {
		t.Fatal(err)
	}
	var meta []string
	for _, s := range p.Secrets {
		meta = append(meta, s.Name)
	}
	if len(meta) != 1 || meta[0] != "github_token" {
		t.Fatalf("secrets %v", meta)
	}
	// the token is in no byte of the page, the audit or a response
	r.mu.Lock()
	audit, _ := json.Marshal(r.audit)
	r.mu.Unlock()
	after := r.page(t)
	for name, text := range map[string]string{"page": after, "audit": string(audit), "start answer": w.Body.String()} {
		if strings.Contains(text, ghCanary) || strings.Contains(text, "CANARYcn5") {
			t.Errorf("the token is in the %s", name)
		}
	}
	if !strings.Contains(after, ">connected<") || !strings.Contains(after, "Reconnect with a code") || strings.Contains(after, "WDJB") {
		t.Error("the page after the flow")
	}
	if !strings.Contains(string(audit), `"Outcome":"connected"`) || !strings.Contains(string(audit), `"Action":"connect_github"`) {
		t.Errorf("audit %s", audit)
	}
	// a second connect replaces the secret (version rises by one), it does not fail as "exists"
	before := p.Version
	r.mu.Lock()
	r.release = make(chan struct{})
	close(r.release)
	r.mu.Unlock()
	if w := r.post("/profiles/default/connect/github", `{}`); w.Code != 200 {
		t.Fatalf("second connect: %d %s", w.Code, w.Body.String())
	}
	if end := r.waitIdle(t); end.End != "connected" {
		t.Fatalf("second ended %+v", end)
	}
	if p2, _ := r.svc.store.Get("default"); p2.Version != before+1 {
		t.Errorf("version %d, want %d", p2.Version, before+1)
	}
}

func TestCancelEndsTheFlowAndStoresNothing(t *testing.T) {
	r := newGHRig(t, "", "Iv1.0123456789abcdef")
	if w := r.post("/profiles/default/connect/github", `{}`); w.Code != 200 {
		t.Fatalf("start: %d", w.Code)
	}
	if w := r.post("/profiles/default/connect/github/cancel", `{}`); w.Code != 200 {
		t.Fatalf("cancel: %d %s", w.Code, w.Body.String())
	}
	if end := r.waitIdle(t); end.End != "cancelled" {
		t.Errorf("ended %+v", end)
	}
	if p, _ := r.svc.store.Get("default"); len(p.Secrets) != 0 {
		t.Errorf("secrets %+v", p.Secrets)
	}
	if !strings.Contains(r.page(t), "Cancelled. Nothing was saved.") {
		t.Error("the page does not say it was cancelled")
	}
}

// Every refusal happens before GitHub is contacted, and says a closed word.
func TestConnectRefusalsNeverContactGitHub(t *testing.T) {
	for name, tc := range map[string]struct {
		gate, client, path, body, method string
		status                           int
		reason                           string
	}{
		"the same-user gate":  {"same_user", "Iv1.0123456789abcdef", "/profiles/default/connect/github", `{}`, "POST", 403, "same_user"},
		"unknown owner":       {"owner_unknown", "Iv1.0123456789abcdef", "/profiles/default/connect/github", `{}`, "POST", 403, "owner_unknown"},
		"no client id":        {"", "", "/profiles/default/connect/github", `{}`, "POST", 409, "no_client_id"},
		"a bad client id":     {"", "not an id!", "/profiles/default/connect/github", `{}`, "POST", 409, "no_client_id"},
		"a body with a key":   {"", "Iv1.0123456789abcdef", "/profiles/default/connect/github", `{"client_id":"x"}`, "POST", 400, "json"},
		"an empty body":       {"", "Iv1.0123456789abcdef", "/profiles/default/connect/github", ``, "POST", 400, "json"},
		"an unknown profile":  {"", "Iv1.0123456789abcdef", "/profiles/nobody/connect/github", `{}`, "POST", 404, "not_found"},
		"the Claude account":  {"", "Iv1.0123456789abcdef", "/profiles/default/connect/claude", `{}`, "POST", 404, "path"},
		"a code route":        {"", "Iv1.0123456789abcdef", "/profiles/default/connect/github/code", `{}`, "POST", 404, "path"},
		"the read":            {"", "Iv1.0123456789abcdef", "/profiles/default/connect/github", ``, "GET", 405, "method"},
		"cancel, none active": {"", "Iv1.0123456789abcdef", "/profiles/default/connect/github/cancel", `{}`, "POST", 409, "connect_not_waiting"},
	} {
		r := newGHRig(t, tc.gate, tc.client)
		var w *httptest.ResponseRecorder
		if tc.method == "GET" {
			req := httptest.NewRequest("GET", tc.path, nil)
			req.Header.Set("X-Cirak-Operator", "nevzatcirak")
			w = httptest.NewRecorder()
			r.svc.ServeHTTP(w, req)
		} else {
			w = r.post(tc.path, tc.body)
		}
		if w.Code != tc.status || !strings.Contains(w.Body.String(), `"reason":"`+tc.reason+`"`) {
			t.Errorf("%s: %d %s, want %d %s", name, w.Code, w.Body.String(), tc.status, tc.reason)
		}
		if r.contacted() != 0 {
			t.Errorf("%s: GitHub was contacted", name)
		}
	}
	// no operator header: refused before anything
	r := newGHRig(t, "", "Iv1.0123456789abcdef")
	if w := r.post("/profiles/default/connect/github", `{}`, func(q *http.Request) { q.Header.Del("X-Cirak-Operator") }); w.Code != 403 || r.contacted() != 0 {
		t.Errorf("no operator: %d", w.Code)
	}
}

// A deployment that became same-user while the operator typed the code fails closed at the write: nothing is stored.
func TestAGateThatClosesDuringTheFlowStoresNothing(t *testing.T) {
	r := newGHRig(t, "", "Iv1.0123456789abcdef")
	if w := r.post("/profiles/default/connect/github", `{}`); w.Code != 200 {
		t.Fatalf("start: %d", w.Code)
	}
	r.gate = "same_user"
	close(r.release)
	if end := r.waitIdle(t); end.End != "store_failed" {
		t.Errorf("ended %+v", end)
	}
	if p, _ := r.svc.store.Get("default"); len(p.Secrets) != 0 {
		t.Errorf("secrets %+v", p.Secrets)
	}
}

// The dashboard's source and the socket are two services of one process: they share one manager, so the page sees the flow the socket started.
func TestTheSourceAndTheSocketShareOneFlowPerStoreAndClientID(t *testing.T) {
	dir := t.TempDir()
	env := func(id string) func(string) string {
		return func(k string) string {
			switch k {
			case "CIRAK_WORKSPACE_STATE_DIR":
				return dir
			case "CIRAK_CONSOLE_GITHUB_CLIENT_ID":
				return id
			}
			return ""
		}
	}
	a, b := profilesServiceFromEnv(env("Iv1.0123456789abcdef")), profilesServiceFromEnv(env("Iv1.0123456789abcdef"))
	if a.github != b.github {
		t.Error("two services of one process have two managers")
	}
	if c := profilesServiceFromEnv(env("Iv1.fedcba9876543210")); c.github == a.github {
		t.Error("another client id shares the manager")
	}
	if d := profilesServiceFromEnv(func(k string) string {
		if k == "CIRAK_WORKSPACE_STATE_DIR" {
			return t.TempDir()
		}
		return ""
	}); d.github == a.github {
		t.Error("another store shares the manager")
	}
}

// FLAKE-CONNECT (task #2430): the fake clock used to answer every wait at once and add it to its time, so while a test held the token back the flow polled in a tight loop, a fake
// five seconds per poll, until its fifteen-minute life ended in the fake clock ("timed_out", about 180 polls). How fast the test thread got from the start to close(release)
// decided it; on a loaded runner the flow won. The clock now lets the first polls through, then holds each wait until the token is released: the flow cannot outrun the test.
func TestTheFlowDoesNotRunOutItsFakeLifeWhileTheTokenIsHeldBack(t *testing.T) {
	r := newGHRig(t, "", "Iv1.0123456789abcdef")
	if w := r.post("/profiles/default/connect/github", `{}`); w.Code != 200 {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	// wait until the flow has stopped polling (the clock holds it) or has ended; samples are of the state, not of time
	last, still := -1, 0
	for i := 0; i < 20000 && still < 25; i++ {
		m, err := r.svc.Profiles(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if m.GitHub.State == "idle" {
			t.Fatalf("the flow ended while the token was held back: %+v", m.GitHub)
		}
		if n := r.contacted(); n == last {
			still++
		} else {
			last, still = n, 0
		}
		time.Sleep(2 * time.Millisecond)
	}
	if still < 25 {
		t.Fatal("the flow never stopped polling while the token was held back")
	}
	if last > 100 {
		t.Errorf("the flow polled %d times with no answer: the fake clock would have run it out (900 s at 5 s per poll is 180)", last)
	}
	close(r.release)
	if end := r.waitIdle(t); end.End != "connected" {
		t.Fatalf("ended %+v", end)
	}
}
