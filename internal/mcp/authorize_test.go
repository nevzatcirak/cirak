package mcp

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/oauthstore"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-039 S2, the HTTP side: /authorize through the real boundary and the real server, with a real store in a private directory.

type oauthFixture struct {
	*authFixture
	st   *oauthstore.Store
	az   *oauthstore.Authorizer
	cid  string
	hc   *http.Client
	redi string
}

const cbURL = "https://claude.ai/api/mcp/auth_callback"

func newOAuthFixture(t *testing.T, mode security.AuthMode) *oauthFixture {
	t.Helper()
	f := newAuth(t, mode, staticToken)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := oauthstore.Open(filepath.Join(dir, "oauth.json"), []string{"operator"})
	if err != nil {
		t.Fatal(err)
	}
	cid, _, err := st.CreateClient([]string{cbURL})
	if err != nil {
		t.Fatal(err)
	}
	az := oauthstore.NewAuthorizer(st, oauthstore.AuthorizerConfig{Origin: f.ts.URL, Resource: f.ts.URL + "/mcp", Owner: "operator"})
	f.s.OAuth = az
	c := f.ts.Client()
	if tr, ok := c.Transport.(*http.Transport); ok {
		tr.Proxy = nil
		tr.TLSClientConfig.MinVersion = tls.VersionTLS12
	}
	hc := &http.Client{Transport: c.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 10 * time.Second}
	return &oauthFixture{authFixture: f, st: st, az: az, cid: cid, hc: hc, redi: cbURL}
}

func chal(v string) string {
	h := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

func (f *oauthFixture) query(over map[string]string) string {
	q := map[string]string{"response_type": "code", "client_id": f.cid, "redirect_uri": f.redi, "code_challenge": chal("v"), "code_challenge_method": "S256", "resource": f.ts.URL + "/mcp", "state": "xyz"}
	for k, v := range over {
		if v == "-" {
			delete(q, k)
		} else {
			q[k] = v
		}
	}
	var parts []string
	for _, k := range []string{"response_type", "client_id", "redirect_uri", "code_challenge", "code_challenge_method", "resource", "state", "scope"} {
		if v, ok := q[k]; ok {
			if k == "state" {
				parts = append(parts, k+"="+v) // state is given already encoded
			} else {
				parts = append(parts, k+"="+url.QueryEscape(v))
			}
		}
	}
	return strings.Join(parts, "&")
}

func (f *oauthFixture) get(t *testing.T, rawQuery string) (int, http.Header, string) {
	t.Helper()
	return f.send(t, http.MethodGet, "/authorize?"+rawQuery, "", "")
}

func (f *oauthFixture) send(t *testing.T, method, path, ctype, body string) (int, http.Header, string) {
	t.Helper()
	req, _ := http.NewRequest(method, f.ts.URL+path, strings.NewReader(body))
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	res, err := f.hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, string(b)
}

var hiddenRe = regexp.MustCompile(`name="(rid|ft)" value="([^"]*)"`)

func consentFields(t *testing.T, page string) (rid, ft string) {
	t.Helper()
	for _, m := range hiddenRe.FindAllStringSubmatch(page, -1) {
		if m[1] == "rid" {
			rid = m[2]
		} else {
			ft = m[2]
		}
	}
	if rid == "" || ft == "" {
		t.Fatalf("no rid or ft in the page:\n%s", page)
	}
	return
}

func formBody(rid, ft, code string) string {
	return "rid=" + url.QueryEscape(rid) + "&ft=" + url.QueryEscape(ft) + "&code=" + url.QueryEscape(code)
}

const formType = "application/x-www-form-urlencoded"

func TestAuthorizeInBearerModeIsRefusedByTheBoundaryAndOAuthIsNeverBuiltThere(t *testing.T) {
	f := newOAuthFixture(t, security.ModeBearer)
	if code, _, _ := f.get(t, f.query(nil)); code != 400 {
		t.Errorf("bearer mode /authorize: %d, want 400 as today", code)
	}
}

func TestTheConsentPageShowsWhatIsApprovedAndNoApproveWithoutACode(t *testing.T) {
	f := newOAuthFixture(t, security.ModeOAuth)
	code, h, body := f.get(t, f.query(nil))
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	for _, want := range []string{f.cid, cbURL, f.ts.URL + "/mcp", f.az.Pending()[0].Fingerprint, "cirak oauth pair"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page does not show %q", want)
		}
	}
	if csp := h.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("CSP %q", csp)
	}
	if h.Get("X-Frame-Options") != "DENY" || h.Get("Referrer-Policy") != "no-referrer" || h.Get("Cache-Control") != "no-store" {
		t.Errorf("headers %v", h)
	}
	if strings.Contains(body, chal("v")) || strings.Contains(body, "xyz") {
		t.Error("the page repeats the challenge or the state")
	}
}

func TestAuthorizeRefusesAnUnsafeRequestWithoutAnEchoOrARedirect(t *testing.T) {
	f := newOAuthFixture(t, security.ModeOAuth)
	for name, over := range map[string]map[string]string{
		"redirect one byte off": {"redirect_uri": cbURL + "x"},
		"plain":                 {"code_challenge_method": "plain"},
		"no method":             {"code_challenge_method": "-"},
		"unknown client":        {"client_id": "cli_nope<script>"},
		"no resource":           {"resource": "-"},
		"another resource":      {"resource": "https://other.example/mcp"},
		"unknown scope":         {"scope": "admin"},
	} {
		code, h, body := f.get(t, f.query(over))
		if code != 400 || h.Get("Location") != "" {
			t.Errorf("%s: %d location %q", name, code, h.Get("Location"))
		}
		if strings.Contains(body, "script") || strings.Contains(body, "other.example") {
			t.Errorf("%s: the answer echoes the request: %q", name, body)
		}
	}
	if n := len(f.az.Pending()); n != 0 {
		t.Errorf("%d requests wait after refusals", n)
	}
}

func TestAuthorizeRefusesARepeatedOrUnknownParameterAtTheBoundary(t *testing.T) {
	f := newOAuthFixture(t, security.ModeOAuth)
	if code, _, _ := f.get(t, f.query(nil)+"&state=again"); code != 400 {
		t.Errorf("repeated: %d", code)
	}
	if code, _, _ := f.get(t, f.query(nil)+"&extra=1"); code != 400 {
		t.Errorf("unknown: %d", code)
	}
}

func TestAFourthPendingRequestIsRefusedWith503(t *testing.T) {
	f := newOAuthFixture(t, security.ModeOAuth)
	for i := 0; i < oauthstore.MaxPending; i++ {
		if code, _, _ := f.get(t, f.query(map[string]string{"code_challenge": chal(string(rune('a' + i)))})); code != 200 {
			t.Fatalf("request %d: %d", i, code)
		}
	}
	code, h, _ := f.get(t, f.query(nil))
	if code != 503 || h.Get("Retry-After") == "" {
		t.Errorf("%d %v", code, h)
	}
}

// The whole path: GET, pair as the operator, POST the code, a 303 to the client's callback with code, state byte for byte and iss.
func TestTheConsentWithTheRightCodeRedirectsToTheCallbackWithCodeStateAndIss(t *testing.T) {
	f := newOAuthFixture(t, security.ModeOAuth)
	_, _, page := f.get(t, f.query(map[string]string{"state": "a%2Bb+c%C3%A9"}))
	rid, ft := consentFields(t, page)
	pair, err := f.az.Pair(rid)
	if err != nil {
		t.Fatal(err)
	}
	code, h, body := f.send(t, http.MethodPost, "/authorize", formType, formBody(rid, ft, strings.ToLower(pair)))
	if code != http.StatusSeeOther {
		t.Fatalf("%d %s", code, body)
	}
	loc := h.Get("Location")
	if !strings.HasPrefix(loc, cbURL+"?code=cac_") || !strings.Contains(loc, "&state=a%2Bb+c%C3%A9&iss="+url.QueryEscape(f.ts.URL)) {
		t.Errorf("Location %q", loc)
	}
	// the code is spendable once, bound to the request
	u, _ := url.Parse(loc)
	ac, ok := f.az.TakeCode(u.Query().Get("code"))
	if !ok || ac.Owner != "operator" || ac.ClientID != f.cid || ac.Challenge != chal("v") {
		t.Errorf("%+v %v", ac, ok)
	}
	// and the same form again yields nothing
	if code, _, _ := f.send(t, http.MethodPost, "/authorize", formType, formBody(rid, ft, pair)); code != 403 {
		t.Errorf("replayed form: %d", code)
	}
}

func TestAWrongCodeShowsThePageAgainWithOneSentenceAndTheThirdClosesIt(t *testing.T) {
	f := newOAuthFixture(t, security.ModeOAuth)
	_, _, page := f.get(t, f.query(nil))
	rid, ft := consentFields(t, page)
	pair, _ := f.az.Pair(rid)
	wrong := "ZZZZZZZZZZ"
	if pair == wrong {
		wrong = "YYYYYYYYYY"
	}
	for i := 0; i < oauthstore.MaxTries-1; i++ {
		code, _, body := f.send(t, http.MethodPost, "/authorize", formType, formBody(rid, ft, wrong))
		if code != 403 || !strings.Contains(body, "The code was refused.") || !strings.Contains(body, `name="ft"`) {
			t.Fatalf("try %d: %d %s", i, code, body)
		}
	}
	code, _, body := f.send(t, http.MethodPost, "/authorize", formType, formBody(rid, ft, wrong))
	if code != 403 || strings.Contains(body, `name="ft"`) || !strings.Contains(body, "closed") {
		t.Errorf("the third: %d %s", code, body)
	}
	if code, _, _ := f.send(t, http.MethodPost, "/authorize", formType, formBody(rid, ft, pair)); code != 403 {
		t.Errorf("the right code after the third wrong: %d", code)
	}
}

func TestThreeKilledRequestsLockAuthorizeWith429UntilUnlock(t *testing.T) {
	f := newOAuthFixture(t, security.ModeOAuth)
	for i := 0; i < oauthstore.LockAfter; i++ {
		_, _, page := f.get(t, f.query(map[string]string{"code_challenge": chal(string(rune('a' + i)))}))
		rid, ft := consentFields(t, page)
		_, _ = f.az.Pair(rid)
		for j := 0; j < oauthstore.MaxTries; j++ {
			f.send(t, http.MethodPost, "/authorize", formType, formBody(rid, ft, "WRONGWRONG"))
		}
	}
	if code, _, _ := f.get(t, f.query(nil)); code != 429 {
		t.Fatalf("GET after the lockout: %d", code)
	}
	if code, _, _ := f.send(t, http.MethodPost, "/authorize", formType, formBody("a", "b", "c")); code != 429 {
		t.Errorf("POST after the lockout: %d", code)
	}
	if err := f.st.Unlock(); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := f.get(t, f.query(nil)); code != 200 {
		t.Errorf("after unlock: %d", code)
	}
}

func TestTheConsentFormIsStrict(t *testing.T) {
	f := newOAuthFixture(t, security.ModeOAuth)
	_, _, page := f.get(t, f.query(nil))
	rid, ft := consentFields(t, page)
	pair, _ := f.az.Pair(rid)
	good := formBody(rid, ft, pair)
	for name, tc := range map[string]struct{ ctype, body string }{
		"json":             {"application/json", good},
		"no content type":  {"", good},
		"a field twice":    {formType, good + "&code=" + pair},
		"an unknown field": {formType, good + "&extra=1"},
		"a missing field":  {formType, "rid=" + rid + "&ft=" + ft},
		"too large":        {formType, formBody(rid, ft, strings.Repeat("A", 2000))},
		"bad escape":       {formType, "rid=%zz&ft=a&code=b"},
	} {
		if code, _, _ := f.send(t, http.MethodPost, "/authorize", tc.ctype, tc.body); code != 400 {
			t.Errorf("%s: %d, want 400", name, code)
		}
	}
	// a query on the POST is the boundary's 400
	if code, _, _ := f.send(t, http.MethodPost, "/authorize?x=1", formType, good); code != 400 {
		t.Errorf("a query on the POST: %d", code)
	}
	// none of them spent the code
	if code, _, _ := f.send(t, http.MethodPost, "/authorize", formType, good); code != 303 {
		t.Errorf("the good form after the refused ones: %d", code)
	}
}

func TestAuthorizeAnswersOtherMethodsWith405AndAForeignOriginWith403(t *testing.T) {
	f := newOAuthFixture(t, security.ModeOAuth)
	if code, h, _ := f.send(t, http.MethodPut, "/authorize", "", ""); code != 405 || h.Get("Allow") != "GET, POST" {
		t.Errorf("PUT: %d %v", code, h)
	}
	req, _ := http.NewRequest(http.MethodGet, f.ts.URL+"/authorize?"+f.query(nil), nil)
	req.Header.Set("Origin", "https://evil.example")
	res, err := f.hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Errorf("foreign origin: %d", res.StatusCode)
	}
}

func TestNoSecretReachesTheLog(t *testing.T) {
	// the audit lines name the request and the client; the code, the challenge, the state and the form token never appear
	var buf strings.Builder
	old := slogDefault(&buf)
	defer old()
	f := newOAuthFixture(t, security.ModeOAuth)
	_, _, page := f.get(t, f.query(map[string]string{"state": "SECRETSTATE"}))
	rid, ft := consentFields(t, page)
	pair, _ := f.az.Pair(rid)
	f.send(t, http.MethodPost, "/authorize", formType, formBody(rid, ft, "WRONGWRONG"))
	f.send(t, http.MethodPost, "/authorize", formType, formBody(rid, ft, pair))
	log := buf.String()
	for _, secret := range []string{pair, ft, chal("v"), "SECRETSTATE", "WRONGWRONG", "cac_"} {
		if strings.Contains(log, secret) {
			t.Errorf("the log holds %q", secret)
		}
	}
	if !strings.Contains(log, "approved") || !strings.Contains(log, "request_id="+rid[:6]) {
		t.Errorf("the log does not name the approval: %s", log)
	}
}

// FIX-2019 (review #2028 P2-1): the request id is not a secret (it is in the journal and in `cirak oauth pair`), so a POST with the id and no valid form token must neither be given the
// token back nor spend a try of the operator's code.
func TestARefusedPostWithoutTheFormTokenGetsNoPageNoTokenAndSpendsNoTry(t *testing.T) {
	f := newOAuthFixture(t, security.ModeOAuth)
	_, _, page := f.get(t, f.query(nil))
	rid, ft := consentFields(t, page)
	pair, _ := f.az.Pair(rid)
	wrong := "ZZZZZZZZZZ"
	if pair == wrong {
		wrong = "YYYYYYYYYY"
	}
	for name, tok := range map[string]string{"garbage": "garbage", "empty": "", "one byte off": oneByteOff(ft)} {
		for i := 0; i < oauthstore.MaxTries+2; i++ { // more than the tries a code has
			code, hdr, body := f.send(t, http.MethodPost, "/authorize", formType, formBody(rid, tok, wrong))
			if code != 403 {
				t.Fatalf("%s: %d", name, code)
			}
			if strings.Contains(body, ft) || strings.Contains(body, `name="ft"`) || strings.Contains(body, "Fingerprint") || !strings.HasPrefix(hdr.Get("Content-Type"), "text/plain") {
				t.Fatalf("%s: the refusal gives the page or the token back: %q (%s)", name, body, hdr.Get("Content-Type"))
			}
		}
	}
	if code, _, _ := f.send(t, http.MethodPost, "/authorize", formType, formBody(rid, ft, pair)); code != http.StatusSeeOther {
		t.Errorf("the operator's right code with the right token after a flood of tokenless tries: %d, want 303", code)
	}
}

// The third wrong code (with the right token) ends the request: the answer is the plain closed one, not the consent page of a dead request (a mutant that rendered the page survived review #2028).
func TestTheThirdWrongCodeAnswersPlainAndTheDeadRequestIsGone(t *testing.T) {
	f := newOAuthFixture(t, security.ModeOAuth)
	_, _, page := f.get(t, f.query(nil))
	rid, ft := consentFields(t, page)
	pair, _ := f.az.Pair(rid)
	wrong := "ZZZZZZZZZZ"
	if pair == wrong {
		wrong = "YYYYYYYYYY"
	}
	var hdr http.Header
	var body string
	for i := 0; i < oauthstore.MaxTries; i++ {
		_, hdr, body = f.send(t, http.MethodPost, "/authorize", formType, formBody(rid, ft, wrong))
	}
	if !strings.HasPrefix(hdr.Get("Content-Type"), "text/plain") || strings.Contains(body, "Fingerprint") || strings.Contains(body, "<form") || !strings.Contains(body, "closed") {
		t.Errorf("the closing answer: %s %q", hdr.Get("Content-Type"), body)
	}
	if n := len(f.az.Pending()); n != 0 {
		t.Errorf("%d requests waiting after the third wrong code", n)
	}
}

// FIX-2019 (review #2028 P3-2): the request id is logged shortened, never whole, and the page says what the lives are.
func TestTheLogNamesTheRequestShortenedAndNeverWhole(t *testing.T) {
	var buf strings.Builder
	old := slogDefault(&buf)
	defer old()
	f := newOAuthFixture(t, security.ModeOAuth)
	_, _, page := f.get(t, f.query(nil))
	rid, ft := consentFields(t, page)
	pair, _ := f.az.Pair(rid)
	f.send(t, http.MethodPost, "/authorize", formType, formBody(rid, ft, "WRONGWRONG"))
	f.send(t, http.MethodPost, "/authorize", formType, formBody(rid, "garbage", "WRONGWRONG"))
	f.send(t, http.MethodPost, "/authorize", formType, formBody(rid, ft, pair))
	log := buf.String()
	if strings.Contains(log, rid) {
		t.Errorf("the whole request id is in the log:\n%s", log)
	}
	if n := strings.Count(log, "request_id="+rid[:6]); n != 4 {
		t.Errorf("%d lines name the request by its first six characters, want 4 (pending, two refusals, approved):\n%s", n, log)
	}
}

func TestTheConsentPageSaysTwoMinutesUnpairedAndTenAtMost(t *testing.T) {
	f := newOAuthFixture(t, security.ModeOAuth)
	_, _, page := f.get(t, f.query(nil))
	if !strings.Contains(page, "two minutes") || !strings.Contains(page, "ten minutes") || strings.Contains(page, "This request ends after ten minutes.") {
		t.Errorf("the page does not state the lives:\n%s", page)
	}
}

// oneByteOff is the token with its last byte changed to another one. It was `ft[:len(ft)-1] + "0"`, which is the token itself when the token ends in "0" (1 time in 16 for hex): a flaky
// case found in #2049 (FIX-2057).
func oneByteOff(ft string) string {
	if ft == "" {
		return "0"
	}
	last := "0"
	if strings.HasSuffix(ft, "0") {
		last = "1"
	}
	return ft[:len(ft)-1] + last
}

func TestOneByteOffIsNeverTheTokenItself(t *testing.T) {
	for _, ft := range []string{"abc0", "abc1", "0", "ffff0000", "x"} {
		if got := oneByteOff(ft); got == ft || len(got) != len(ft) || got[:len(got)-1] != ft[:len(ft)-1] {
			t.Errorf("oneByteOff(%q) = %q", ft, got)
		}
	}
	if oneByteOff("") == "" {
		t.Error("an empty token gave an empty one")
	}
}
