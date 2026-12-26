package oauthstore

import (
	"crypto/sha256"
	"encoding/base64"
	"os"
	"strings"
	"testing"
	"time"
)

const tOrigin = "https://cirak.example"

func challengeOf(verifier string) string {
	h := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

func newAuth(t *testing.T) (*Authorizer, *Store, *clock, string) {
	t.Helper()
	s, _, c := newStore(t)
	cid, _, err := s.CreateClient([]string{tRedir})
	if err != nil {
		t.Fatal(err)
	}
	a := NewAuthorizer(s, AuthorizerConfig{Origin: tOrigin, Resource: tRes, Owner: tOwner, Now: c.now})
	return a, s, c, cid
}

func goodReq(cid, verifier string) AuthRequest {
	return AuthRequest{ResponseType: "code", ClientID: cid, Redirect: tRedir, Challenge: challengeOf(verifier), Method: "S256", Resource: tRes, RawState: "st"}
}

func TestARequestThatIsNotExactlyOneOfTheClientsIsRefused(t *testing.T) {
	a, _, _, cid := newAuth(t)
	base := goodReq(cid, "v")
	cases := map[string]func(r *AuthRequest){
		"redirect one byte off":     func(r *AuthRequest) { r.Redirect += "x" },
		"redirect trailing slash":   func(r *AuthRequest) { r.Redirect += "/" },
		"redirect other host":       func(r *AuthRequest) { r.Redirect = "https://evil.example/api/mcp/auth_callback" },
		"plain PKCE":                func(r *AuthRequest) { r.Method = "plain" },
		"no PKCE method":            func(r *AuthRequest) { r.Method = "" },
		"no challenge":              func(r *AuthRequest) { r.Challenge = "" },
		"a short challenge":         func(r *AuthRequest) { r.Challenge = "abc" },
		"a challenge off alphabet":  func(r *AuthRequest) { r.Challenge = strings.Repeat("+", 43) },
		"unknown client":            func(r *AuthRequest) { r.ClientID = "cli_nope" },
		"no resource":               func(r *AuthRequest) { r.Resource = "" },
		"another resource":          func(r *AuthRequest) { r.Resource = "https://other.example/mcp" },
		"resource with a suffix":    func(r *AuthRequest) { r.Resource += "/" },
		"token response type":       func(r *AuthRequest) { r.ResponseType = "token" },
		"no response type":          func(r *AuthRequest) { r.ResponseType = "" },
		"an unknown scope":          func(r *AuthRequest) { r.Scope = "admin" },
		"a state with a separator":  func(r *AuthRequest) { r.RawState = "a&code=x" },
		"a state with an ampersand": func(r *AuthRequest) { r.RawState = "a&b" },
		"a state with a fragment":   func(r *AuthRequest) { r.RawState = "a#b" },
		"a state with a space":      func(r *AuthRequest) { r.RawState = "a b" },
		"a raw non-ASCII state":     func(r *AuthRequest) { r.RawState = "caf\u00e9" },
		"a state with a newline":    func(r *AuthRequest) { r.RawState = "a\nb" },
	}
	for name, mut := range cases {
		r := base
		mut(&r)
		if _, _, err := a.Begin(r); err != ErrBadRequest {
			t.Errorf("%s: err %v, want ErrBadRequest", name, err)
		}
	}
	if len(a.Pending()) != 0 {
		t.Error("a refused request is waiting")
	}
	if _, _, err := a.Begin(base); err != nil {
		t.Fatalf("the good request: %v", err)
	}
	r := base
	r.Scope = "offline_access"
	if _, _, err := a.Begin(r); err != nil {
		t.Errorf("offline_access: %v", err)
	}
}

func TestAFourthPendingRequestIsRefusedAndAnExpiredOneFreesASlot(t *testing.T) {
	a, _, c, cid := newAuth(t)
	for i := 0; i < MaxPending; i++ {
		if _, _, err := a.Begin(goodReq(cid, string(rune('a'+i)))); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := a.Begin(goodReq(cid, "d")); err != ErrTooManyPending {
		t.Fatalf("err %v, want ErrTooManyPending", err)
	}
	c.t = c.t.Add(RequestLife)
	if _, _, err := a.Begin(goodReq(cid, "d")); err != nil {
		t.Fatalf("after the life of the others: %v", err)
	}
	if n := len(a.Pending()); n != 1 {
		t.Errorf("%d pending, want 1", n)
	}
}

func approve(t *testing.T, a *Authorizer, cid, verifier, state string) (Approval, error) {
	t.Helper()
	r := goodReq(cid, verifier)
	r.RawState = state
	info, ft, err := a.Begin(r)
	if err != nil {
		t.Fatal(err)
	}
	code, err := a.Pair(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	return a.Approve(info.ID, ft, code)
}

func TestTheStateComesBackByteForByteWithTheCodeAndIss(t *testing.T) {
	for _, st := range []string{"abc", "a%20b", "a+b", "caf%C3%A9", "%2B%2F%3D", "a%26code%3Dx", "~._-"} {
		a, _, _, cid := newAuth(t)
		ap, err := approve(t, a, cid, "v", st)
		if err != nil {
			t.Fatalf("%q: %v", st, err)
		}
		if !strings.HasPrefix(ap.Location, tRedir+"?code=cac_") || !strings.Contains(ap.Location, "&state="+st+"&iss=https%3A%2F%2Fcirak.example") {
			t.Errorf("state %q: location %q", st, ap.Location)
		}
	}
	a, _, _, cid := newAuth(t)
	ap, err := approve(t, a, cid, "v", "")
	if err != nil || strings.Contains(ap.Location, "state=") {
		t.Errorf("no state was sent, none comes back: %q %v", ap.Location, err)
	}
}

func TestAWrongCodeRefusesWithOneWordAndTheThirdKillsTheRequest(t *testing.T) {
	a, s, _, cid := newAuth(t)
	info, ft, _ := a.Begin(goodReq(cid, "v"))
	good, _ := a.Pair(info.ID)
	wrong := "0000000000"
	if good == wrong {
		wrong = "1111111111"
	}
	for i := 0; i < MaxTries-1; i++ {
		if _, err := a.Approve(info.ID, ft, wrong); err != ErrRefused {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	if _, _, ok := a.Show(info.ID); !ok {
		t.Fatal("the request died before the third wrong try")
	}
	if _, err := a.Approve(info.ID, ft, wrong); err != ErrRefused {
		t.Fatal(err)
	}
	if _, _, ok := a.Show(info.ID); ok {
		t.Error("the third wrong try left the request alive")
	}
	if _, err := a.Approve(info.ID, ft, good); err != ErrRefused {
		t.Errorf("the right code after the third wrong try: %v, want ErrRefused", err)
	}
	if locked, _ := s.Locked(); locked {
		t.Error("one invalidated code locked /authorize")
	}
}

func TestThreeKilledRequestsInAnHourLockBeginUntilUnlock(t *testing.T) {
	a, s, c, cid := newAuth(t)
	for i := 0; i < LockAfter; i++ {
		info, ft, err := a.Begin(goodReq(cid, "v"+string(rune('a'+i))))
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		_, _ = a.Pair(info.ID)
		for j := 0; j < MaxTries; j++ {
			_, _ = a.Approve(info.ID, ft, "WRONGWRONG")
		}
		c.t = c.t.Add(time.Minute)
	}
	if _, _, err := a.Begin(goodReq(cid, "again")); err != ErrLocked {
		t.Fatalf("err %v, want ErrLocked", err)
	}
	if err := s.Unlock(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.Begin(goodReq(cid, "again")); err != nil {
		t.Fatalf("after unlock: %v", err)
	}
}

func TestALockedAuthorizeApprovesNothingEvenWithTheRightCode(t *testing.T) {
	a, s, _, cid := newAuth(t)
	info, ft, _ := a.Begin(goodReq(cid, "v"))
	code, _ := a.Pair(info.ID)
	for i := 0; i < LockAfter; i++ {
		_, _ = s.RecordInvalidated()
	}
	if _, err := a.Approve(info.ID, ft, code); err != ErrRefused {
		t.Fatalf("err %v", err)
	}
}

func TestACodeIssuedForOneRequestIsRefusedOnAnother(t *testing.T) {
	a, _, _, cid := newAuth(t)
	ia, fa, _ := a.Begin(goodReq(cid, "a"))
	ib, fb, _ := a.Begin(goodReq(cid, "b"))
	codeA, _ := a.Pair(ia.ID)
	_, _ = a.Pair(ib.ID)
	if _, err := a.Approve(ib.ID, fb, codeA); err != ErrRefused {
		t.Fatalf("A's code on B: %v", err)
	}
	if _, err := a.Approve(ia.ID, fa, codeA); err != nil {
		t.Fatalf("A's code on A: %v", err)
	}
}

func TestAFormTokenOfAnotherRequestOrNoneIsRefusedAndTheCodeIsNotSpentByIt(t *testing.T) {
	a, _, _, cid := newAuth(t)
	ia, fa, _ := a.Begin(goodReq(cid, "a"))
	_, fb, _ := a.Begin(goodReq(cid, "b"))
	code, _ := a.Pair(ia.ID)
	for name, tok := range map[string]string{"another request's": fb, "none": "", "garbage": "zz"} {
		if _, err := a.Approve(ia.ID, tok, code); err != ErrRefused {
			t.Errorf("%s token: %v", name, err)
		}
	}
	if _, err := a.Approve(ia.ID, fa, code); err != nil {
		t.Errorf("the right token and code after those: %v", err)
	}
}

func TestOneRequestYieldsOneCodeAndASpentTokenIsRefused(t *testing.T) {
	a, _, _, cid := newAuth(t)
	info, ft, _ := a.Begin(goodReq(cid, "v"))
	code, _ := a.Pair(info.ID)
	if _, err := a.Approve(info.ID, ft, code); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Approve(info.ID, ft, code); err != ErrRefused {
		t.Errorf("the second use of the token and code: %v", err)
	}
	if _, err := a.Pair(info.ID); err != ErrNoRequest {
		t.Errorf("a pairing code for a spent request: %v", err)
	}
}

func TestAnExpiredRequestCannotBeApprovedOrPaired(t *testing.T) {
	a, _, c, cid := newAuth(t)
	info, ft, _ := a.Begin(goodReq(cid, "v"))
	code, _ := a.Pair(info.ID)
	c.t = c.t.Add(RequestLife)
	if _, err := a.Approve(info.ID, ft, code); err != ErrRefused {
		t.Errorf("approve: %v", err)
	}
	if _, err := a.Pair(info.ID); err != ErrNoRequest {
		t.Errorf("pair: %v", err)
	}
}

func TestTheAuthorizationCodeIsSingleUseBoundAndShortLived(t *testing.T) {
	a, _, c, cid := newAuth(t)
	ap, err := approve(t, a, cid, "verifier", "s")
	if err != nil {
		t.Fatal(err)
	}
	code := strings.TrimPrefix(strings.SplitN(ap.Location, "&", 2)[0], tRedir+"?code=")
	got, ok := a.TakeCode(code)
	if !ok || got.ClientID != cid || got.Redirect != tRedir || got.Resource != tRes || got.Challenge != challengeOf("verifier") || got.Owner != tOwner {
		t.Fatalf("%+v %v", got, ok)
	}
	if _, ok := a.TakeCode(code); ok {
		t.Error("a code spent twice")
	}
	ap, _ = approve(t, a, cid, "v2", "s")
	code = strings.TrimPrefix(strings.SplitN(ap.Location, "&", 2)[0], tRedir+"?code=")
	c.t = c.t.Add(CodeLifeAuth)
	if _, ok := a.TakeCode(code); ok {
		t.Error("a code taken at its 60 s")
	}
	if _, ok := a.TakeCode("cac_unknown"); ok {
		t.Error("an unknown code")
	}
}

func TestThePendingListShowsNoChallengeStateOrCode(t *testing.T) {
	a, _, _, cid := newAuth(t)
	r := goodReq(cid, "secretverifier")
	r.RawState = "mystatevalue"
	info, _, _ := a.Begin(r)
	code, _ := a.Pair(info.ID)
	for _, p := range a.Pending() {
		s := p.ID + p.ClientID + p.Redirect + p.Resource + p.Fingerprint
		if strings.Contains(s, challengeOf("secretverifier")) || strings.Contains(s, "mystatevalue") || strings.Contains(s, code) {
			t.Errorf("the list leaks: %q", s)
		}
	}
	if len(a.Pending()[0].Fingerprint) != 8 || a.Pending()[0].Fingerprint != fingerprint(challengeOf("secretverifier")) {
		t.Error("the fingerprint is not the 8 characters of the challenge's hash")
	}
}

func TestTheFingerprintIsEightCrockfordCharactersOfTheChallengesHash(t *testing.T) {
	// SHA-256("abc") = ba7816bf 8f01cfea ...: the first 40 bits are ba7816bf8f, in 5-bit groups
	got := fingerprint("abc")
	if len(got) != 8 {
		t.Fatal(got)
	}
	for _, ch := range got {
		if !strings.ContainsRune(crockford, ch) {
			t.Errorf("%q is not in the alphabet", ch)
		}
	}
	if fingerprint("abc") == fingerprint("abd") {
		t.Error("two challenges, one fingerprint")
	}
	// the exact value: 0xba7816bf8f = 1011101001111000000101101011111110001111 -> 10111 01001 11100 00001 01101 01111 11100 01111 = 23 9 28 1 13 15 28 15
	if want := string([]byte{crockford[23], crockford[9], crockford[28], crockford[1], crockford[13], crockford[15], crockford[28], crockford[15]}); got != want {
		t.Errorf("%s, want %s", got, want)
	}
}

func TestTwoRequestsOfOneChallengeAreTwoRequests(t *testing.T) {
	a, _, _, cid := newAuth(t)
	i1, _, _ := a.Begin(goodReq(cid, "v"))
	i2, _, _ := a.Begin(goodReq(cid, "v"))
	if i1.ID == i2.ID || len(a.Pending()) != 2 {
		t.Error("ids collide")
	}
}

// The record is the contract of the slice: the bounds it names are the constants, and the open question is written down where the maintainer will read it.
func TestTheADRRecordsTheBoundsAndTheOpenQuestionOfS2(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-039-connector-oauth.md")
	if err != nil {
		t.Fatal(err)
	}
	adr := string(b)
	i := strings.Index(adr, "**S2, the pairing-code path")
	if i < 0 {
		t.Fatal("the ADR has no S2 as-built paragraph")
	}
	s2 := adr[i:]
	for _, want := range []string{
		"A fourth waiting request is `503`", "60 s, once", "never redirects", "byte for byte", "`oauth_pending` and `oauth_pair`", "CIRAK_OAUTH_STORE",
		"cannot be proven", "(a) keep the pairing code only", "(b) console approval with a second factor", "Review #1999 P3-1",
	} {
		if !strings.Contains(s2, want) {
			t.Errorf("the S2 record lacks %q", want)
		}
	}
	if MaxPending != 3 || RequestLife != 10*time.Minute || CodeLifeAuth != 60*time.Second {
		t.Errorf("the constants (%d, %v, %v) no longer match the record (3, 10 min, 60 s)", MaxPending, RequestLife, CodeLifeAuth)
	}
	c, _ := os.ReadFile("../../docs/CONTRACTS.md")
	if !strings.Contains(string(c), "**`/authorize` (S2,") {
		t.Error("docs/CONTRACTS.md does not describe /authorize")
	}
}
