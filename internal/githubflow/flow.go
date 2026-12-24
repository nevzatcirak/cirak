// Package githubflow is the Bridge's own client of GitHub's OAuth device flow (ADR-038 A4 section 4, CN5, D100 item 2). It is a plain HTTPS client with a bounded response and
// a deadline on every call: no `gh`, no pty, no screen scraping. One flow runs at a time in the whole Bridge. The token goes from the vendor's answer to the profile store
// and nowhere else: it is in no response, no log line and no audit line, and the link the page shows is the configured verification address, never one taken from an answer.
package githubflow

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The vendor's documented addresses and values (docs.github.com, "Authorizing OAuth apps", read on 2026-12-24; ADR-038 A4 section 12). Tests point DeviceURL and TokenURL at a fake.
const (
	DeviceURL       = "https://github.com/login/device/code"
	TokenURL        = "https://github.com/login/oauth/access_token"
	VerificationURI = "https://github.com/login/device"
	// Scope is `repo` only: "Grants full access to public and private repositories including read and write access to code" (the scopes page). No read:org, gist or workflow.
	Scope     = "repo"
	grantType = "urn:ietf:params:oauth:grant-type:device_code"
)

// The closed words: the state while a flow runs, and how the last one ended. The page maps each to a sentence; nothing the vendor says reaches it.
const (
	StateIdle       = "idle"
	StateConnecting = "connecting"
	EndConnected    = "connected"      // the token is in the store
	EndDenied       = "denied"         // access_denied: the user pressed cancel at GitHub
	EndCodeExpired  = "code_expired"   // expired_token: the 15 minutes passed at GitHub
	EndTimedOut     = "timed_out"      // the Bridge's own deadline passed with no answer
	EndFlowDisabled = "flow_disabled"  // device_flow_disabled: the app's settings do not enable the device flow
	EndBadClientID  = "bad_client_id"  // incorrect_client_credentials
	EndUnreachable  = "unreachable"    // GitHub could not be reached, or answered nothing readable, three times running
	EndRefused      = "refused"        // any other answer
	EndExpiring     = "expiring_token" // the app issues expiring tokens; refreshing them is not built (CN7), so nothing is stored
	EndScopeMissing = "scope_missing"  // the approved token lacks `repo` (the user edited the scopes)
	EndStoreFailed  = "store_failed"   // the store refused the write
	EndCancelled    = "cancelled"      // the operator pressed Cancel
)

// The refusals of Start and Cancel.
const (
	WordBusy       = "connect_busy"        // one connect at a time in the whole Bridge
	WordNoClientID = "no_client_id"        // console.github_client_id is not set
	WordNotWaiting = "connect_not_waiting" // a cancel for a flow that is not the active one
)

// Clock is the time the flow reads and waits on; the tests give a fake one.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Store is what a finished flow needs: write the token as the profile's github_token (set, or replace when one is held) and say the fingerprint. The store's own checks
// (the same-user gate, the name, the value) stay the store's.
type Store interface {
	SaveToken(profile, token string) (fingerprint string, err error)
}

// Event is one line of audit: who started it, for which profile, and how it ended. Never a code, a link or a token.
type Event struct{ Operator, Profile, Outcome, Fingerprint string }

// Config is the flow's whole configuration. ClientID is public (not a secret): `console.github_client_id`.
type Config struct {
	ClientID  string
	DeviceURL string // default DeviceURL
	TokenURL  string // default TokenURL
	HTTP      *http.Client
	Clock     Clock
	Store     Store
	Audit     func(Event)
}

// View is what the page may know. The code is shown to the operator who pressed Connect, never logged; Link is always VerificationURI.
type View struct {
	Profile     string
	State       string // StateIdle or StateConnecting
	End         string // how the last flow ended, "" if none since the start of the Bridge
	Code        string
	Link        string
	SecondsLeft int
	Starter     string // who pressed Connect, while the flow runs (the page shows the code only to this operator)
}

// Manager runs at most one flow.
type Manager struct {
	cfg Config

	mu         sync.Mutex
	active     bool
	profile    string
	code       string
	expires    time.Time
	cancel     context.CancelFunc
	end        string
	endFor     string
	starter    string
	committing bool // the token is being written: a Cancel is too late and says so

	beforeStore func() // a test's hook: called after the answer is read and before the cancel check that guards the store write
}

var (
	clientIDShape = regexp.MustCompile(`^[A-Za-z0-9._-]{8,64}$`)
	userCodeShape = regexp.MustCompile(`^[A-Z0-9]{4}-[A-Z0-9]{4}$`)
	deviceShape   = regexp.MustCompile(`^[\x21-\x7e]{8,256}$`)
	tokenShape    = regexp.MustCompile(`^[\x21-\x7e]+$`)
)

const (
	answerMax        = 16 << 10
	callDeadline     = 15 * time.Second
	minInterval      = 5 * time.Second
	maxInterval      = 120 * time.Second
	defaultLife      = 900 * time.Second
	maxLife          = 1800 * time.Second
	slowDownAdds     = 5 * time.Second
	transientAllowed = 3
)

// ValidClientID is the shape of console.github_client_id: a public identifier, 8 to 64 of letters, digits, dot, underscore and dash.
func ValidClientID(s string) bool { return clientIDShape.MatchString(s) }

// New returns a manager. A configuration with no valid client id still works as a manager that refuses Start with WordNoClientID.
func New(cfg Config) *Manager {
	if cfg.DeviceURL == "" {
		cfg.DeviceURL = DeviceURL
	}
	if cfg.TokenURL == "" {
		cfg.TokenURL = TokenURL
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	if cfg.Clock == nil {
		cfg.Clock = realClock{}
	}
	return &Manager{cfg: cfg}
}

// Configured is whether a valid client id is set.
func (m *Manager) Configured() bool { return m != nil && ValidClientID(m.cfg.ClientID) }

// View is the state for the page. A nil manager is idle.
func (m *Manager) View() View {
	if m == nil {
		return View{State: StateIdle}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	v := View{State: StateIdle, End: m.end, Profile: m.endFor}
	if m.active {
		left := int(m.expires.Sub(m.cfg.Clock.Now()).Seconds())
		if left < 0 {
			left = 0
		}
		v.State, v.Profile, v.Code, v.Link, v.SecondsLeft, v.End, v.Starter = StateConnecting, m.profile, m.code, VerificationURI, left, "", m.starter
	}
	return v
}

// Start asks GitHub for a device code and begins polling. It returns "" on success, or the closed word of the refusal.
func (m *Manager) Start(operator, profile string) string {
	if !m.Configured() {
		return WordNoClientID
	}
	m.mu.Lock()
	if m.active {
		m.mu.Unlock()
		return WordBusy
	}
	m.active, m.profile, m.code, m.end, m.endFor, m.starter = true, profile, "", "", "", operator
	m.mu.Unlock()

	dev, word := m.deviceCode()
	if word != "" {
		m.finish(operator, profile, word, "")
		return word
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.code, m.expires, m.cancel = dev.userCode, m.cfg.Clock.Now().Add(dev.life), cancel
	m.mu.Unlock()
	go m.poll(ctx, operator, profile, dev)
	return ""
}

// Cancel ends the active flow of the profile; any other profile, or no flow, is WordNotWaiting.
func (m *Manager) Cancel(profile string) string {
	if m == nil {
		return WordNotWaiting
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.active || m.profile != profile || m.cancel == nil || m.committing {
		return WordNotWaiting
	}
	m.cancel()
	return ""
}

func (m *Manager) finish(operator, profile, word, fp string) {
	if m.cfg.Audit != nil { // before the state turns idle: whoever sees the end finds its line written
		m.cfg.Audit(Event{Operator: operator, Profile: profile, Outcome: word, Fingerprint: fp})
	}
	m.mu.Lock()
	if m.cancel != nil {
		m.cancel()
	}
	m.active, m.code, m.cancel, m.end, m.endFor, m.starter, m.committing = false, "", nil, word, profile, "", false
	m.mu.Unlock()
}

type device struct {
	device, userCode string
	interval, life   time.Duration
}

// post sends one form and reads one bounded JSON answer. ok is false on a transport error, a non-2xx status or an unreadable body.
func (m *Manager) post(ctx context.Context, to string, form url.Values) (map[string]any, bool) {
	ctx, cancel := context.WithTimeout(ctx, callDeadline)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, false
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := m.cfg.HTTP.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, answerMax+1))
	if err != nil || len(b) > answerMax || resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, false
	}
	var out map[string]any
	if json.Unmarshal(b, &out) != nil || out == nil {
		return nil, false
	}
	return out, true
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

func secs(m map[string]any, k string) time.Duration {
	f, _ := m[k].(float64)
	if f < 0 || f > 1e6 {
		return 0
	}
	return time.Duration(f) * time.Second
}

// errWord maps GitHub's documented error codes to the closed words; a code nobody knows is EndRefused.
func errWord(code string) string {
	switch code {
	case "access_denied":
		return EndDenied
	case "expired_token":
		return EndCodeExpired
	case "device_flow_disabled":
		return EndFlowDisabled
	case "incorrect_client_credentials":
		return EndBadClientID
	}
	return EndRefused
}

func (m *Manager) deviceCode() (device, string) {
	a, ok := m.post(context.Background(), m.cfg.DeviceURL, url.Values{"client_id": {m.cfg.ClientID}, "scope": {Scope}})
	if !ok {
		return device{}, EndUnreachable
	}
	if e := str(a, "error"); e != "" {
		return device{}, errWord(e)
	}
	d := device{device: str(a, "device_code"), userCode: str(a, "user_code"), interval: secs(a, "interval"), life: secs(a, "expires_in")}
	if !deviceShape.MatchString(d.device) || !userCodeShape.MatchString(d.userCode) {
		return device{}, EndRefused // the verification_uri of the answer is never read: the page shows the configured one
	}
	if d.interval < minInterval {
		d.interval = minInterval
	}
	if d.interval > maxInterval {
		d.interval = maxInterval
	}
	if d.life <= 0 {
		d.life = defaultLife
	}
	if d.life > maxLife {
		d.life = maxLife
	}
	return d, ""
}

// poll waits the interval, asks, and obeys the answer: authorization_pending keeps going, slow_down adds 5 seconds (or takes the larger interval GitHub names), and the
// documented errors end the flow in a word of their own. The token, once read, goes to the store and is dropped.
func (m *Manager) poll(ctx context.Context, operator, profile string, d device) {
	deadline := m.cfg.Clock.Now().Add(d.life)
	interval, transient := d.interval, 0
	for {
		select {
		case <-ctx.Done():
		case <-m.cfg.Clock.After(interval):
		}
		if ctx.Err() != nil {
			m.finish(operator, profile, EndCancelled, "")
			return
		}
		if !m.cfg.Clock.Now().Before(deadline) {
			m.finish(operator, profile, EndTimedOut, "")
			return
		}
		a, ok := m.post(ctx, m.cfg.TokenURL, url.Values{"client_id": {m.cfg.ClientID}, "device_code": {d.device}, "grant_type": {grantType}})
		if ctx.Err() != nil {
			m.finish(operator, profile, EndCancelled, "")
			return
		}
		if !ok {
			if transient++; transient >= transientAllowed {
				m.finish(operator, profile, EndUnreachable, "")
				return
			}
			continue
		}
		transient = 0
		switch e := str(a, "error"); e {
		case "":
			m.accept(ctx, operator, profile, a)
			return
		case "authorization_pending":
		case "slow_down":
			interval += slowDownAdds
			if n := secs(a, "interval"); n > interval {
				interval = n
			}
			if interval > maxInterval {
				interval = maxInterval
			}
		default:
			m.finish(operator, profile, errWord(e), "")
			return
		}
	}
}

// accept judges the answer and, only if every check passes, stores the token. The token is a Go string: it stays in memory (the response buffer, the parsed answer and this
// variable) until the garbage collector frees it, from GitHub's answer to the store write; nothing here pretends to clear it (ADR-038 A4 section 14, residual).
func (m *Manager) accept(ctx context.Context, operator, profile string, a map[string]any) {
	tok := str(a, "access_token")
	_, hasExpiry := a["expires_in"]
	_, hasRefresh := a["refresh_token"]
	_, hasRefreshExpiry := a["refresh_token_expires_in"]
	if m.beforeStore != nil {
		m.beforeStore()
	}
	switch {
	case len(tok) > 1024 || !tokenShape.MatchString(tok) || !strings.EqualFold(str(a, "token_type"), "bearer"):
		m.finish(operator, profile, EndRefused, "")
	case hasExpiry || hasRefresh || hasRefreshExpiry:
		// an expiring token is not stored: nothing refreshes it until CN7. The KEY is what counts, in any form (a string, zero, null, a huge number): the vendor said the token expires
		m.finish(operator, profile, EndExpiring, "")
	case !hasScope(str(a, "scope"), Scope):
		m.finish(operator, profile, EndScopeMissing, "")
	default:
		// the last word of a Cancel: under the lock Cancel also takes, either it already landed (nothing is stored) or from here on it is too late (committing)
		m.mu.Lock()
		if ctx.Err() != nil {
			m.mu.Unlock()
			m.finish(operator, profile, EndCancelled, "")
			return
		}
		m.committing = true
		m.mu.Unlock()
		fp, err := m.cfg.Store.SaveToken(profile, tok)
		if err != nil {
			m.finish(operator, profile, EndStoreFailed, "")
			return
		}
		m.finish(operator, profile, EndConnected, fp)
	}
}

func hasScope(list, want string) bool {
	for _, s := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' }) {
		if s == want {
			return true
		}
	}
	return false
}
