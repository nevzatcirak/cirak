package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/console/loginstate"
)

// LOGIN-L2b-2 (task #2232, D161): the Bridge's half of the console login's writes.

type loginSockRig struct {
	svc  *loginService
	st   *loginstate.Store
	set  loginstate.Settings
	cons *consoleRig
}

func newLoginSockRig(t *testing.T, mode string) *loginSockRig {
	t.Helper()
	r, st, set := loginRig(t, mode)
	cfg, err := console.ConfigFromEnv(func(k string) string { return r.deps.env(k) })
	if err != nil {
		t.Fatal(err)
	}
	return &loginSockRig{svc: &loginService{cfg: &cfg, uid: os.Geteuid(), userGate: func() (string, string) { return "", "" }}, st: st, set: set, cons: r}
}

func (l *loginSockRig) post(path, body string, mods ...func(*http.Request)) (int, map[string]any) {
	r := httptest.NewRequest("POST", path, bytes.NewReader([]byte(body)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Cirak-Operator", "maintainer")
	for _, m := range mods {
		if m != nil {
			m(r)
		}
	}
	w := httptest.NewRecorder()
	l.svc.ServeHTTP(w, r)
	var o map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &o)
	return w.Code, o
}

func TestTheLoginSocketMakesATestTicketAndTheShellsTicketCommandAgreesWithIt(t *testing.T) {
	l := newLoginSockRig(t, "both")
	code, o := l.post("/login/test", `{}`)
	tk, _ := o["ticket"].(string)
	if code != 200 || len(tk) != 32 {
		t.Fatalf("%d %v", code, o)
	}
	if err := l.st.TakeTicket(tk); err != nil {
		t.Fatalf("a test ticket from the socket opens the test route's check: %v", err)
	}
	b, _ := os.ReadFile(l.st.Path + ".audit")
	if !strings.Contains(string(b), `"action":"ticket"`) || !strings.Contains(string(b), `"operator":"maintainer"`) || strings.Contains(string(b), tk) {
		t.Fatalf("audit: %s", b)
	}
}

func TestTheLoginSocketTurnsOnOnlyWithATestOfTheCurrentSettingsAndTheShellCode(t *testing.T) {
	l := newLoginSockRig(t, "both")
	shell, _ := l.st.NewCode()
	if code, o := l.post("/login/on", `{"code":"`+shell+`"}`); code != 409 || o["reason"] != "login_not_tested" {
		t.Fatalf("no test: %d %v", code, o)
	}
	if err := l.st.Test(l.set, "abc-123"); err != nil {
		// the sub of the rig's provider
		r, _ := l.st.Read()
		t.Fatalf("%v %+v", err, r)
	}
	if code, o := l.post("/login/on", `{"code":"`+strings.Repeat("0", 20)+`"}`); code != 403 || o["reason"] != "login_no_code" {
		t.Fatalf("a wrong code: %d %v", code, o)
	}
	if code, _ := l.post("/login/on", `{}`); code != 400 {
		t.Fatalf("no code: %d", code)
	}
	if code, o := l.post("/login/on", `{"code":"`+shell+`"}`); code != 200 || len(o) != 0 {
		t.Fatalf("on: %d %v", code, o)
	}
	if r, _ := l.st.Read(); r.State != loginstate.On {
		t.Fatalf("%+v", r)
	}
	if code, o := l.post("/login/on", `{"code":"`+shell+`"}`); code != 403 {
		t.Fatalf("the code twice: %d %v", code, o)
	}
	b, _ := os.ReadFile(l.st.Path + ".audit")
	if strings.Contains(string(b), shell) || strings.Count(string(b), `"action":"on"`) != 4 {
		t.Fatalf("audit: %s", b)
	}
}

func TestTheLoginSocketNeverTurnsTheLastWayInOffAndOffWorksUnderBoth(t *testing.T) {
	l := newLoginSockRig(t, "oidc")
	_ = l.st.Test(l.set, "abc-123")
	_ = l.st.On(l.set)
	if code, o := l.post("/login/off", `{}`); code != 409 || o["reason"] != "login_last_way_in" {
		t.Fatalf("off under oidc: %d %v", code, o)
	}
	if r, _ := l.st.Read(); r.State != loginstate.On {
		t.Fatal("the console turned the last way in off")
	}
	// the shell's reset keeps working whatever the page did
	if err := l.st.Reset(); err != nil {
		t.Fatal(err)
	}
	b := newLoginSockRig(t, "both")
	_ = b.st.Test(b.set, "abc-123")
	_ = b.st.On(b.set)
	if code, _ := b.post("/login/off", `{}`); code != 200 {
		t.Fatalf("off under both: %d", code)
	}
}

func TestTheLoginSocketLinkNeedsTheCodeAndGivesALinkTicketOnly(t *testing.T) {
	l := newLoginSockRig(t, "both")
	if code, _ := l.post("/login/link", `{}`); code != 400 {
		t.Fatalf("no code: %d", code)
	}
	shell, _ := l.st.NewCode()
	code, o := l.post("/login/link", `{"code":"`+shell+`"}`)
	tk, _ := o["ticket"].(string)
	if code != 200 || len(tk) != 32 {
		t.Fatalf("%d %v", code, o)
	}
	if err := l.st.TakeTicket(tk); err == nil {
		t.Fatal("a link ticket opened the test route")
	}
	if err := l.st.TakeTicketFor(tk, loginstate.KindLink); err != nil {
		t.Fatal(err)
	}
}

func TestTheLoginSocketRefusesEverythingElseBeforeTheStateIsTouched(t *testing.T) {
	l := newLoginSockRig(t, "both")
	cases := map[string]struct {
		path, body string
		mod        func(*http.Request)
		status     int
	}{
		"GET":             {"/login/test", `{}`, func(r *http.Request) { r.Method = "GET" }, 405},
		"PUT":             {"/login/test", `{}`, func(r *http.Request) { r.Method = "PUT" }, 405},
		"another path":    {"/login/reset", `{}`, nil, 404},
		"a trailing /":    {"/login/test/", `{}`, nil, 404},
		"a query":         {"/login/test?a=1", `{}`, nil, 404},
		"no operator":     {"/login/test", `{}`, func(r *http.Request) { r.Header.Del("X-Cirak-Operator") }, 403},
		"a bad operator":  {"/login/test", `{}`, func(r *http.Request) { r.Header.Set("X-Cirak-Operator", "a b;") }, 403},
		"not json":        {"/login/test", `{}`, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, 400},
		"a body field":    {"/login/test", `{"x":1}`, nil, 400},
		"a code on test":  {"/login/test", `{"code":"` + strings.Repeat("a", 20) + `"}`, nil, 400},
		"a code on off":   {"/login/off", `{"code":"` + strings.Repeat("a", 20) + `"}`, nil, 400},
		"no code on on":   {"/login/on", `{}`, nil, 400},
		"no code on link": {"/login/link", `{}`, nil, 400},
	}
	for name, c := range cases {
		if code, _ := l.post(c.path, c.body, c.mod); code != c.status {
			t.Errorf("%s: %d, want %d", name, code, c.status)
		}
	}
	if _, err := os.Stat(l.st.Path); err == nil {
		t.Error("a refusal wrote the state file")
	}
	// the same-user rule and a service with no provider
	l.svc.userGate = func() (string, string) { return "same_user", "x" }
	if code, _ := l.post("/login/test", `{}`); code != 403 {
		t.Errorf("the same-user rule: %d", code)
	}
	l.svc.userGate = func() (string, string) { return "", "" }
	l.svc.cfg = nil
	if code, o := l.post("/login/test", `{}`); code != 409 || o["reason"] != "no_provider" {
		t.Errorf("no provider: %d %v", code, o)
	}
}

func TestTheLoginSocketIsNotOpenedWithoutAProviderOrOnAForeignPlace(t *testing.T) {
	env := func(k string) string {
		if k == console.EnvLoginSocket {
			return "/tmp/cx136/never.sock"
		}
		return ""
	}
	if sk, err := openLoginSocket(env, loginServiceFromEnv(env), false); sk != nil || err != nil { // said and ignored: a typo in the console's settings must not take the Bridge down (FIX-2234)
		t.Fatalf("a socket with no console configuration: %v %v", sk, err)
	}
	if s, err := openLoginSocket(env, nil, true); s != nil || err != nil {
		t.Fatalf("a read-only process: %v %v", s, err)
	}
	if s, err := openLoginSocket(func(string) string { return "" }, nil, false); s != nil || err != nil {
		t.Fatalf("unset: %v %v", s, err)
	}
	clash := func(k string) string {
		if k == console.EnvLoginSocket || k == console.EnvProfilesSocket {
			return "/tmp/cx136/same.sock"
		}
		return ""
	}
	if _, err := openLoginSocket(clash, &loginService{}, false); err == nil {
		t.Fatal("two write surfaces on one socket")
	}
}

func TestTheShellsCodeCommandMakesOneCodeAndAuditsItWithoutTheCode(t *testing.T) {
	r, st, _ := loginRig(t, "both")
	if code := runConsoleLogin([]string{"code"}, r.deps); code != 0 {
		t.Fatalf("%d %q", code, r.errb.String())
	}
	out := r.out.String()
	i := strings.LastIndex(strings.TrimSpace(out), "\n")
	c := strings.TrimSpace(out[i:])
	if len(c) != 20 {
		t.Fatalf("%q", out)
	}
	b, _ := os.ReadFile(st.Path + ".audit")
	if !strings.Contains(string(b), `"action":"code"`) || strings.Contains(string(b), c) {
		t.Fatalf("%s", b)
	}
}

func TestAnImpossibleLinkSpendsNoCodeAtTheSocketAndTheAnswerCarriesTheLinkedHashes(t *testing.T) {
	l := newLoginSockRig(t, "oidc")
	shell, _ := l.st.NewCode()
	if code, o := l.post("/login/link", `{"code":"`+shell+`"}`); code != 409 || o["reason"] != "login_last_way_in" {
		t.Fatalf("under oidc: %d %v", code, o)
	}
	if r, _ := l.st.Read(); r.CodeHash == "" {
		t.Fatal("the refused link spent the code")
	}
	b := newLoginSockRig(t, "both")
	for _, s := range []string{"b", "c"} {
		_ = b.st.Link("both", []string{"abc-123"}, s)
	}
	if code, o := b.post("/login/test", `{}`); code != 200 {
		t.Fatalf("%d %v", code, o)
	} else if hs, _ := o["linked"].([]any); len(hs) != 2 || hs[0] != loginstate.SubHash(b.svc.cfg.Providers[0].Issuer, "b") {
		t.Fatalf("the linked hashes: %v", o)
	}
	_ = b.st.Link("both", []string{"abc-123"}, "d")
	shell, _ = b.st.NewCode()
	if code, o := b.post("/login/link", `{"code":"`+shell+`"}`); code != 409 || o["reason"] != "login_link_full" {
		t.Fatalf("a full list: %d %v", code, o)
	}
}

func TestStatusListsTheLinkedIdentitiesAsHashesNeverTheSubject(t *testing.T) {
	r, st, _ := loginRig(t, "both")
	_ = st.Link("both", []string{"abc-123"}, "second-sub")
	r.out.Reset()
	if code := runConsoleLogin([]string{"status"}, r.deps); code != 0 || !strings.Contains(r.out.String(), "linked identities (1): ") || strings.Contains(r.out.String(), "second-sub") {
		t.Fatalf("%d %q", code, r.out.String())
	}
}

func TestTheLoginSocketUnlinksByHashAndRefusesWhatIsNotLinkedOrTheLastWayIn(t *testing.T) {
	l := newLoginSockRig(t, "both")
	cfgSubs := []string{"abc-123"}
	for _, s := range []string{"second-sub", "third-sub"} {
		if err := l.st.Link("both", cfgSubs, s); err != nil {
			t.Fatal(err)
		}
	}
	issuer := l.svc.cfg.Providers[0].Issuer
	h2, h3 := loginstate.SubHash(issuer, "second-sub"), loginstate.SubHash(issuer, "third-sub")
	// an id that is not linked, and a configured identity's hash, are refused with a closed word and change nothing
	for _, id := range []string{strings.Repeat("0", 12), loginstate.SubHash(issuer, "abc-123")} {
		if code, o := l.post("/login/unlink/"+id, `{}`); code != 409 || o["reason"] != "login_no_identity" {
			t.Fatalf("%s: %d %v", id, code, o)
		}
	}
	if r, _ := l.st.Read(); len(r.Linked) != 2 {
		t.Fatalf("a refused unlink changed the state: %v", r.Linked)
	}
	// a path that is not twelve hex digits, a code, a body, a path without the id, and an id on another action do not exist
	for _, bad := range []struct{ p, b string }{{"/login/unlink/" + h2[:11], `{}`}, {"/login/unlink/" + strings.ToUpper(h2), `{}`}, {"/login/unlink", `{}`}, {"/login/unlink/" + h2 + "/x", `{}`}, {"/login/off/" + h2, `{}`}, {"/login/test/" + h2, `{}`}} {
		if code, _ := l.post(bad.p, bad.b); code != 404 {
			t.Errorf("%s: %d", bad.p, code)
		}
	}
	if code, o := l.post("/login/unlink/"+h2, `{"code":"0123456789abcdef0123"}`); code != 400 {
		t.Errorf("a code on unlink: %d %v", code, o)
	}
	code, o := l.post("/login/unlink/"+h2, `{}`)
	if code != 200 {
		t.Fatalf("%d %v", code, o)
	}
	r, _ := l.st.Read()
	if len(r.Linked) != 1 || r.Linked[0] != "third-sub" || r.State != loginstate.Draft {
		t.Fatalf("after the unlink: %+v", r)
	}
	if hs, _ := o["linked"].([]any); len(hs) != 1 || hs[0] != h3 {
		t.Errorf("the answer's hashes: %v", o)
	}
	b, _ := os.ReadFile(l.st.Path + ".audit")
	if !strings.Contains(string(b), `"action":"unlinked"`) || !strings.Contains(string(b), h2) || strings.Contains(string(b), "second-sub") || strings.Contains(string(b), "third-sub") {
		t.Errorf("audit: %s", b)
	}
	// under oidc the provider is the way in: an unlink would be the last way in only when no configured identity is left; the state decides
	o2 := newLoginSockRig(t, "oidc")
	_ = o2.st.Link("both", []string{"abc-123"}, "second-sub")
	if code, o := o2.post("/login/unlink/"+loginstate.SubHash(o2.svc.cfg.Providers[0].Issuer, "second-sub"), `{}`); code != 409 || o["reason"] != "login_last_way_in" {
		t.Errorf("under oidc: %d %v", code, o)
	}
}
