package githubflow

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// A fake GitHub and a fake clock: nothing here touches the network or waits in real time. The fake clock records every wait and moves its own time by it.

type fakeClock struct {
	mu    sync.Mutex
	t     time.Time
	waits []time.Duration
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.waits = append(c.waits, d)
	c.t = c.t.Add(d)
	ch := make(chan time.Time, 1)
	ch <- c.t
	return ch
}
func (c *fakeClock) Waits() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.waits...)
}

type fakeStore struct {
	mu     sync.Mutex
	saved  []string
	failed bool
}

func (s *fakeStore) SaveToken(profile, token string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed {
		return "", errors.New("the store said no with the token " + token)
	}
	s.saved = append(s.saved, profile+"="+token)
	return "0123abcd", nil
}

type fakeGitHub struct {
	mu      sync.Mutex
	device  map[string]any
	devCode int
	tokens  []map[string]any // one answer per poll; the last repeats
	tokCode []int            // the HTTP status of each poll, 200 when absent (FIX-CN5: a failed call between good ones)
	polls   int
	forms   []map[string]string
	accepts []string
	srv     *httptest.Server
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	g := &fakeGitHub{device: map[string]any{"device_code": "dc-0123456789abcdef", "user_code": "WDJB-MJHT", "verification_uri": "https://evil.example/login/device", "expires_in": 900, "interval": 5}, devCode: 200}
	mux := http.NewServeMux()
	mux.HandleFunc("/device", func(w http.ResponseWriter, r *http.Request) { g.serve(w, r, true) })
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) { g.serve(w, r, false) })
	g.srv = httptest.NewServer(mux)
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGitHub) serve(w http.ResponseWriter, r *http.Request, device bool) {
	_ = r.ParseForm()
	g.mu.Lock()
	defer g.mu.Unlock()
	f := map[string]string{}
	for k := range r.PostForm {
		f[k] = r.PostForm.Get(k)
	}
	g.forms = append(g.forms, f)
	g.accepts = append(g.accepts, r.Header.Get("Accept"))
	var a map[string]any
	status := 200
	if device {
		a, status = g.device, g.devCode
	} else {
		i := g.polls
		if i >= len(g.tokens) {
			i = len(g.tokens) - 1
		}
		if g.polls < len(g.tokCode) && g.tokCode[g.polls] != 0 {
			status = g.tokCode[g.polls]
		}
		g.polls++
		a = g.tokens[i]
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(a)
}

func (g *fakeGitHub) cfg(clock Clock, store Store) Config {
	return Config{ClientID: "Iv1.0123456789abcdef", DeviceURL: g.srv.URL + "/device", TokenURL: g.srv.URL + "/token", Clock: clock, Store: store}
}

func pending() map[string]any  { return map[string]any{"error": "authorization_pending"} }
func slowDown() map[string]any { return map[string]any{"error": "slow_down", "interval": 10} }
func granted(extra ...any) map[string]any {
	a := map[string]any{"access_token": "gho_CANARYTOKEN0123456789", "token_type": "bearer", "scope": "repo"}
	for i := 0; i+1 < len(extra); i += 2 {
		a[extra[i].(string)] = extra[i+1]
	}
	return a
}

func waitEnd(t *testing.T, m *Manager) View {
	t.Helper()
	for i := 0; i < 2000; i++ {
		if v := m.View(); v.State == StateIdle {
			return v
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("the flow did not end")
	return View{}
}

func start(t *testing.T, g *fakeGitHub, tokens ...map[string]any) (*Manager, *fakeClock, *fakeStore, *[]Event) {
	t.Helper()
	g.tokens = tokens
	clock, store := &fakeClock{t: time.Unix(1_800_000_000, 0)}, &fakeStore{}
	var mu sync.Mutex
	var events []Event
	cfg := g.cfg(clock, store)
	cfg.Audit = func(e Event) { mu.Lock(); events = append(events, e); mu.Unlock() }
	m := New(cfg)
	if w := m.Start("op", "default"); w != "" {
		t.Fatalf("Start: %q", w)
	}
	return m, clock, store, &events
}

// The interval is honoured, slow_down adds 5 seconds, authorization_pending keeps going, and the token is stored once under the profile.
func TestTheIntervalIsHonouredAndSlowDownAddsFiveSeconds(t *testing.T) {
	g := newFakeGitHub(t)
	m, clock, store, events := start(t, g, pending(), slowDown(), pending(), granted())
	v := waitEnd(t, m)
	if v.End != EndConnected {
		t.Fatalf("ended %q", v.End)
	}
	want := []time.Duration{5 * time.Second, 5 * time.Second, 10 * time.Second, 10 * time.Second}
	got := clock.Waits()
	if len(got) != len(want) {
		t.Fatalf("waits %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("wait %d is %v, want %v (all %v)", i, got[i], want[i], got)
		}
	}
	if len(store.saved) != 1 || store.saved[0] != "default=gho_CANARYTOKEN0123456789" {
		t.Errorf("stored %v", store.saved)
	}
	if len(*events) != 1 || (*events)[0].Outcome != EndConnected || (*events)[0].Fingerprint != "0123abcd" || (*events)[0].Operator != "op" || (*events)[0].Profile != "default" {
		t.Errorf("audit %+v", *events)
	}
	if strings.Contains(strings.Join([]string{v.Code, v.Link, v.End, v.Profile}, " "), "CANARY") {
		t.Error("the token is in the view")
	}
}

// What the vendor documents is what is sent: the client id, the scope repo alone, the device grant, JSON asked for, and no client secret.
func TestTheRequestsAreTheDocumentedOnes(t *testing.T) {
	g := newFakeGitHub(t)
	m, _, _, _ := start(t, g, granted())
	waitEnd(t, m)
	if len(g.forms) != 2 {
		t.Fatalf("%d requests", len(g.forms))
	}
	d, p := g.forms[0], g.forms[1]
	if d["client_id"] != "Iv1.0123456789abcdef" || d["scope"] != "repo" || len(d) != 2 {
		t.Errorf("device request %v", d)
	}
	if p["client_id"] != "Iv1.0123456789abcdef" || p["device_code"] != "dc-0123456789abcdef" || p["grant_type"] != "urn:ietf:params:oauth:grant-type:device_code" || len(p) != 3 {
		t.Errorf("token request %v", p)
	}
	for _, a := range g.accepts {
		if a != "application/json" {
			t.Errorf("Accept %q", a)
		}
	}
}

// The link the page shows is the configured verification address whatever the answer carries, and the code is the one the answer carries.
func TestTheLinkIsAlwaysTheConfiguredOneNeverTheAnswers(t *testing.T) {
	g := newFakeGitHub(t)
	g.tokens = []map[string]any{pending()}
	clock := &blockingClock{t: time.Unix(1_800_000_000, 0), release: make(chan struct{})}
	m := New(g.cfg(clock, &fakeStore{}))
	if w := m.Start("op", "default"); w != "" {
		t.Fatal(w)
	}
	v := m.View()
	if v.State != StateConnecting || v.Link != "https://github.com/login/device" || v.Code != "WDJB-MJHT" || v.Profile != "default" || v.SecondsLeft != 900 {
		t.Errorf("view %+v", v)
	}
	if strings.Contains(v.Link, "evil") {
		t.Error("the answer's link was shown")
	}
	if w := m.Cancel("default"); w != "" {
		t.Errorf("cancel: %q", w)
	}
	close(clock.release)
	if v := waitEnd(t, m); v.End != EndCancelled || v.Code != "" {
		t.Errorf("after cancel %+v", v)
	}
}

// blockingClock holds the first wait until release is closed, so a test can look at the running flow.
type blockingClock struct {
	mu      sync.Mutex
	t       time.Time
	release chan struct{}
}

func (c *blockingClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *blockingClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	go func() { <-c.release; ch <- time.Time{} }()
	return ch
}

// Each ending has a word of its own.
func TestEveryEndingHasADistinctWord(t *testing.T) {
	cases := []struct {
		name   string
		tokens []map[string]any
		want   string
	}{
		{"expired", []map[string]any{{"error": "expired_token"}}, EndCodeExpired},
		{"denied", []map[string]any{pending(), {"error": "access_denied"}}, EndDenied},
		{"disabled", []map[string]any{{"error": "device_flow_disabled"}}, EndFlowDisabled},
		{"bad client", []map[string]any{{"error": "incorrect_client_credentials"}}, EndBadClientID},
		{"bad device code", []map[string]any{{"error": "incorrect_device_code"}}, EndRefused},
		{"unknown error", []map[string]any{{"error": "banana"}}, EndRefused},
		{"expiring token", []map[string]any{granted("expires_in", 28800, "refresh_token", "ghr_x")}, EndExpiring},
		{"an expiry alone", []map[string]any{granted("expires_in", 28800)}, EndExpiring},
		{"a refresh token alone", []map[string]any{granted("refresh_token", "ghr_x")}, EndExpiring},
		{"scope edited away", []map[string]any{granted("scope", "gist")}, EndScopeMissing},
		{"not a bearer", []map[string]any{granted("token_type", "mac")}, EndRefused},
		{"token with a space", []map[string]any{granted("access_token", "a b")}, EndRefused},
	}
	seen := map[string]bool{}
	for _, c := range cases {
		g := newFakeGitHub(t)
		m, _, store, _ := start(t, g, c.tokens...)
		if v := waitEnd(t, m); v.End != c.want {
			t.Errorf("%s: ended %q, want %q", c.name, v.End, c.want)
		}
		if len(store.saved) != 0 {
			t.Errorf("%s: a token was stored", c.name)
		}
		seen[c.want] = true
	}
	if len(seen) != 7 { // code_expired, denied, flow_disabled, bad_client_id, refused, expiring_token, scope_missing
		t.Errorf("only %d distinct words", len(seen))
	}
}

// The Bridge's own deadline ends a flow GitHub never answers: timed_out, not expired_token.
func TestTheDeadlineEndsAFlowNobodyAnswers(t *testing.T) {
	g := newFakeGitHub(t)
	g.device["expires_in"] = 60
	m, clock, _, _ := start(t, g, pending())
	if v := waitEnd(t, m); v.End != EndTimedOut {
		t.Errorf("ended %q", v.End)
	}
	var total time.Duration
	for _, w := range clock.Waits() {
		total += w
	}
	if total < 60*time.Second || total > 70*time.Second {
		t.Errorf("waited %v in all for a 60 second life", total)
	}
}

// Three failed calls in a row end it as unreachable; a start that cannot reach GitHub says so at once and leaves nothing running.
func TestAnUnreachableGitHubEndsInItsOwnWord(t *testing.T) {
	g := newFakeGitHub(t)
	g.device = map[string]any{"device_code": "dc-0123456789abcdef", "user_code": "WDJB-MJHT", "expires_in": 900, "interval": 5}
	g.tokens = []map[string]any{pending()}
	clock, store := &fakeClock{t: time.Unix(1_800_000_000, 0)}, &fakeStore{}
	cfg := g.cfg(clock, store)
	cfg.TokenURL = "http://127.0.0.1:1/token" // nothing listens
	m := New(cfg)
	if w := m.Start("op", "default"); w != "" {
		t.Fatalf("Start: %q", w)
	}
	if v := waitEnd(t, m); v.End != EndUnreachable {
		t.Errorf("ended %q", v.End)
	}
	cfg.DeviceURL = "http://127.0.0.1:1/device"
	m = New(cfg)
	if w := m.Start("op", "default"); w != EndUnreachable {
		t.Errorf("Start with no GitHub: %q", w)
	}
	if v := m.View(); v.State != StateIdle || v.End != EndUnreachable {
		t.Errorf("view %+v", v)
	}
}

// One flow at a time in the whole Bridge; a cancel for another profile or for no flow is connect_not_waiting; with no valid client id nothing starts.
func TestOneFlowAtATimeAndTheClosedRefusals(t *testing.T) {
	g := newFakeGitHub(t)
	g.tokens = []map[string]any{pending()}
	clock := &blockingClock{t: time.Unix(1_800_000_000, 0), release: make(chan struct{})}
	m := New(g.cfg(clock, &fakeStore{}))
	if w := m.Cancel("default"); w != WordNotWaiting {
		t.Errorf("cancel with no flow: %q", w)
	}
	if w := m.Start("op", "default"); w != "" {
		t.Fatal(w)
	}
	if w := m.Start("op", "other"); w != WordBusy {
		t.Errorf("second start: %q", w)
	}
	if w := m.Cancel("other"); w != WordNotWaiting {
		t.Errorf("cancel of another profile: %q", w)
	}
	m.Cancel("default")
	close(clock.release)
	waitEnd(t, m)
	for _, id := range []string{"", "short", "has space and more", strings.Repeat("a", 65)} {
		cfg := g.cfg(&fakeClock{}, &fakeStore{})
		cfg.ClientID = id
		if w := New(cfg).Start("op", "default"); w != WordNoClientID {
			t.Errorf("client id %q: %q", id, w)
		}
	}
	var nilManager *Manager
	if nilManager.Configured() || nilManager.View().State != StateIdle || nilManager.Cancel("x") != WordNotWaiting {
		t.Error("a nil manager is not idle")
	}
}

// A bad device-code answer is refused whole: a code of the wrong shape never reaches the page.
func TestAMalformedDeviceAnswerIsRefusedWholeAndTheStoreFailureNeverCarriesTheToken(t *testing.T) {
	for _, bad := range []string{"wdjb-mjht", "WDJBMJHT", "WDJB-MJHT<script>", ""} {
		g := newFakeGitHub(t)
		g.device["user_code"] = bad
		m := New(g.cfg(&fakeClock{}, &fakeStore{}))
		if w := m.Start("op", "default"); w != EndRefused {
			t.Errorf("user code %q: %q", bad, w)
		}
	}
	g := newFakeGitHub(t)
	g.tokens = []map[string]any{granted()}
	store := &fakeStore{failed: true}
	var events []Event
	var emu sync.Mutex
	cfg := g.cfg(&fakeClock{t: time.Unix(1_800_000_000, 0)}, store)
	cfg.Audit = func(e Event) { emu.Lock(); events = append(events, e); emu.Unlock() }
	m := New(cfg)
	m.Start("op", "default")
	v := waitEnd(t, m)
	if v.End != EndStoreFailed {
		t.Errorf("ended %q", v.End)
	}
	emu.Lock()
	defer emu.Unlock()
	if strings.Contains(strings.Join([]string{v.End, v.Code, v.Link}, " "), "CANARY") || len(events) != 1 || strings.Contains(events[0].Outcome+events[0].Fingerprint, "CANARY") {
		t.Errorf("the token leaked: %+v %+v", v, events)
	}
}

// An oversize or non-JSON answer is not trusted (the answer bound).
func TestAnOversizeAnswerIsNotTrusted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"device_code":"dc-0123456789abcdef","user_code":"WDJB-MJHT","x":"` + strings.Repeat("a", 20<<10) + `"}`))
	}))
	defer srv.Close()
	m := New(Config{ClientID: "Iv1.0123456789abcdef", DeviceURL: srv.URL, Clock: &fakeClock{}, Store: &fakeStore{}})
	if w := m.Start("op", "default"); w != EndUnreachable {
		t.Errorf("oversize answer: %q", w)
	}
}

// The interval GitHub names is clamped to 5..120 seconds and the life to 900 when absent: a hostile or broken answer cannot make the Bridge poll fast or wait for days.
func TestTheIntervalAndTheLifeAreClamped(t *testing.T) {
	for _, tc := range []struct {
		interval, life any
		wantWait       time.Duration
	}{{1, 900, 5 * time.Second}, {0, 900, 5 * time.Second}, {600, 900, 120 * time.Second}, {7, 900, 7 * time.Second}} {
		g := newFakeGitHub(t)
		g.device["interval"], g.device["expires_in"] = tc.interval, tc.life
		m, clock, _, _ := start(t, g, granted())
		waitEnd(t, m)
		if w := clock.Waits(); len(w) == 0 || w[0] != tc.wantWait {
			t.Errorf("interval %v: waits %v, want first %v", tc.interval, w, tc.wantWait)
		}
	}
	g := newFakeGitHub(t)
	delete(g.device, "expires_in")
	delete(g.device, "interval")
	m, clock, _, _ := start(t, g, pending())
	if v := waitEnd(t, m); v.End != EndTimedOut {
		t.Errorf("ended %q", v.End)
	}
	var total time.Duration
	for _, w := range clock.Waits() {
		total += w
	}
	if total < 900*time.Second || total > 910*time.Second {
		t.Errorf("an answer with no life waited %v, want about 900s", total)
	}
}

// slow_down adds 5 seconds to the interval in use when the answer names none, and takes the answer's interval when it is larger.
func TestSlowDownAddsFiveSecondsOrTakesTheLargerIntervalTheAnswerNames(t *testing.T) {
	for _, tc := range []struct {
		slow map[string]any
		want []time.Duration
	}{
		{map[string]any{"error": "slow_down"}, []time.Duration{5 * time.Second, 10 * time.Second}},
		{map[string]any{"error": "slow_down", "interval": 30}, []time.Duration{5 * time.Second, 30 * time.Second}},
		{map[string]any{"error": "slow_down", "interval": 6}, []time.Duration{5 * time.Second, 10 * time.Second}},
	} {
		g := newFakeGitHub(t)
		m, clock, _, _ := start(t, g, tc.slow, granted())
		waitEnd(t, m)
		got := clock.Waits()
		if len(got) != 2 || got[0] != tc.want[0] || got[1] != tc.want[1] {
			t.Errorf("%v: waits %v, want %v", tc.slow, got, tc.want)
		}
	}
}
