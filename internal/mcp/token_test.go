package mcp

import (
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/oauthstore"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-039 S3, the HTTP side: POST /token through the real boundary and the real server, a real store in a private directory and a clock the test moves.

const RefreshGraceForTest = oauthstore.RefreshGrace

var tkVerifier = strings.Repeat("k", 43)

type tokFixture struct {
	*authFixture
	st     *oauthstore.Store
	dir    string
	az     *oauthstore.Authorizer
	cid    string
	secret string
	hc     *http.Client
	mu     sync.Mutex
	now    time.Time
}

func (f *tokFixture) clock() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now }
func (f *tokFixture) advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

func newTokFixture(t *testing.T, mode security.AuthMode) *tokFixture {
	t.Helper()
	f := &tokFixture{authFixture: newAuth(t, mode, staticToken), now: time.Now()}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := oauthstore.Open(filepath.Join(dir, "oauth.json"), []string{"operator"}, oauthstore.WithClock(f.clock))
	if err != nil {
		t.Fatal(err)
	}
	f.dir = dir
	f.cid, f.secret, err = st.CreateClient([]string{cbURL})
	if err != nil {
		t.Fatal(err)
	}
	f.st = st
	f.az = oauthstore.NewAuthorizer(st, oauthstore.AuthorizerConfig{Origin: f.ts.URL, Resource: f.ts.URL + "/mcp", Owner: "operator", Now: f.clock})
	f.s.OAuth = f.az
	c := f.ts.Client()
	if tr, ok := c.Transport.(*http.Transport); ok {
		tr.Proxy = nil
		tr.TLSClientConfig.MinVersion = tls.VersionTLS12
	}
	f.hc = &http.Client{Transport: c.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 10 * time.Second}
	return f
}

// consent runs /authorize and the pairing code and returns the authorization code.
func (f *tokFixture) consent(t *testing.T) string {
	t.Helper()
	q := url.Values{"response_type": {"code"}, "client_id": {f.cid}, "redirect_uri": {cbURL}, "code_challenge": {chal(tkVerifier)}, "code_challenge_method": {"S256"}, "resource": {f.ts.URL + "/mcp"}}
	status, _, page := f.raw(t, "GET", "/authorize?"+q.Encode(), nil, "")
	if status != 200 {
		t.Fatalf("authorize: %d", status)
	}
	rid, ft := consentFields(t, page)
	pc, err := f.az.Pair(rid)
	if err != nil {
		t.Fatal(err)
	}
	status, h, _ := f.raw(t, "POST", "/authorize", map[string]string{"Content-Type": formType}, formBody(rid, ft, pc))
	if status != 303 {
		t.Fatalf("approve: %d", status)
	}
	u, err := url.Parse(h.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("code")
}

func (f *tokFixture) raw(t *testing.T, method, path string, hdr map[string]string, body string) (int, http.Header, string) {
	t.Helper()
	req, _ := http.NewRequest(method, f.ts.URL+path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := f.hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, string(b)
}

// token posts a form to /token with the client's secret in the body (the default) and returns the status, the headers and the decoded JSON.
func (f *tokFixture) token(t *testing.T, form url.Values) (int, http.Header, map[string]any) {
	t.Helper()
	if form.Get("client_id") == "" && form.Get("client_secret") == "" {
		form.Set("client_id", f.cid)
		form.Set("client_secret", f.secret)
	}
	return f.tokenWith(t, nil, form.Encode())
}

func (f *tokFixture) tokenWith(t *testing.T, extra map[string]string, body string) (int, http.Header, map[string]any) {
	t.Helper()
	h := map[string]string{"Content-Type": formType}
	for k, v := range extra {
		h[k] = v
	}
	status, hd, b := f.raw(t, "POST", "/token", h, body)
	var out map[string]any
	if err := json.Unmarshal([]byte(b), &out); err != nil {
		t.Fatalf("not JSON (%d): %q", status, b)
	}
	return status, hd, out
}

func (f *tokFixture) codeForm(code string) url.Values {
	return url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {cbURL}, "code_verifier": {tkVerifier}, "resource": {f.ts.URL + "/mcp"}}
}

func (f *tokFixture) issue(t *testing.T) map[string]any {
	t.Helper()
	status, _, out := f.token(t, f.codeForm(f.consent(t)))
	if status != 200 {
		t.Fatalf("the exchange: %d %v", status, out)
	}
	return out
}

func refreshForm(rt string) url.Values {
	return url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}}
}

func TestTheCodeExchangeAndTheRefreshGiveTokensThatTheStoreKnows(t *testing.T) {
	f := newTokFixture(t, security.ModeBoth)
	status, h, out := f.token(t, f.codeForm(f.consent(t)))
	if status != 200 || h.Get("Content-Type") != "application/json" || h.Get("Cache-Control") != "no-store" || h.Get("Pragma") != "no-cache" {
		t.Fatalf("%d %v", status, h)
	}
	at, _ := out["access_token"].(string)
	rt, _ := out["refresh_token"].(string)
	exp, _ := out["expires_in"].(float64)
	if out["token_type"] != "Bearer" || !strings.HasPrefix(at, "cat_") || !strings.HasPrefix(rt, "crt_") || exp < 3500 || exp > 3600 || len(out) != 4 {
		t.Fatalf("the answer: %v", out)
	}
	if gi, err := f.st.Lookup(at); err != nil || gi.Owner != "operator" {
		t.Errorf("the access token: %+v %v", gi, err)
	}
	status, _, out2 := f.token(t, refreshForm(rt))
	if status != 200 || out2["refresh_token"] == rt || out2["access_token"] == at {
		t.Fatalf("the refresh: %d %v", status, out2)
	}
	// the present bearer token goes on working unchanged
	if code, _, _ := f.do(t, "POST", "/mcp", staticToken, "not json"); code != 400 {
		t.Errorf("the static token on /mcp in both mode: %d (400 is the unchanged answer to a bad body)", code)
	}
}

func TestACodeWorksOnceAndOnlyWithItsOwnVerifierRedirectAndResource(t *testing.T) {
	f := newTokFixture(t, security.ModeOAuth)
	for name, mut := range map[string]func(u url.Values){
		"another verifier": func(u url.Values) { u.Set("code_verifier", strings.Repeat("z", 43)) },
		"another redirect": func(u url.Values) { u.Set("redirect_uri", cbURL+"x") },
		"another resource": func(u url.Values) { u.Set("resource", "https://other.example/mcp") },
		"no resource":      func(u url.Values) { u.Del("resource") },
		"no verifier":      func(u url.Values) { u.Del("code_verifier") },
	} {
		code := f.consent(t)
		u := f.codeForm(code)
		mut(u)
		status, _, out := f.token(t, u)
		if status != 400 || out["error"] == nil || out["access_token"] != nil {
			t.Errorf("%s: %d %v", name, status, out)
		}
	}
	code := f.consent(t)
	if status, _, _ := f.token(t, f.codeForm(code)); status != 200 {
		t.Fatalf("the good exchange: %d", status)
	}
	if status, _, out := f.token(t, f.codeForm(code)); status != 400 || out["error"] != "invalid_grant" {
		t.Errorf("the code a second time: %d %v", status, out)
	}
	if gl, _ := f.st.List(); len(gl) != 1 {
		t.Errorf("%d grants for one good code", len(gl))
	}
}

func TestTheClientAuthenticatesByPostOrByBasicAndNeverByBoth(t *testing.T) {
	f := newTokFixture(t, security.ModeOAuth)
	basic := func(id, sec string) map[string]string {
		return map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(id)+":"+url.QueryEscape(sec)))}
	}
	if status, _, out := f.tokenWith(t, basic(f.cid, f.secret), f.codeForm(f.consent(t)).Encode()); status != 200 {
		t.Errorf("basic: %d %v", status, out)
	}
	status, h, out := f.tokenWith(t, basic(f.cid, "ccs_wrong"), f.codeForm(f.consent(t)).Encode())
	if status != 401 || out["error"] != "invalid_client" || !strings.HasPrefix(h.Get("WWW-Authenticate"), "Basic ") {
		t.Errorf("basic with a wrong secret: %d %v %q", status, out, h.Get("WWW-Authenticate"))
	}
	u := f.codeForm(f.consent(t))
	u.Set("client_secret", f.secret)
	if status, _, out := f.tokenWith(t, basic(f.cid, f.secret), u.Encode()); status != 400 || out["error"] != "invalid_request" {
		t.Errorf("both methods: %d %v", status, out)
	}
	u = f.codeForm(f.consent(t))
	u.Set("client_id", "cli_other")
	if status, _, out := f.tokenWith(t, basic(f.cid, f.secret), u.Encode()); status != 400 || out["error"] != "invalid_request" {
		t.Errorf("a body client_id that is not the Basic client: %d %v", status, out)
	}
	for name, hdr := range map[string]map[string]string{"bearer scheme": {"Authorization": "Bearer x"}, "not base64": {"Authorization": "Basic !!"}, "no colon": {"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte("nocolon"))}} {
		if status, _, out := f.tokenWith(t, hdr, f.codeForm(f.consent(t)).Encode()); status != 401 || out["error"] != "invalid_client" {
			t.Errorf("%s: %d %v", name, status, out)
		}
	}
	// no secret at all: a public client is not served
	status, _, out = f.tokenWith(t, nil, f.codeForm(f.consent(t)).Encode()+"&client_id="+f.cid)
	if status != 401 || out["error"] != "invalid_client" {
		t.Errorf("no secret: %d %v", status, out)
	}
}

func TestTheLostResponseAndTheConcurrentRefreshGetTheSameAnswerThroughHTTP(t *testing.T) {
	f := newTokFixture(t, security.ModeOAuth)
	first := f.issue(t)
	rt := first["refresh_token"].(string)
	_, _, a := f.token(t, refreshForm(rt))
	f.advance(RefreshGraceForTest - time.Second)
	status, _, b := f.token(t, refreshForm(rt))
	if status != 200 || b["refresh_token"] != a["refresh_token"] || b["access_token"] != a["access_token"] {
		t.Fatalf("the replay: %d %v vs %v", status, b, a)
	}
	// two at once with the current token
	cur := b["refresh_token"].(string)
	var wg sync.WaitGroup
	got := make([]map[string]any, 6)
	for i := range got {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, got[i] = f.token(t, refreshForm(cur))
		}(i)
	}
	wg.Wait()
	for i := range got {
		if got[i]["refresh_token"] == nil || got[i]["refresh_token"] != got[0]["refresh_token"] {
			t.Errorf("concurrent %d: %v vs %v", i, got[i], got[0])
		}
	}
}

// the review #1990 P3-1 acceptance item, at the endpoint: a replayed old refresh token revokes the grant, and the next use of the access token is refused.
func TestAReplayedOldRefreshTokenRevokesTheGrantAndTheAccessTokenStops(t *testing.T) {
	f := newTokFixture(t, security.ModeOAuth)
	first := f.issue(t)
	_, _, second := f.token(t, refreshForm(first["refresh_token"].(string)))
	f.advance(RefreshGraceForTest + time.Second)
	status, _, out := f.token(t, refreshForm(first["refresh_token"].(string)))
	if status != 400 || out["error"] != "invalid_grant" {
		t.Fatalf("the replay after the window: %d %v", status, out)
	}
	if _, err := f.st.Lookup(second["access_token"].(string)); err == nil {
		t.Error("the access token still works after the grant was revoked")
	}
	if status, _, out := f.token(t, refreshForm(second["refresh_token"].(string))); status != 400 || out["error"] != "invalid_grant" {
		t.Errorf("the current refresh token of a revoked grant: %d %v", status, out)
	}
}

func TestARefreshOfAnotherResourceOrScopeIsRefused(t *testing.T) {
	f := newTokFixture(t, security.ModeOAuth)
	rt := f.issue(t)["refresh_token"].(string)
	u := refreshForm(rt)
	u.Set("resource", "https://other.example/mcp")
	if status, _, out := f.token(t, u); status != 400 || out["error"] != "invalid_target" {
		t.Errorf("another resource: %d %v", status, out)
	}
	u = refreshForm(rt)
	u.Set("scope", "admin")
	if status, _, out := f.token(t, u); status != 400 || out["error"] != "invalid_scope" {
		t.Errorf("another scope: %d %v", status, out)
	}
	u = refreshForm(rt)
	u.Set("scope", "offline_access")
	u.Set("resource", f.ts.URL+"/mcp")
	if status, _, out := f.token(t, u); status != 200 {
		t.Errorf("the same scope and resource after the refusals (they spent nothing): %d %v", status, out)
	}
}

func TestOversizeNonFormAndMalformedBodiesAreRefused(t *testing.T) {
	f := newTokFixture(t, security.ModeOAuth)
	good := f.codeForm("cac_x")
	good.Set("client_id", f.cid)
	good.Set("client_secret", f.secret)
	for name, c := range map[string]struct {
		hdr  map[string]string
		body string
	}{
		"json":               {map[string]string{"Content-Type": "application/json"}, `{"grant_type":"refresh_token"}`},
		"no content type":    {map[string]string{"Content-Type": ""}, good.Encode()},
		"multipart":          {map[string]string{"Content-Type": "multipart/form-data; boundary=x"}, good.Encode()},
		"oversize":           {map[string]string{"Content-Type": formType}, "grant_type=refresh_token&refresh_token=" + strings.Repeat("a", 5000)},
		"empty":              {map[string]string{"Content-Type": formType}, ""},
		"a repeated name":    {map[string]string{"Content-Type": formType}, good.Encode() + "&code=again"},
		"a bad escape":       {map[string]string{"Content-Type": formType}, "grant_type=%zz"},
		"an unknown name":    {map[string]string{"Content-Type": formType}, good.Encode() + "&extra=1"},
		"a refresh name too": {map[string]string{"Content-Type": formType}, good.Encode() + "&refresh_token=crt_x"},
		"no grant type":      {map[string]string{"Content-Type": formType}, "client_id=" + f.cid + "&client_secret=" + f.secret},
		"password grant":     {map[string]string{"Content-Type": formType}, "grant_type=password&client_id=" + f.cid + "&client_secret=" + f.secret},
	} {
		h := map[string]string{}
		for k, v := range c.hdr {
			h[k] = v
		}
		status, _, b := f.raw(t, "POST", "/token", h, c.body)
		if status != 400 {
			t.Errorf("%s: %d %q", name, status, b)
		}
		var out map[string]any
		if json.Unmarshal([]byte(b), &out) != nil || out["error"] == nil {
			t.Errorf("%s: not an OAuth error: %q", name, b)
		}
	}
	if status, h, _ := f.raw(t, "GET", "/token", nil, ""); status != 405 || h.Get("Allow") != "POST" {
		t.Errorf("GET: %d %q", status, h.Get("Allow"))
	}
	if status, _, _ := f.raw(t, "POST", "/token?grant_type=x", map[string]string{"Content-Type": formType}, good.Encode()); status != 400 {
		t.Errorf("a query: %d (the boundary refuses it)", status)
	}
	if status, _, _ := f.raw(t, "POST", "/token", map[string]string{"Content-Type": formType, "Origin": "https://evil.example"}, good.Encode()); status != 403 {
		t.Errorf("a foreign Origin: %d", status)
	}
}

func TestNoSecretCodeOrTokenIsInAnErrorOrALogLine(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	f := newTokFixture(t, security.ModeOAuth)
	code := f.consent(t)
	out := f.issue(t)
	_ = code
	secrets := []string{f.secret, tkVerifier, out["access_token"].(string), out["refresh_token"].(string)}
	rt := out["refresh_token"].(string)
	_, _, second := f.token(t, refreshForm(rt))
	secrets = append(secrets, second["access_token"].(string), second["refresh_token"].(string))
	f.advance(RefreshGraceForTest + time.Second)
	// every kind of refusal, with marked values
	var bodies []string
	for _, form := range []url.Values{
		refreshForm(rt),
		refreshForm("crt_MARKER-unknown"),
		{"grant_type": {"authorization_code"}, "code": {"cac_MARKER-code"}, "redirect_uri": {"https://MARKER.example/cb"}, "code_verifier": {strings.Repeat("m", 43)}, "resource": {"https://MARKER.example/mcp"}},
		{"grant_type": {"MARKER-grant"}},
	} {
		_, _, o := f.token(t, form)
		b, _ := json.Marshal(o)
		bodies = append(bodies, string(b))
	}
	status, _, o := f.tokenWith(t, map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte("cli_MARKER:ccs_MARKER-secret"))}, f.codeForm("cac_x").Encode())
	b, _ := json.Marshal(o)
	bodies = append(bodies, string(b))
	if status != 401 {
		t.Errorf("basic with unknown client: %d", status)
	}
	all := buf.String()
	for _, s := range secrets {
		if strings.Contains(all, s) {
			t.Errorf("a secret is in the log: %.8s...", s)
		}
		for _, body := range bodies {
			if strings.Contains(body, s) {
				t.Errorf("a secret is in an error answer")
			}
		}
	}
	for _, body := range bodies {
		if strings.Contains(body, "MARKER") {
			t.Errorf("an answer echoes a request value: %s", body)
		}
	}
	if strings.Contains(all, "MARKER") {
		t.Errorf("a request value is in the log:\n%s", all)
	}
	for _, want := range []string{"event=oauth_token", "outcome=issued", "outcome=refreshed", "outcome=reuse_revoked", "reason=unknown", "reason=code", "reason=client"} {
		if !strings.Contains(all, want) {
			t.Errorf("the audit has no %q", want)
		}
	}
}

func TestTokenIsNothingWithoutAStoreAndInBearerModeTheBoundaryRefusesIt(t *testing.T) {
	f := newTokFixture(t, security.ModeBearer)
	if status, _, _ := f.raw(t, "POST", "/token", map[string]string{"Content-Type": formType}, "grant_type=refresh_token"); status != 400 {
		t.Errorf("bearer mode: %d, want the boundary's 400", status)
	}
	g := newTokFixture(t, security.ModeBoth)
	g.s.OAuth = nil
	if status, _, _ := g.raw(t, "POST", "/token", map[string]string{"Content-Type": formType}, "grant_type=refresh_token"); status != 404 {
		t.Errorf("no store: %d", status)
	}
}

// A name sent twice is refused even when both copies are good: the last one must not win quietly.
func TestARepeatedNameIsRefusedEvenWhenBothCopiesAreTheSame(t *testing.T) {
	f := newTokFixture(t, security.ModeOAuth)
	rt := f.issue(t)["refresh_token"].(string)
	u := refreshForm(rt)
	u.Set("client_id", f.cid)
	u.Set("client_secret", f.secret)
	status, _, out := f.tokenWith(t, nil, u.Encode()+"&refresh_token="+url.QueryEscape(rt))
	if status != 400 || out["error"] != "invalid_request" {
		t.Errorf("%d %v", status, out)
	}
	if status, _, _ := f.tokenWith(t, nil, u.Encode()); status != 200 { // the refusal spent nothing
		t.Errorf("the single copy afterwards: %d", status)
	}
}

func TestAGoodFormUnderTheWrongContentTypeIsRefusedAndSpendsNothing(t *testing.T) {
	f := newTokFixture(t, security.ModeOAuth)
	rt := f.issue(t)["refresh_token"].(string)
	u := refreshForm(rt)
	u.Set("client_id", f.cid)
	u.Set("client_secret", f.secret)
	for _, ct := range []string{"application/json", "text/plain", "application/x-www-form-urlencoded-x"} {
		status, _, out := f.tokenWith(t, map[string]string{"Content-Type": ct}, u.Encode())
		if status != 400 || out["error"] != "invalid_request" {
			t.Errorf("%s: %d %v", ct, status, out)
		}
	}
	if status, _, _ := f.tokenWith(t, map[string]string{"Content-Type": "application/x-www-form-urlencoded; charset=UTF-8"}, u.Encode()); status != 200 {
		t.Errorf("a charset parameter is fine: %d", status)
	}
}

// The handler sets its own headers: the boundary's are not what keeps a token out of a cache.
func TestTheHandlerAloneMarksEveryAnswerNoStore(t *testing.T) {
	f := newTokFixture(t, security.ModeOAuth)
	for _, body := range []string{"", "grant_type=password"} {
		rec := httptest.NewRecorder()
		rq := httptest.NewRequest("POST", "/token", strings.NewReader(body))
		rq.Header.Set("Content-Type", formType)
		f.s.serveToken(rec, rq)
		h := rec.Result().Header
		if h.Get("Cache-Control") != "no-store" || h.Get("Pragma") != "no-cache" || h.Get("Content-Type") != "application/json" || h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%q: %v", body, h)
		}
	}
}

// A name the grant does not take is refused even when the rest of the request is good (and spends nothing).
func TestAForeignNameIsRefusedEvenOnAGoodRequest(t *testing.T) {
	f := newTokFixture(t, security.ModeOAuth)
	rt := f.issue(t)["refresh_token"].(string)
	u := refreshForm(rt)
	u.Set("client_id", f.cid)
	u.Set("client_secret", f.secret)
	for _, extra := range []string{"&extra=1", "&code=cac_x", "&redirect_uri=" + url.QueryEscape(cbURL), "&code_verifier=" + tkVerifier, "&password=x"} {
		if status, _, out := f.tokenWith(t, nil, u.Encode()+extra); status != 400 || out["error"] != "invalid_request" {
			t.Errorf("%s: %d %v", extra, status, out)
		}
	}
	if status, _, _ := f.tokenWith(t, nil, u.Encode()); status != 200 {
		t.Errorf("the clean request afterwards: %d", status)
	}
}
