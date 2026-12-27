package oauthstore

import (
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// ADR-039 S3: the authorization_code grant and the refresh grant as the Authorizer makes them.

var tVerifier = strings.Repeat("v", 43)

type tokRig struct {
	a      *Authorizer
	s      *Store
	c      *clock
	cid    string
	secret string
}

func newTok(t *testing.T) *tokRig {
	t.Helper()
	s, _, c := newStore(t)
	cid, secret, err := s.CreateClient([]string{tRedir})
	if err != nil {
		t.Fatal(err)
	}
	a := NewAuthorizer(s, AuthorizerConfig{Origin: tOrigin, Resource: tRes, Owner: tOwner, Now: c.now})
	return &tokRig{a: a, s: s, c: c, cid: cid, secret: secret}
}

// code runs the consent of the S2 and returns the authorization code it yields.
func (r *tokRig) code(t *testing.T, verifier string) string {
	t.Helper()
	req := goodReq(r.cid, verifier)
	info, ft, err := r.a.Begin(req)
	if err != nil {
		t.Fatal(err)
	}
	pc, err := r.a.Pair(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	ap, err := r.a.Approve(info.ID, ft, pc)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(ap.Location)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("code")
}

func (r *tokRig) creds() ClientCreds { return ClientCreds{ID: r.cid, Secret: r.secret} }

func (r *tokRig) good(code string) CodeExchange {
	return CodeExchange{Code: code, Redirect: tRedir, Verifier: tVerifier, Resource: tRes}
}

func wantTokErr(t *testing.T, what string, err error, code, reason string) {
	t.Helper()
	var te *TokenError
	if !errors.As(err, &te) || te.Code != code || te.Reason != reason {
		t.Errorf("%s: %v, want %s/%s", what, err, code, reason)
		return
	}
	for _, v := range []string{te.Desc, te.Error()} {
		if strings.Contains(v, "cac_") || strings.Contains(v, "crt_") || strings.Contains(v, tRedir) {
			t.Errorf("%s: the error carries a value: %q", what, v)
		}
	}
}

func TestACodeIsSpentOnceAndYieldsAGrantOfTheConsentsOwner(t *testing.T) {
	r := newTok(t)
	code := r.code(t, tVerifier)
	res, err := r.a.ExchangeCode(r.creds(), r.good(code))
	if err != nil || res.Outcome != "issued" || !strings.HasPrefix(res.Pair.Access, "cat_") || !strings.HasPrefix(res.Pair.Refresh, "crt_") || res.ClientID != r.cid || res.GrantID == "" {
		t.Fatalf("%+v %v", res, err)
	}
	gi, err := r.s.Lookup(res.Pair.Access)
	if err != nil || gi.Owner != tOwner || gi.Resource != tRes || gi.ClientID != r.cid {
		t.Errorf("the grant: %+v %v", gi, err)
	}
	wantTokErr(t, "the code a second time", func() error { _, err := r.a.ExchangeCode(r.creds(), r.good(code)); return err }(), "invalid_grant", "code")
}

func TestACodeIsUsableOnlyWithItsVerifierRedirectResourceAndClient(t *testing.T) {
	other := func(r *tokRig) ClientCreds {
		id, sec, _ := r.s.CreateClient([]string{tRedir})
		return ClientCreds{ID: id, Secret: sec}
	}
	for name, c := range map[string]struct {
		mut    func(r *tokRig, x *CodeExchange, c *ClientCreds)
		code   string
		reason string
	}{
		"another verifier":     {func(r *tokRig, x *CodeExchange, c *ClientCreds) { x.Verifier = strings.Repeat("w", 43) }, "invalid_grant", "pkce"},
		"a verifier one off":   {func(r *tokRig, x *CodeExchange, c *ClientCreds) { x.Verifier = tVerifier[:42] + "x" }, "invalid_grant", "pkce"},
		"a short verifier":     {func(r *tokRig, x *CodeExchange, c *ClientCreds) { x.Verifier = tVerifier[:42] }, "invalid_request", "request"},
		"a long verifier":      {func(r *tokRig, x *CodeExchange, c *ClientCreds) { x.Verifier = strings.Repeat("v", 129) }, "invalid_request", "request"},
		"a verifier off alpha": {func(r *tokRig, x *CodeExchange, c *ClientCreds) { x.Verifier = strings.Repeat("+", 43) }, "invalid_request", "request"},
		"no verifier":          {func(r *tokRig, x *CodeExchange, c *ClientCreds) { x.Verifier = "" }, "invalid_request", "request"},
		"redirect one byte":    {func(r *tokRig, x *CodeExchange, c *ClientCreds) { x.Redirect += "x" }, "invalid_grant", "redirect"},
		"no redirect":          {func(r *tokRig, x *CodeExchange, c *ClientCreds) { x.Redirect = "" }, "invalid_request", "request"},
		"another resource":     {func(r *tokRig, x *CodeExchange, c *ClientCreds) { x.Resource = "https://other.example/mcp" }, "invalid_target", "resource"},
		"a resource suffix":    {func(r *tokRig, x *CodeExchange, c *ClientCreds) { x.Resource += "/" }, "invalid_target", "resource"},
		"no resource":          {func(r *tokRig, x *CodeExchange, c *ClientCreds) { x.Resource = "" }, "invalid_request", "request"},
		"another client":       {func(r *tokRig, x *CodeExchange, c *ClientCreds) { *c = other(r) }, "invalid_grant", "client_binding"},
		"a wrong secret":       {func(r *tokRig, x *CodeExchange, c *ClientCreds) { c.Secret = "ccs_wrong" }, "invalid_client", "client"},
		"no secret":            {func(r *tokRig, x *CodeExchange, c *ClientCreds) { c.Secret = "" }, "invalid_client", "client"},
		"an unknown client":    {func(r *tokRig, x *CodeExchange, c *ClientCreds) { c.ID = "cli_nope" }, "invalid_client", "client"},
	} {
		r := newTok(t)
		code := r.code(t, tVerifier)
		x, cr := r.good(code), r.creds()
		c.mut(r, &x, &cr)
		_, err := r.a.ExchangeCode(cr, x)
		wantTokErr(t, name, err, c.code, c.reason)
		if gl, _ := r.s.List(); len(gl) != 0 {
			t.Errorf("%s: a grant was made", name)
		}
	}
}

func TestACodeIsSpentEvenByAFailedCheckButNotByAnUnauthenticatedClient(t *testing.T) {
	r := newTok(t)
	code := r.code(t, tVerifier)
	bad := ClientCreds{ID: r.cid, Secret: "ccs_wrong"}
	if _, err := r.a.ExchangeCode(bad, r.good(code)); err == nil {
		t.Fatal("a wrong secret was accepted")
	}
	x := r.good(code)
	x.Verifier = strings.Repeat("w", 43)
	if _, err := r.a.ExchangeCode(r.creds(), x); err == nil { // the code is now spent by the failed check
		t.Fatal("a wrong verifier was accepted")
	}
	if _, err := r.a.ExchangeCode(r.creds(), r.good(code)); err == nil {
		t.Error("the right exchange worked after a failed check spent the code")
	}
	// a request that did not name the code's own parts is refused before the code is touched
	code2 := r.code(t, tVerifier)
	x = r.good(code2)
	x.Resource = ""
	if _, err := r.a.ExchangeCode(r.creds(), x); err == nil {
		t.Fatal("no resource accepted")
	}
	if _, err := r.a.ExchangeCode(r.creds(), r.good(code2)); err != nil {
		t.Errorf("a malformed request spent the code: %v", err)
	}
}

func TestACodeOlderThanSixtySecondsIsRefused(t *testing.T) {
	r := newTok(t)
	code := r.code(t, tVerifier)
	r.c.t = r.c.t.Add(CodeLifeAuth)
	_, err := r.a.ExchangeCode(r.creds(), r.good(code))
	wantTokErr(t, "an old code", err, "invalid_grant", "code")
}

func TestAnUnknownOrForeignCodeIsInvalidGrant(t *testing.T) {
	r := newTok(t)
	for _, c := range []string{"cac_nothing", "x", strings.Repeat("a", 5000)} {
		_, err := r.a.ExchangeCode(r.creds(), r.good(c))
		wantTokErr(t, "an unknown code", err, "invalid_grant", "code")
	}
	_, err := r.a.ExchangeCode(r.creds(), r.good(""))
	wantTokErr(t, "an empty code", err, "invalid_request", "request")
}

func TestTheGrantLimitIsAClosedRefusalNotAnError500(t *testing.T) {
	r := newTok(t)
	for i := 0; i < MaxGrantsPerOwner; i++ {
		if _, err := r.a.ExchangeCode(r.creds(), r.good(r.code(t, tVerifier))); err != nil {
			t.Fatal(err)
		}
	}
	_, err := r.a.ExchangeCode(r.creds(), r.good(r.code(t, tVerifier)))
	wantTokErr(t, "the fourth grant", err, "invalid_grant", "limit")
}

func TestARefreshThroughTheAuthorizerRotatesReplaysAndRevokes(t *testing.T) {
	r := newTok(t)
	first, err := r.a.ExchangeCode(r.creds(), r.good(r.code(t, tVerifier)))
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.a.RefreshToken(r.creds(), first.Pair.Refresh, "")
	if err != nil || res.Outcome != "refreshed" || res.GrantID != first.GrantID || res.Pair.Refresh == first.Pair.Refresh {
		t.Fatalf("%+v %v", res, err)
	}
	again, err := r.a.RefreshToken(r.creds(), first.Pair.Refresh, tRes)
	if err != nil || again.Outcome != "replayed" || again.Pair != res.Pair {
		t.Fatalf("the replay: %+v %v", again, err)
	}
	r.c.t = r.c.t.Add(RefreshGrace + time.Second)
	_, err = r.a.RefreshToken(r.creds(), first.Pair.Refresh, "")
	wantTokErr(t, "reuse", err, "invalid_grant", "reuse_revoked")
	_, err = r.a.RefreshToken(r.creds(), res.Pair.Refresh, "")
	wantTokErr(t, "after the revoke", err, "invalid_grant", "revoked")
	for name, c := range map[string]struct {
		cr  ClientCreds
		tok string
		res string
		ec  string
	}{
		"a wrong secret": {ClientCreds{ID: r.cid, Secret: "ccs_x"}, res.Pair.Refresh, "", "invalid_client"},
		"no token":       {r.creds(), "", "", "invalid_request"},
	} {
		_, err := r.a.RefreshToken(c.cr, c.tok, c.res)
		var te *TokenError
		if !errors.As(err, &te) || te.Code != c.ec {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestARefreshOfAnotherClientsTokenIsInvalidGrantAndSpendsNothing(t *testing.T) {
	r := newTok(t)
	first, _ := r.a.ExchangeCode(r.creds(), r.good(r.code(t, tVerifier)))
	id, sec, _ := r.s.CreateClient([]string{tRedir})
	_, err := r.a.RefreshToken(ClientCreds{ID: id, Secret: sec}, first.Pair.Refresh, "")
	wantTokErr(t, "another client", err, "invalid_grant", "unknown")
	if _, err := r.a.RefreshToken(r.creds(), first.Pair.Refresh, ""); err != nil {
		t.Errorf("the owner's token after the other client's try: %v", err)
	}
	_, err = r.a.RefreshToken(r.creds(), first.Pair.Refresh, "https://other.example/mcp")
	wantTokErr(t, "another resource", err, "invalid_target", "resource")
}

// The record states the choices S3 made where the ADR was silent, and the bounds it names are the code's.
func TestTheADRRecordsWhatS3BuiltAndWhatItLeavesOut(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-039-connector-oauth.md")
	if err != nil {
		t.Fatal(err)
	}
	adr := string(b)
	i := strings.Index(adr, "**S3, `/token`")
	if i < 0 {
		t.Fatal("the ADR has no S3 as-built paragraph")
	}
	s3 := adr[i:]
	for _, want := range []string{"`resource` is required", "no public client", "same pair", "the last **8** retired refresh tokens", "`retired_refresh`", "does **not** revoke the grant", "no rate limit", "`reuse_revoked`", "review #1990 P3-1", "`invalid_target`", "never both"} {
		if !strings.Contains(s3, want) {
			t.Errorf("the S3 record lacks %q", want)
		}
	}
	if maxRetired != 8 || RefreshGrace != 60*time.Second {
		t.Errorf("the code's bounds are not the record's: %d %v", maxRetired, RefreshGrace)
	}
}

// The owner of a grant is the owner of the consent, not a name the exchange knows (A1: several people).
func TestTheGrantBelongsToTheOwnerOfTheConsent(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	c := &clock{t: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)}
	s, err := Open(dir+"/oauth.json", []string{tOwner, "alice"}, WithClock(c.now))
	if err != nil {
		t.Fatal(err)
	}
	cid, secret, _ := s.CreateClient([]string{tRedir})
	a := NewAuthorizer(s, AuthorizerConfig{Origin: tOrigin, Resource: tRes, Owner: "alice", Now: c.now})
	r := &tokRig{a: a, s: s, c: c, cid: cid, secret: secret}
	res, err := a.ExchangeCode(r.creds(), r.good(r.code(t, tVerifier)))
	if err != nil {
		t.Fatal(err)
	}
	if gi, err := s.Lookup(res.Pair.Access); err != nil || gi.Owner != "alice" {
		t.Errorf("%+v %v", gi, err)
	}
}
