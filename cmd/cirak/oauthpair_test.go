package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/oauthstore"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-039 S2: `cirak oauth pair` and the wiring of the authorizer.

type fakeBridge struct {
	pending    []admin.PendingRequest
	paired     []string
	dropped    []string
	refuse     bool
	refuseDrop bool
	err        error
}

func (f *fakeBridge) call(_ context.Context, _ string, req admin.Request) (admin.Response, error) {
	if f.err != nil {
		return admin.Response{}, f.err
	}
	switch req.Op {
	case admin.OpOAuthPending:
		if f.refuse {
			return admin.Response{Outcome: "refused"}, nil
		}
		return admin.Response{Outcome: "ok", OAuthPending: f.pending}, nil
	case admin.OpOAuthDrop:
		f.dropped = append(f.dropped, req.RequestID)
		if f.refuseDrop {
			return admin.Response{Outcome: "refused", Error: &execution.Error{Code: "NOT_FOUND", Message: "no such pending request (it may have expired)"}}, nil
		}
		return admin.Response{Outcome: "dropped"}, nil
	case admin.OpOAuthPair:
		f.paired = append(f.paired, req.RequestID)
		return admin.Response{Outcome: "paired", PairingCode: "7K3M9XQ2RT"}, nil
	}
	return admin.Response{}, errors.New("unexpected op")
}

var twoPending = []admin.PendingRequest{
	{ID: "aaaaaaaaaaaaaaaa", ClientID: "cli_one", Redirect: "https://claude.ai/api/mcp/auth_callback", Fingerprint: "ABCD1234", ExpiresAt: "2026-12-26T12:10:00Z"},
	{ID: "bbbbbbbbbbbbbbbb", ClientID: "cli_one", Redirect: "https://claude.ai/api/mcp/auth_callback", Fingerprint: "WXYZ5678", ExpiresAt: "2026-12-26T12:11:00Z"},
}

func runPair(f *fakeBridge, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	env := func(k string) string {
		if k == "CIRAK_ADMIN_SOCKET" {
			return "/run/x.sock"
		}
		return ""
	}
	code := runOAuthPair(args, env, nil, f.call, &out, &errb)
	return code, out.String(), errb.String()
}

func TestPairListsTheWaitingRequestsWithTheirFingerprints(t *testing.T) {
	f := &fakeBridge{pending: twoPending}
	code, out, _ := runPair(f)
	if code != 0 || !strings.Contains(out, "ABCD1234") || !strings.Contains(out, "WXYZ5678") || strings.Contains(out, "7K3M") || len(f.paired) != 0 {
		t.Fatalf("%d %q paired=%v", code, out, f.paired)
	}
	if code, out, _ := runPair(&fakeBridge{}); code != 0 || !strings.Contains(out, "no authorization request is waiting") {
		t.Errorf("empty: %d %q", code, out)
	}
}

func TestPairWithAFingerprintIssuesTheCodeOfThatRequestOnly(t *testing.T) {
	f := &fakeBridge{pending: twoPending}
	code, out, _ := runPair(f, "wxyz5678")
	if code != 0 || !strings.Contains(out, "7K3M9XQ2RT") || len(f.paired) != 1 || f.paired[0] != "bbbbbbbbbbbbbbbb" {
		t.Fatalf("%d %q %v", code, out, f.paired)
	}
}

func TestPairRefusesAnUnknownOrAmbiguousFingerprintAndNeverPairsThen(t *testing.T) {
	f := &fakeBridge{pending: twoPending}
	if code, out, errs := runPair(f, "NOPE0000"); code != 1 || strings.Contains(out, "7K3M") || !strings.Contains(errs, "no waiting request") || len(f.paired) != 0 {
		t.Errorf("unknown: %d %q %q", code, out, errs)
	}
	dup := &fakeBridge{pending: []admin.PendingRequest{twoPending[0], twoPending[0]}}
	if code, _, errs := runPair(dup, "ABCD1234"); code != 1 || !strings.Contains(errs, "more than one") || len(dup.paired) != 0 {
		t.Errorf("ambiguous: %d %q", code, errs)
	}
}

func TestPairSaysSoWhenTheBridgeServesNoAuthorizationOrIsAway(t *testing.T) {
	if code, _, errs := runPair(&fakeBridge{refuse: true}); code != 1 || !strings.Contains(errs, "does not serve") {
		t.Errorf("%d %q", code, errs)
	}
	if code, _, errs := runPair(&fakeBridge{err: errors.New("dial: no such file")}); code != 1 || !strings.Contains(errs, "dial") {
		t.Errorf("%d %q", code, errs)
	}
	var out, errb bytes.Buffer
	if code := runOAuthPair(nil, func(string) string { return "" }, nil, (&fakeBridge{}).call, &out, &errb); code != 2 || !strings.Contains(errb.String(), "no admin socket") {
		t.Errorf("no socket: %d %q", code, errb.String())
	}
	if code, _, _ := runPair(&fakeBridge{}, "a", "b"); code != 2 {
		t.Errorf("two arguments: %d", code)
	}
}

func TestOAuthPairIsReachedFromTheOAuthCommandWithoutStoreOrOwnerFlags(t *testing.T) {
	var out, errb bytes.Buffer
	// no --store/--owner: the command must not ask for them (it would exit 2 with "--store and --owner are required")
	code := runOAuth([]string{"pair", "--socket", "/nonexistent/x.sock"}, &out, &errb, nil)
	if strings.Contains(errb.String(), "--store and --owner are required") {
		t.Fatalf("pair asked for the store: %q", errb.String())
	}
	if code != 1 {
		t.Errorf("exit %d for a socket that is not there, want 1 (%q)", code, errb.String())
	}
}

func oauthIngress(t *testing.T, mode security.AuthMode) ingress {
	t.Helper()
	rem, err := security.NewRemoteWithMode("https://cirak.example", "operator", nowPlusHour(), security.DefaultTokenMaxLifetime, mode)
	if mode == security.ModeOAuth {
		rem, err = security.NewRemoteWithMode("https://cirak.example", "operator", zeroTime(), security.DefaultTokenMaxLifetime, mode)
	}
	if err != nil {
		t.Fatal(err)
	}
	return ingress{remote: rem, authMode: mode}
}

func TestBearerModeOpensNoStoreAndOAuthModeNeedsOne(t *testing.T) {
	envOf := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	az, err := openOAuth(envOf(map[string]string{"CIRAK_OAUTH_STORE": t.TempDir() + "/x.json"}), oauthIngress(t, security.ModeBearer))
	if az != nil || err != nil {
		t.Errorf("bearer: %v %v", az, err)
	}
	if az, err := openOAuth(envOf(nil), ingress{}); az != nil || err != nil {
		t.Errorf("local: %v %v", az, err)
	}
	for _, mode := range []security.AuthMode{security.ModeBoth, security.ModeOAuth} {
		if _, err := openOAuth(envOf(nil), oauthIngress(t, mode)); err == nil || !strings.Contains(err.Error(), "CIRAK_OAUTH_STORE") {
			t.Errorf("%s without a store: %v", mode, err)
		}
		if _, err := openOAuth(envOf(map[string]string{"CIRAK_OAUTH_STORE": "relative/x.json"}), oauthIngress(t, mode)); err == nil {
			t.Errorf("%s with a relative path was opened", mode)
		}
	}
}

func nowPlusHour() time.Time { return time.Now().Add(time.Hour) }
func zeroTime() time.Time    { return time.Time{} }

// The S0 lesson (#1239): a test that builds the pieces by hand does not show that main wires them. Here the mux is the one main serves, the authorizer is the one openOAuth builds from the
// environment, and attachOAuth is the call main makes; a source pin keeps main from dropping either.
func TestTheBridgeServesAuthorizeThroughTheRealMuxAndPairsThroughTheAdminSide(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	srv := &mcp.Server{Token: ""}
	ts := httptest.NewUnstartedServer(bridgeMux(srv, security.ModeOAuth))
	ts.StartTLS()
	defer ts.Close()
	rem, err := security.NewRemoteWithMode(ts.URL, "operator", time.Time{}, security.DefaultTokenMaxLifetime, security.ModeOAuth)
	if err != nil {
		t.Fatal(err)
	}
	srv.Remote = rem
	env := func(k string) string {
		if k == "CIRAK_OAUTH_STORE" {
			return filepath.Join(dir, "grants.json")
		}
		return ""
	}
	az, err := openOAuth(env, ingress{remote: rem, authMode: security.ModeOAuth})
	if err != nil || az == nil {
		t.Fatalf("%v %v", az, err)
	}
	adm := &admin.Server{}
	attachOAuth(srv, adm, az)
	if adm.OAuth == nil || srv.OAuth == nil {
		t.Fatal("attachOAuth left a side unwired")
	}
	st, err := oauthstore.Open(filepath.Join(dir, "grants.json"), []string{"operator"})
	if err != nil {
		t.Fatal(err)
	}
	cb := "https://claude.ai/api/mcp/auth_callback"
	cid, _, err := st.CreateClient([]string{cb})
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256([]byte("v"))
	q := url.Values{"response_type": {"code"}, "client_id": {cid}, "redirect_uri": {cb}, "code_challenge": {base64.RawURLEncoding.EncodeToString(h[:])}, "code_challenge_method": {"S256"}, "resource": {ts.URL + "/mcp"}}
	res, err := ts.Client().Get(ts.URL + "/authorize?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(body), "cirak oauth pair") {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	pend := adm.OAuth.PendingRequests()
	if len(pend) != 1 || !strings.Contains(string(body), pend[0].Fingerprint) {
		t.Fatalf("the operator side does not see the request the page shows: %+v", pend)
	}
	if code, err := adm.OAuth.Pair(pend[0].ID); err != nil || len(code) != 10 {
		t.Errorf("%q %v", code, err)
	}
	// bearer mode never wires it
	srv2 := &mcp.Server{}
	attachOAuth(srv2, &admin.Server{}, nil)
	if srv2.OAuth != nil {
		t.Error("a nil authorizer was attached")
	}
}

func TestMainOpensTheStoreAndAttachesIt(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, want := range []string{"openOAuth(env, cfg)", "attachOAuth(mcpServer, adminServer, oauthAz)"} {
		if !strings.Contains(src, want) {
			t.Errorf("main.go no longer has %q", want)
		}
	}
	if strings.Index(src, "attachOAuth(") > strings.Index(src, "newMCPHTTPServer(") {
		t.Error("the authorizer is attached after the server is built")
	}
}

// FIX-2019 (D143): `cirak oauth pair --drop <fingerprint>` ends the waiting request with that fingerprint; it never pairs.
func TestPairDropEndsTheRequestWithThatFingerprintAndPairsNothing(t *testing.T) {
	f := &fakeBridge{pending: twoPending}
	code, out, errs := runPair(f, "--drop", "wxyz5678")
	if code != 0 || len(f.dropped) != 1 || f.dropped[0] != "bbbbbbbbbbbbbbbb" || len(f.paired) != 0 || strings.Contains(out, "7K3M") || !strings.Contains(out, "dropped") {
		t.Fatalf("%d %q %q dropped=%v paired=%v", code, out, errs, f.dropped, f.paired)
	}
}

func TestPairDropOfASharedFingerprintDropsEveryRequestWithItAndAnUnknownOneDropsNothing(t *testing.T) {
	dup := &fakeBridge{pending: []admin.PendingRequest{twoPending[0], {ID: "cccccccccccccccc", ClientID: "cli_one", Redirect: twoPending[0].Redirect, Fingerprint: "ABCD1234"}, twoPending[1]}}
	if code, _, errs := runPair(dup, "--drop", "ABCD1234"); code != 0 || len(dup.dropped) != 2 {
		t.Errorf("shared: %d %q dropped=%v", code, errs, dup.dropped)
	}
	f := &fakeBridge{pending: twoPending}
	if code, _, errs := runPair(f, "--drop", "NOPE0000"); code != 1 || !strings.Contains(errs, "no waiting request") || len(f.dropped) != 0 {
		t.Errorf("unknown: %d %q %v", code, errs, f.dropped)
	}
	if code, _, _ := runPair(f, "--drop"); code != 2 || len(f.dropped) != 0 {
		t.Errorf("no fingerprint: %d", code)
	}
	if code, _, _ := runPair(f, "--drop", "a", "b"); code != 2 || len(f.dropped) != 0 {
		t.Errorf("two fingerprints: %d", code)
	}
}

func TestPairDropSaysSoWhenTheBridgeRefusesTheDrop(t *testing.T) {
	f := &fakeBridge{pending: twoPending, refuseDrop: true}
	if code, _, errs := runPair(f, "--drop", "ABCD1234"); code != 1 || errs == "" {
		t.Errorf("%d %q", code, errs)
	}
}
