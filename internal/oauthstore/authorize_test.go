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
	if _, _, ok := a.Show(info.ID, ft); !ok {
		t.Fatal("the request died before the third wrong try")
	}
	if _, err := a.Approve(info.ID, ft, wrong); err != ErrRefused {
		t.Fatal(err)
	}
	if _, _, ok := a.Show(info.ID, ft); ok {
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

// FIX-2019 (review #2028 P2-1): the consent page is shown again only for the form token of its own request; the request id alone gets nothing.
func TestShowGivesThePageBackOnlyForTheTokenOfItsOwnRequest(t *testing.T) {
	a, _, _, cid := newAuth(t)
	info, ft, _ := a.Begin(goodReq(cid, "v"))
	other, ft2, _ := a.Begin(goodReq(cid, "w"))
	if _, tok, ok := a.Show(info.ID, ft); !ok || tok != ft {
		t.Fatalf("the right token: %v", ok)
	}
	for name, tok := range map[string]string{"none": "", "garbage": "x", "another request's": ft2, "one byte off": oneByteOff(ft)} {
		if _, got, ok := a.Show(info.ID, tok); ok || got != "" {
			t.Errorf("%s: the page was given back (%q)", name, got)
		}
	}
	if _, _, ok := a.Show(other.ID, ft); ok {
		t.Error("a token of one request showed another")
	}
}

// The token is bound to the request id and to its PKCE challenge (the stated binding; a mutant that dropped the challenge survived review #2028).
func TestAFormTokenIsBoundToItsRequestAndItsChallenge(t *testing.T) {
	a, _, _, _ := newAuth(t)
	base := a.formToken("req1", "chal1")
	if a.formToken("req1", "chal1") != base {
		t.Error("the token is not stable")
	}
	if a.formToken("req2", "chal1") == base {
		t.Error("the token does not depend on the request")
	}
	if a.formToken("req1", "chal2") == base {
		t.Error("the token does not depend on the challenge")
	}
}

// FIX-2019 (D143): a request nobody has paired lives two minutes; pairing keeps it to the ten it always had, counted from its start.
func TestAnUnpairedRequestEndsAfterTwoMinutesAndAPairedOneKeepsItsTen(t *testing.T) {
	if UnpairedLife != 2*time.Minute || RequestLife != 10*time.Minute {
		t.Fatalf("the lives (%v, %v) no longer match D143 (2 min, 10 min)", UnpairedLife, RequestLife)
	}
	a, _, c, cid := newAuth(t)
	start := c.t
	infoA, ftA, _ := a.Begin(goodReq(cid, "a"))
	infoB, _, _ := a.Begin(goodReq(cid, "b"))
	if !infoA.Expires.Equal(start.Add(UnpairedLife)) {
		t.Errorf("a new request ends at %v, want %v", infoA.Expires, start.Add(UnpairedLife))
	}
	c.t = start.Add(UnpairedLife - time.Second)
	if n := len(a.Pending()); n != 2 {
		t.Fatalf("%d waiting just before two minutes, want 2", n)
	}
	code, err := a.Pair(infoA.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got PendingInfo
	for _, p := range a.Pending() {
		if p.ID == infoA.ID {
			got = p
		}
	}
	if !got.Expires.Equal(start.Add(RequestLife)) {
		t.Errorf("a paired request ends at %v, want %v", got.Expires, start.Add(RequestLife))
	}
	c.t = start.Add(UnpairedLife)
	pend := a.Pending()
	if len(pend) != 1 || pend[0].ID != infoA.ID {
		t.Fatalf("at two minutes: %+v (the unpaired one must be gone, the paired one kept)", pend)
	}
	if _, err := a.Pair(infoB.ID); err != ErrNoRequest {
		t.Errorf("pairing an ended request: %v", err)
	}
	c.t = start.Add(RequestLife - time.Second)
	if _, err := a.Approve(infoA.ID, ftA, code); err != nil {
		t.Errorf("the paired request just before ten minutes: %v", err)
	}
}

func TestAPairedRequestEndsAtTenMinutesFromItsStartNotFromItsPairing(t *testing.T) {
	a, _, c, cid := newAuth(t)
	start := c.t
	info, ft, _ := a.Begin(goodReq(cid, "a"))
	c.t = start.Add(UnpairedLife - time.Second)
	code, _ := a.Pair(info.ID)
	c.t = start.Add(RequestLife)
	if _, err := a.Approve(info.ID, ft, code); err != ErrRefused {
		t.Errorf("at ten minutes from the start: %v, want ErrRefused", err)
	}
}

// FIX-2019 (D143): the operator drops a waiting request; its slot is free at once and its pairing code is dead.
func TestDropEndsOneRequestAndItsCodeAndFreesItsSlot(t *testing.T) {
	a, _, _, cid := newAuth(t)
	var ids [MaxPending]string
	var toks [MaxPending]string
	for i := 0; i < MaxPending; i++ {
		info, ft, err := a.Begin(goodReq(cid, string(rune('a'+i))))
		if err != nil {
			t.Fatal(err)
		}
		ids[i], toks[i] = info.ID, ft
	}
	code, _ := a.Pair(ids[1])
	if _, _, err := a.Begin(goodReq(cid, "z")); err != ErrTooManyPending {
		t.Fatalf("full: %v", err)
	}
	if err := a.Drop(ids[1]); err != nil {
		t.Fatalf("drop: %v", err)
	}
	if n := len(a.Pending()); n != MaxPending-1 {
		t.Errorf("%d waiting after a drop, want %d", n, MaxPending-1)
	}
	if _, err := a.Approve(ids[1], toks[1], code); err != ErrRefused {
		t.Errorf("the code of a dropped request: %v", err)
	}
	if _, _, ok := a.Show(ids[1], toks[1]); ok {
		t.Error("a dropped request is shown")
	}
	a.pair.mu.Lock()
	_, held := a.pair.codes[ids[1]]
	a.pair.mu.Unlock()
	if held {
		t.Error("the pairing code of a dropped request is still held in memory")
	}
	if err := a.Drop(ids[1]); err != ErrNoRequest {
		t.Errorf("a second drop: %v", err)
	}
	if err := a.Drop("nopenopenopenope"); err != ErrNoRequest {
		t.Errorf("an unknown id: %v", err)
	}
	if _, _, err := a.Begin(goodReq(cid, "z")); err != nil {
		t.Errorf("the freed slot: %v", err)
	}
	if err := a.Drop(ids[0]); err != nil || len(a.Pending()) != MaxPending-1 {
		t.Errorf("another drop: %v, %d waiting", err, len(a.Pending()))
	}
}

// A drop is not a wrong try: it never counts toward the lockout.
func TestADropDoesNotCountTowardTheLockout(t *testing.T) {
	a, s, _, cid := newAuth(t)
	for i := 0; i < 5; i++ {
		info, _, err := a.Begin(goodReq(cid, string(rune('a'+i))))
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Drop(info.ID); err != nil {
			t.Fatal(err)
		}
	}
	if locked, err := s.Locked(); err != nil || locked {
		t.Errorf("locked after drops: %v %v", locked, err)
	}
}

// oneByteOff is the token with its last byte changed to another one. It was `ft[:len(ft)-1] + "0"`, the token itself whenever the token ends in "0" (the same fault as in internal/mcp,
// found in #2057; it made main's run on 37084531 red, task #2073).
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
}
