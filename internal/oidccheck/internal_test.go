package oidccheck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// A row that failed stays failed: a later pass of the same row (a second walk that happened to be right) never washes the failure out.
func TestARowThatFailedStaysFailed(t *testing.T) {
	c := &checker{rows: map[string]*Row{}}
	c.set(RowClaims, Fail, "first")
	c.set(RowClaims, Pass, "second")
	if r := c.rows[RowClaims]; r.Status != Fail || r.Detail != "first" {
		t.Errorf("row %+v", *r)
	}
	c.set(RowSub, Pass, "a")
	c.set(RowSub, Fail, "b")
	if c.rows[RowSub].Status != Fail {
		t.Error("a pass was not overwritten by a later failure")
	}
}

// A redirect that carries a code for another state is refused: the walk fails, so a provider (or an attacker in the path) cannot hand the checker somebody else's code.
type wrongState struct{ redirect string }

func (w wrongState) Authorize(context.Context, string) (Result, error) {
	u, _ := url.Parse(w.redirect + "?code=abc&state=not-mine")
	return Result{Redirect: u}, nil
}

func TestAWalkWithAnotherStateIsRefused(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	c := &checker{cfg: Config{Issuer: srv.URL, ClientID: "c", RedirectURI: "http://127.0.0.1:1/cb", Client: srv.Client(), Driver: wrongState{"http://127.0.0.1:1/cb"}}, rows: map[string]*Row{}}
	_, err := c.walk(context.Background(), discovery{AuthEndpoint: srv.URL + "/a", TokenEnd: srv.URL + "/t", JWKSURI: srv.URL + "/j"}, nil)
	if err == nil || !strings.Contains(err.Error(), "no code for this state") {
		t.Errorf("err %v", err)
	}
}

// The login-form finder answers only a form with a password field, and sends the hidden fields along.
func TestTheDriverAnswersOnlyAFormWithAPasswordField(t *testing.T) {
	d := &HTTPDriver{Username: "u", Password: "p"}
	base, _ := url.Parse("http://x.example/a/b")
	page := `<form action="/search"><input name="q" type="text"></form><form action="/login?x=1&amp;y=2" method="post"><input type="hidden" name="h" value="v&amp;w"><input name="username"><input name="password" type="password"></form>`
	act, f, ok := d.loginForm(page, base)
	if !ok || act != "http://x.example/login?x=1&y=2" || f.Get("h") != "v&w" || f.Get("username") != "u" || f.Get("password") != "p" || f.Get("q") != "" {
		t.Errorf("%v %v %v", act, f, ok)
	}
	if _, _, ok := d.loginForm(`<form action="/s"><input name="q"></form>`, base); ok {
		t.Error("a form without a password field was answered")
	}
}

// FIX-2117 (P2-1 of review #2116, and a P3): a redirect is the redirect URI exactly (its query is the provider's), never a URL that merely starts with it.
func TestARedirectIsTheRedirectURIExactlyNeverOneThatOnlyStartsWithIt(t *testing.T) {
	const want = "http://127.0.0.1:18999/cb"
	for loc, ok := range map[string]bool{
		want:                                  true,
		want + "?code=a&state=b":              true,
		want + "?error=access_denied#frag":    true,
		want + "evil":                         false,
		want + "/":                            false,
		want + ".evil.example":                false,
		"http://127.0.0.1:189990/cb?code=a":   false,
		"http://127.0.0.1:18999@evil.test/cb": false,
		"https://127.0.0.1:18999/cb?code=a":   false,
		"http://127.0.0.1:18999/CB?code=a":    false,
	} {
		u, err := url.Parse(loc)
		if err != nil {
			t.Fatal(err)
		}
		if got := sameRedirect(u, want); got != ok {
			t.Errorf("sameRedirect(%q) = %v, want %v", loc, got, ok)
		}
	}
	if sameRedirect(&url.URL{}, "") {
		t.Error("an empty redirect URI matches nothing")
	}
}

// FIX-2035 (P3-1 of review #2127): the call site of sameRedirect, through the real HTTPDriver against a stand-in that redirects through the look-alikes of the redirect URI. The walk must not stop at
// /callbackx or at /callback/ (a prefix and a trailing slash), and stops only at /callback itself, with the code and state the provider put on it.
func TestTheDriverDoesNotStopAtALookAlikeOfTheRedirectURI(t *testing.T) {
	var srv *httptest.Server
	var visited []string
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		visited = append(visited, r.URL.Path)
		switch r.URL.Path {
		case "/authorize":
			http.Redirect(w, r, srv.URL+"/callbackx?code=evil&state=s", http.StatusFound)
		case "/callbackx":
			http.Redirect(w, r, srv.URL+"/callback/?code=evil&state=s", http.StatusFound)
		case "/callback/":
			http.Redirect(w, r, srv.URL+"/callback?code=good&state=s", http.StatusFound)
		default:
			http.Error(w, "the walk went past the redirect URI", http.StatusTeapot)
		}
	}))
	defer srv.Close()
	d := NewHTTPDriver(srv.Client(), srv.URL+"/callback", "u", "p")
	res, err := d.Authorize(context.Background(), srv.URL+"/authorize")
	if err != nil {
		t.Fatalf("Authorize: %v (visited %v)", err, visited)
	}
	if res.Redirect == nil || res.Redirect.Path != "/callback" || res.Redirect.Query().Get("code") != "good" {
		t.Fatalf("stopped at %v, visited %v", res.Redirect, visited)
	}
	if strings.Join(visited, " ") != "/authorize /callbackx /callback/" {
		t.Errorf("visited %v", visited)
	}
}
