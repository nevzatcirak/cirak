//go:build unix

package console

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/console/loginstate"
	"github.com/nevzatcirak/cirak/internal/oidccheck"
)

// KEYCLOAK-CI (task #2303): the gate's whole sign-in, driven over HTTP against a REAL Keycloak container, the way a person following docs/deploy/LOGIN_KEYCLOAK.md would meet it. The realm,
// the client (with the fields the guide tells a person to enter) and three users are made through Keycloak's own admin API with throw-away values; the gate is the real `Gate` with the real
// `oidcLogin` and the real loginstate, built as the guide's "Keycloak on a private address" route builds it (a provider of `console.login_providers` with `console.login_allow_private_issuer`):
// the container is on 127.0.0.1, so the client is the gate's own `publicOnlyTransport(true)` with only a CA added to trust the container's throw-away certificate.
//
// It runs ONLY on a GitHub Actions runner (GITHUB_ACTIONS=true, which has a Docker daemon of its own) or where CIRAK_KEYCLOAK_CI=1 is set on purpose, and not under -race (one container, once). On a
// worker host it skips: no test of this repository touches a host's Docker daemon. The image is the official one, pinned by digest, the same as internal/oidccheck's. It never contacts anybody's
// Keycloak: the container is made here, listens on 127.0.0.1 only and is removed at the end. NO secret of the container (the admin password, the client secret, a user's password, a token) is
// ever logged: only what Keycloak says about itself (its discovery fields, the names of claims) and what the gate answers.

// kcImage is Keycloak 26.8.4 from the official repository, by the digest of its manifest list (the one internal/oidccheck's test uses; a test pins that they are the same).
const kcImage = "quay.io/keycloak/keycloak@sha256:d6fa62cdbf02f731d58ecc23d26dc90d3696a7bd839d6452189ad19b454bb165"

const (
	kcRealm    = "cirak-gate"
	kcClientID = "cirak-console"
)

type kcUser struct{ name, pass, id string }

type kcServer struct {
	t      *testing.T
	name   string
	port   int
	base   string // https://127.0.0.1:PORT
	pool   *x509.CertPool
	hc     *http.Client
	admin  kcUser
	secret string // the client's secret, throw-away
	cid    string // the client's id inside Keycloak (its uuid)
	users  map[string]*kcUser
}

func (k *kcServer) issuer() string { return k.base + "/realms/" + kcRealm }

func TestKeycloakContainerSignsTheGateInThroughTheWholeGuide(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") != "true" && os.Getenv("CIRAK_KEYCLOAK_CI") != "1" {
		t.Skip("runs only on a GitHub Actions runner (or with CIRAK_KEYCLOAK_CI=1): it needs a Docker daemon of its own")
	}
	if kcRaceBuild {
		t.Skip("runs once, not under -race")
	}
	if h := os.Getenv("DOCKER_HOST"); strings.Contains(h, "cirak-ws") {
		t.Fatalf("DOCKER_HOST names the workspace daemon of a Cirak host: %q", h)
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatal("docker is not installed on this runner: the Keycloak case would go unrun")
	}
	kc := startKeycloak(t)
	kc.makeRealm()
	r := newKCRig(t, kc, "gate", kc.secret, "", "alice")
	var step = func(name string, f func(t *testing.T)) {
		t.Helper()
		if !t.Run(name, f) {
			t.Fatalf("stopped at %q: the steps after it depend on it", name)
		}
	}

	step("what Keycloak says of itself is what the guide says", func(t *testing.T) { kc.checkDiscovery(t) })
	step("Keycloak refuses a wrong redirect address and a login without PKCE (Step 2)", func(t *testing.T) { kc.checkRefusals(t) })

	step("a draft provider lets nobody in (Step 4 and 5)", func(t *testing.T) {
		if w := serve(r.g, bare("GET", loginStart)); w.Code != http.StatusNotFound || !r.jr.has("refused", reasonOff) {
			t.Fatalf("start of a draft provider: %d %q", w.Code, w.Body.String())
		}
	})

	step("the test (Step 5): alice signs in at Keycloak, no session is made, the provider is tested", func(t *testing.T) {
		w := r.test(t)
		if w.Code != http.StatusOK || cookieOf(w, sessionCookie) != nil || !strings.Contains(w.Body.String(), "The login test passed") || !r.jr.has("tested", "") {
			t.Fatalf("the test: %d %q", w.Code, w.Body.String())
		}
		rec, _ := r.st.Read()
		if rec.State != loginstate.Tested {
			t.Fatalf("state %q", rec.State)
		}
		t.Logf("the page after a passed test says: %q", strings.TrimSpace(w.Body.String()))
	})

	step("a test by a person who is not on the list is refused (Step 5: 'forbidden')", func(t *testing.T) {
		r.drv = kc.driver("bob")
		tk, err := r.st.NewTicket()
		if err != nil {
			t.Fatal(err)
		}
		w := serve(r.g, bare("GET", loginTest+"?ticket="+tk))
		st := cookieOf(w, stateCookie)
		res, err := r.drv.Authorize(context.Background(), w.Header().Get("Location"))
		if err != nil || res.Redirect == nil {
			t.Fatalf("keycloak's part: %v", err)
		}
		cb := r.callback(res.Redirect, st)
		if cb.Code != http.StatusForbidden || !r.jr.has("refused", reasonIdentity) {
			t.Fatalf("the second person's test: %d %q", cb.Code, cb.Body.String())
		}
		t.Logf("the page for a refused person says: %q", strings.TrimSpace(cb.Body.String()))
		r.drv = kc.driver("alice")
		if rec, _ := r.st.Read(); rec.State != loginstate.Tested {
			t.Fatalf("a refused test changed the state: %q", rec.State)
		}
		r.test(t) // the real person tests again
	})

	step("turn it on (Step 6) and sign in", func(t *testing.T) {
		if err := r.st.On(r.state.settings()); err != nil {
			t.Fatal(err)
		}
		if !r.state.SignIn() {
			t.Fatal("the provider is not on")
		}
		sess := r.login(t)
		if !r.g.oidc.sessionGood(sess) {
			t.Fatal("the session is not good")
		}
		if w := serve(r.g, bare("GET", "/", sess)); w.Code == http.StatusForbidden || w.Code == http.StatusFound && strings.Contains(w.Header().Get("Location"), "/login") {
			t.Fatalf("a signed-in request was refused: %d", w.Code)
		}
	})

	step("the same gate WITHOUT the key console.login_allow_private_issuer cannot call a provider on 127.0.0.1: provider_address (the last section of the guide)", func(t *testing.T) {
		rp := newKCRig(t, kc, "gate", kc.secret, r.st.Path, "alice", false) // the same state file and the same secret path: the provider is on for it too
		if !rp.state.SignIn() {
			t.Fatal("the provider is not on for the gate without the key")
		}
		w := serve(rp.g, bare("GET", loginStart))
		if w.Code != http.StatusServiceUnavailable || !rp.jr.has("failed", reasonAddress) {
			t.Fatalf("without the key: %d %q (journal %+v)", w.Code, w.Body.String(), rp.jr.snapshot())
		}
		t.Logf("without the key the person sees %d %q and the journal says provider_address", w.Code, strings.TrimSpace(w.Body.String()))
	})

	step("sign out and in (Step 7)", func(t *testing.T) {
		sess, form := r.loginShowingForm(t)
		t.Logf("the first sign-in of this browser showed Keycloak's login form: %v", form)
		if w := serve(r.g, bare("GET", loginLogout, sess)); w.Code >= 400 {
			t.Fatalf("logout: %d", w.Code)
		}
		if r.g.oidc.sessionGood(sess) {
			t.Fatal("the session lived through a logout")
		}
		again, form := r.loginShowingForm(t)
		if !r.g.oidc.sessionGood(again) {
			t.Fatal("no sign-in after a sign-out")
		}
		t.Logf("after the console's logout, the next sign-in of the same browser showed Keycloak's login form: %v (the console's logout does not end Keycloak's own single sign-on session)", form)
	})

	step("a second person who is not on the list gets nothing (Step 8)", func(t *testing.T) {
		r.drv = kc.driver("bob")
		cb, st := r.walk(t)
		w := r.callback(cb, st)
		if w.Code != http.StatusForbidden || cookieOf(w, sessionCookie) != nil || !r.jr.has("refused", reasonIdentity) {
			t.Fatalf("bob: %d %q", w.Code, w.Body.String())
		}
		viaOIDC := false // Step 8 says the journal has a line with via=oidc and the reason identity
		for _, a := range r.jr.snapshot() {
			if a.Outcome == "refused" && a.Reason == reasonIdentity && a.Via == "oidc" {
				viaOIDC = true
			}
		}
		if !viaOIDC {
			t.Error("the journal line of a refused person has no via=oidc")
		}
		r.drv = kc.driver("carol") // and a user Keycloak knows and the console never heard of
		cb, st = r.walk(t)
		if w := r.callback(cb, st); w.Code != http.StatusForbidden || cookieOf(w, sessionCookie) != nil {
			t.Fatalf("carol: %d", w.Code)
		}
		r.drv = kc.driver("alice")
	})

	step("the step-up on Approve: Keycloak shows the login again and sends a fresh auth_time (L3)", func(t *testing.T) {
		sr := &stepRig{r.l2Rig}
		sess := r.login(t)
		// the same browser (the same cookie jar) as the sign-in: Keycloak has a single sign-on session for it, so only prompt=login can make it ask again
		route := serve(r.g, bare("GET", loginStepUp+"?request="+stepReq, sess))
		if route.Code != http.StatusFound {
			t.Fatalf("the step-up route: %d %q", route.Code, route.Body.String())
		}
		loc, _ := url.Parse(route.Header().Get("Location"))
		q := loc.Query()
		t.Logf("the gate's authorization request carries: prompt=%q max_age=%q code_challenge_method=%q scope=%q", q.Get("prompt"), q.Get("max_age"), q.Get("code_challenge_method"), q.Get("scope"))
		if q.Get("prompt") != "login" || q.Get("max_age") != "0" || q.Get("code_challenge_method") != "S256" {
			t.Fatalf("the step-up does not ask for a fresh login: %v", q)
		}
		st := cookieOf(route, stateCookie)
		res, err := r.drv.Authorize(context.Background(), route.Header().Get("Location"))
		if err != nil || res.Redirect == nil {
			t.Fatalf("keycloak's part: %v", err)
		}
		if !res.LoggedIn {
			t.Fatal("Keycloak did NOT show the login again for prompt=login: the step-up would rest on an old login")
		}
		cb := r.callback(res.Redirect, st, sess)
		if cb.Code != http.StatusOK || !r.jr.has("stepup", "") {
			t.Fatalf("the step-up callback: %d %q (journal %+v)", cb.Code, cb.Body.String(), r.jr.snapshot())
		}
		if !sr.ok(sess, stepReq) {
			t.Fatal("no approval is held after a fresh login at Keycloak")
		}
		if sr.ok(sess, stepReq) {
			t.Fatal("the approval is good twice")
		}
		// another person's login cannot be the step-up of alice's session
		r.drv = kc.driver("bob")
		route = serve(r.g, bare("GET", loginStepUp+"?request=req_kc_other_01", sess))
		st = cookieOf(route, stateCookie)
		res, err = r.drv.Authorize(context.Background(), route.Header().Get("Location"))
		if err != nil || res.Redirect == nil {
			t.Fatalf("keycloak's part (bob): %v", err)
		}
		if cb := r.callback(res.Redirect, st, sess); cb.Code != http.StatusForbidden || sr.ok(sess, "req_kc_other_01") {
			t.Fatalf("bob's login was taken as alice's step-up: %d", cb.Code)
		}
		r.drv = kc.driver("alice")
	})

	step("link a second person (bob), with a fresh login (Step 8, 'Link another sign-in')", func(t *testing.T) {
		r.drv = kc.driver("bob")
		tk, bind := r.startLink(t)
		_, cb := r.walkLink(t, tk, []*http.Cookie{bind}, []*http.Cookie{bind})
		if cb == nil || cb.Code != http.StatusOK || cookieOf(cb, sessionCookie) != nil || !r.jr.has("link_pending", "") {
			t.Fatalf("the link callback: %+v", cb)
		}
		if w := serve(r.g, wreq(confirmP, `{}`, withCookie(bind))); w.Code != http.StatusOK {
			t.Fatalf("confirm: %d %q", w.Code, w.Body.String())
		}
		if got := r.linked(t); len(got) != 1 || got[0] != kc.users["bob"].id {
			t.Fatalf("linked: %v", got)
		}
		if rec, _ := r.st.Read(); rec.State != loginstate.Draft {
			t.Fatalf("after a link the provider must be draft: %q", rec.State)
		}
		r.drv = kc.driver("alice")
		r.turnOnEffective(t) // test and on again, as the guide says
		r.drv = kc.driver("bob")
		if sess := r.login(t); !r.g.oidc.sessionGood(sess) {
			t.Fatal("bob, linked, does not sign in")
		}
		r.drv = kc.driver("alice")
	})

	step("the secret is changed at Keycloak (Step 9): the old one stops working, the new one is a draft and then works", func(t *testing.T) {
		old := kc.secret
		kc.regenerateSecret()
		if kc.secret == old {
			t.Fatal("Keycloak gave the same secret")
		}
		cb, st := r.walk(t) // the gate still holds the old secret
		w := r.callback(cb, st)
		if w.Code != http.StatusForbidden || !r.jr.has("refused", reasonToken) {
			t.Fatalf("a login with the old secret: %d %q (journal %+v)", w.Code, w.Body.String(), r.jr.snapshot())
		}
		// the person saves the new secret on the page (the Bridge's `Changed`, which spends a code and makes the provider draft) and restarts the console: a new gate, the same state file
		code, err := r.st.NewCode()
		if err != nil {
			t.Fatal(err)
		}
		rec0, _ := r.st.Read()
		cur := r.state.settingsOf(rec0)
		if err := r.st.Changed("both", code, func(l []string) (loginstate.Settings, []string) { return cur, l }); err != nil {
			t.Fatal(err)
		}
		r2 := newKCRig(t, kc, "gate2", kc.secret, r.st.Path, "alice")
		if r2.state.SignIn() {
			t.Fatal("the provider is on after a change")
		}
		if w := serve(r2.g, bare("GET", loginStart)); w.Code != http.StatusNotFound {
			t.Fatalf("a draft provider starts: %d", w.Code)
		}
		r2.turnOnEffective(t) // test (Step 5) and on (Step 6)
		if sess := r2.login(t); !r2.g.oidc.sessionGood(sess) {
			t.Fatal("no sign-in with the new secret")
		}
		r = r2
	})

	step("a new secret in the configuration of a PRIVATE-address provider does NOT make the provider draft (Step 9 says it does)", func(t *testing.T) {
		old := kc.secret
		kc.regenerateSecret()
		if kc.secret == old {
			t.Fatal("the same secret")
		}
		// the person edits the secret file and restarts: a new gate, the same state file, the same secret PATH ("gate2" is the label that gave the path), a new secret
		r3 := newKCRig(t, kc, "gate2", kc.secret, r.st.Path, "alice")
		on := r3.state.SignIn()
		t.Logf("after a new client secret in the secret FILE of a provider named in console.login_providers, and a restart, the provider is still on: %v (the digest holds the path of the file, not the secret; only a provider made on the Sign-in page has a secret id that changes it)", on)
		if !on {
			t.Fatal("the provider went draft: the finding below no longer holds")
		}
		if sess := r3.login(t); !r3.g.oidc.sessionGood(sess) {
			t.Fatal("no sign-in with the new secret")
		}
		r = r3
	})

	step("turn it off (Step 10): nobody signs in, the GitHub path is untouched", func(t *testing.T) {
		sess := r.login(t)
		rec, _ := r.st.Read()
		if err := r.st.Off("both", r.state.settingsOf(rec)); err != nil {
			t.Fatal(err)
		}
		if r.g.oidc.sessionGood(sess) {
			t.Fatal("a session lived through the turn-off")
		}
		if w := serve(r.g, bare("GET", loginStart)); w.Code != http.StatusNotFound {
			t.Fatalf("start while off: %d", w.Code)
		}
		if w := serve(r.g, req("GET", "/")); w.Code == http.StatusForbidden { // the forward-auth path of the gate's own test helpers
			t.Fatalf("the forward-auth path was closed by a turn-off: %d", w.Code)
		}
	})

	step("the way back in: cirak console login reset (Step 10)", func(t *testing.T) {
		r.turnOnEffective(t)
		sess := r.login(t)
		if err := r.st.Reset(); err != nil {
			t.Fatal(err)
		}
		if r.g.oidc.sessionGood(sess) {
			t.Fatal("a session lived through a reset")
		}
		rec, _ := r.st.Read()
		if rec.State != loginstate.Draft || !rec.Forced || loginstate.ReadAs("both", rec) != "proxy" {
			t.Fatalf("after a reset: %+v", rec)
		}
		if w := serve(r.g, bare("GET", loginStart)); w.Code != http.StatusNotFound {
			t.Fatalf("start after a reset: %d", w.Code)
		}
	})
}

// ---- the gate, built as the guide's private-address route builds it ----

func newKCRig(t *testing.T, kc *kcServer, label, secret, statePath, first string, allowPrivate ...bool) *loginSockRig {
	t.Helper()
	ids := []config.ConsoleLoginIdentity{{Sub: kc.users[first].id, Name: first}} // a person linked later is in the state file, not in the key
	r := &oidcRig{jr: &journalBox{}, clk: time.Now()}
	tr := publicOnlyTransport(len(allowPrivate) == 0 || allowPrivate[0]) // the gate's own client, with the key console.login_allow_private_issuer unless said otherwise; only a CA is added
	tr.TLSClientConfig = &tls.Config{RootCAs: kc.pool, MinVersion: tls.VersionTLS12}
	o := OIDCOptions{Issuer: kc.issuer(), ClientID: kcClientID, ClientSecret: []byte(secret), Identities: ids, LoginHost: testHost, Now: time.Now,
		Client: &http.Client{Transport: tr, Timeout: 15 * time.Second}}
	l := &l2Rig{oidcRig: r}
	if statePath == "" {
		statePath = filepath.Join(t.TempDir(), "login-state.json")
	}
	l.st = &loginstate.Store{Path: statePath, Now: time.Now}
	l.state = &LoginState{Store: l.st, Provider: config.ConsoleLoginProvider{Issuer: o.Issuer, ClientID: o.ClientID, ClientSecretFile: "/etc/cirak/oidc-" + label + ".secret", Identities: ids}, Mode: "both", Host: testHost}
	o.State = l.state
	g, up, _ := newGate(t, func(g *Options) {
		g.OIDC = &o
		g.Journal = r.jr.add
		g.Now = time.Now
	})
	r.g, r.up = g, up
	r.drv = kc.driver(first)
	s := &loginSockRig{l2Rig: l, sock: &fakeProjects{status: 200, body: `{}`}}
	s.g.logRT = s.sock
	s.g.projectAudit = func(a ProjectAudit) {}
	return s
}

func (k *kcServer) driver(who string) *oidccheck.HTTPDriver {
	u := k.users[who]
	return oidccheck.NewHTTPDriver(&http.Client{Transport: k.hc.Transport, Timeout: 30 * time.Second}, callbackURL, u.name, u.pass)
}

// turnOnEffective is turnOn with the settings the Bridge uses: the configured identities AND the ones linked (`console.EffectiveProvider`). The existing helper turnOn uses the configured ones only,
// which is right until somebody is linked; after a link the digest is the effective one, and `cirak console login on` computes it the same way.
func (l *l2Rig) turnOnEffective(t *testing.T) {
	t.Helper()
	if w := l.test(t); w.Code != http.StatusOK || cookieOf(w, sessionCookie) != nil {
		t.Fatalf("the test: %d %q", w.Code, w.Body.String())
	}
	rec, err := l.st.Read()
	if err != nil {
		t.Fatal(err)
	}
	if err := l.st.On(l.state.settingsOf(rec)); err != nil {
		t.Fatal(err)
	}
}

// loginShowingForm is login that also says whether Keycloak showed its login form (a person typed the password) or answered from its own single sign-on session.
func (r *oidcRig) loginShowingForm(t *testing.T) (*http.Cookie, bool) {
	t.Helper()
	w := serve(r.g, bare("GET", loginStart))
	if w.Code != http.StatusFound {
		t.Fatalf("start: %d %q", w.Code, w.Body.String())
	}
	st := cookieOf(w, stateCookie)
	res, err := r.drv.Authorize(context.Background(), w.Header().Get("Location"))
	if err != nil || res.Redirect == nil {
		t.Fatalf("keycloak's part: %v", err)
	}
	cb := r.callback(res.Redirect, st)
	c := cookieOf(cb, sessionCookie)
	if cb.Code != http.StatusFound || c == nil {
		t.Fatalf("callback: %d %q", cb.Code, cb.Body.String())
	}
	return c, res.LoggedIn
}

// ---- the container ----

func startKeycloak(t *testing.T) *kcServer {
	t.Helper()
	dir, err := os.MkdirTemp("", "cirak-kc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	_ = os.Chmod(dir, 0o755) // the container's user is not the runner's
	certDir := filepath.Join(dir, "certs")
	if err := os.Mkdir(certDir, 0o755); err != nil {
		t.Fatal(err)
	}
	crt, key, pool := kcCert(t)
	if err := os.WriteFile(filepath.Join(certDir, "tls.crt"), crt, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(certDir, "tls.key"), key, 0o644); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	k := &kcServer{t: t, name: "cirak-kc-ci-" + kcRand(4), port: port, base: "https://127.0.0.1:" + strconv.Itoa(port), pool: pool, secret: kcRand(24), users: map[string]*kcUser{}}
	k.admin = kcUser{name: "admin-" + kcRand(3), pass: kcRand(18)}
	k.hc = &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}, DisableKeepAlives: true}}
	envFile := filepath.Join(dir, "env")
	if err := os.WriteFile(envFile, []byte("KC_BOOTSTRAP_ADMIN_USERNAME="+k.admin.name+"\nKC_BOOTSTRAP_ADMIN_PASSWORD="+k.admin.pass+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) ([]byte, error) { return exec.Command("docker", args...).CombinedOutput() }
	out, err := run("run", "-d", "--rm", "--name", k.name, "-p", "127.0.0.1:"+strconv.Itoa(port)+":8443", "-v", certDir+":/certs:ro", "--env-file", envFile,
		kcImage, "start-dev", "--https-certificate-file=/certs/tls.crt", "--https-certificate-key-file=/certs/tls.key")
	if err != nil {
		t.Fatalf("docker run: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := run("logs", "--tail", "60", k.name)
			t.Logf("keycloak log (throwaway container, last lines):\n%s", logs)
		}
		_, _ = run("rm", "-f", k.name)
	})
	deadline := time.Now().Add(4 * time.Minute)
	var last error
	for {
		resp, err := k.hc.Get(k.base + "/realms/master/.well-known/openid-configuration")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				break
			}
			last = fmt.Errorf("status %d", resp.StatusCode)
		} else {
			last = err
		}
		if time.Now().After(deadline) {
			t.Fatalf("keycloak did not come up in four minutes (last error %v)", last)
		}
		time.Sleep(3 * time.Second)
	}
	return k
}

func kcRand(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func kcCert(t *testing.T) (crtPEM, keyPEM []byte, pool *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "keycloak-ci"}, DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, BasicConstraintsValid: true, IsCA: true,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	pool = x509.NewCertPool()
	pool.AddCert(cert)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), pool
}

// ---- Keycloak's admin API: the realm, the client, the users ----

func (k *kcServer) adminToken() string {
	k.t.Helper()
	form := url.Values{"client_id": {"admin-cli"}, "grant_type": {"password"}, "username": {k.admin.name}, "password": {k.admin.pass}}
	resp, err := k.hc.PostForm(k.base+"/realms/master/protocol/openid-connect/token", form)
	if err != nil {
		k.t.Fatalf("admin token: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if resp.StatusCode != 200 || json.Unmarshal(b, &tok) != nil || tok.AccessToken == "" {
		k.t.Fatalf("admin token: status %d (the body is not logged)", resp.StatusCode)
	}
	return tok.AccessToken
}

// api calls the admin API with a fresh token (they live a minute) and returns the status, the body and the Location header. Bodies are logged only on a failure of a call that is not a secret's.
func (k *kcServer) api(method, path string, body any) (int, []byte, string) {
	k.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	rq, _ := http.NewRequest(method, k.base+"/admin/realms"+path, rd)
	rq.Header.Set("Authorization", "Bearer "+k.adminToken())
	if body != nil {
		rq.Header.Set("Content-Type", "application/json")
	}
	resp, err := k.hc.Do(rq)
	if err != nil {
		k.t.Fatalf("admin %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b, resp.Header.Get("Location")
}

func (k *kcServer) makeRealm() {
	t := k.t
	t.Helper()
	if st, b, _ := k.api("POST", "", map[string]any{"realm": kcRealm, "enabled": true}); st != 201 {
		t.Fatalf("create realm: %d %s", st, b)
	}
	// the client, with exactly the fields Step 2 of docs/deploy/LOGIN_KEYCLOAK.md tells a person to set
	client := map[string]any{
		"clientId": kcClientID, "name": kcClientID, "protocol": "openid-connect", "enabled": true,
		"publicClient": false, "clientAuthenticatorType": "client-secret", "secret": k.secret, // Client authentication: On
		"standardFlowEnabled": true, "directAccessGrantsEnabled": false, "implicitFlowEnabled": false, "serviceAccountsEnabled": false,
		"redirectUris": []string{callbackURL}, "webOrigins": []string{}, // the address of the Sign-in page, exactly, no wildcard; Web origins empty
		"attributes": map[string]string{"pkce.code.challenge.method": "S256", "oauth2.device.authorization.grant.enabled": "false"},
	}
	st, b, loc := k.api("POST", "/"+kcRealm+"/clients", client)
	if st != 201 {
		t.Fatalf("create client: %d %s", st, b)
	}
	k.cid = loc[strings.LastIndex(loc, "/")+1:]
	for _, name := range []string{"alice", "bob", "carol"} {
		u := &kcUser{name: name, pass: kcRand(12)}
		st, b, loc := k.api("POST", "/"+kcRealm+"/users", map[string]any{
			"username": name, "enabled": true, "emailVerified": true, "email": name + "@example.invalid", "firstName": "Test", "lastName": name,
			"credentials": []map[string]any{{"type": "password", "value": u.pass, "temporary": false}},
		})
		if st != 201 {
			t.Fatalf("create user %s: %d %s", name, st, b)
		}
		u.id = loc[strings.LastIndex(loc, "/")+1:] // Step 3: the user's ID, the console's `sub`
		if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`).MatchString(u.id) {
			t.Errorf("the user's ID is not the UUID the guide says (Step 3): %q", u.id)
		}
		k.users[name] = u
	}
}

func (k *kcServer) regenerateSecret() {
	st, b, _ := k.api("POST", "/"+kcRealm+"/clients/"+k.cid+"/client-secret", nil)
	var s struct {
		Value string `json:"value"`
	}
	if st != 200 || json.Unmarshal(b, &s) != nil || s.Value == "" {
		k.t.Fatalf("regenerate the secret: %d (the body is not logged)", st)
	}
	k.secret = s.Value
}

// ---- what Keycloak says, against what the guide says ----

func (k *kcServer) checkDiscovery(t *testing.T) {
	resp, err := k.hc.Get(k.issuer() + "/.well-known/openid-configuration")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var d struct {
		Issuer    string   `json:"issuer"`
		Methods   []string `json:"code_challenge_methods_supported"`
		Algs      []string `json:"id_token_signing_alg_values_supported"`
		Auth      []string `json:"token_endpoint_auth_methods_supported"`
		Prompts   []string `json:"prompt_values_supported"`
		EndSess   string   `json:"end_session_endpoint"`
		Claims    []string `json:"claims_supported"`
		Scopes    []string `json:"scopes_supported"`
		GrantType []string `json:"grant_types_supported"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
		t.Fatal(err)
	}
	t.Logf("discovery: issuer=%s (the configured one: %v) code_challenge_methods=%v id_token algs=%v token endpoint auth=%v prompt_values=%v end_session=%v scopes=%v", d.Issuer, d.Issuer == k.issuer(), d.Methods, d.Algs, d.Auth, d.Prompts, d.EndSess != "", d.Scopes)
	t.Logf("claims_supported lists auth_time: %v", contains(d.Claims, "auth_time"))
	if d.Issuer != k.issuer() {
		t.Errorf("the issuer Keycloak says is %q, not the address the guide tells a person to enter, %q", d.Issuer, k.issuer())
	}
	if !contains(d.Methods, "S256") {
		t.Error("Keycloak does not list S256")
	}
	if !contains(d.Algs, "RS256") {
		t.Error("Keycloak does not list RS256 for the ID token")
	}
	if !contains(d.Auth, "client_secret_basic") && !contains(d.Auth, "client_secret_post") {
		t.Error("Keycloak lists neither client_secret_basic nor client_secret_post")
	}
	// Step 4: the page's "Issuer" is exactly what discovery says, with no trailing slash
	if strings.HasSuffix(d.Issuer, "/") {
		t.Error("the issuer has a trailing slash")
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func (k *kcServer) checkRefusals(t *testing.T) {
	noFollow := &http.Client{Timeout: 20 * time.Second, Transport: k.hc.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	auth := func(redirect string, pkce bool) (int, string, string) {
		q := url.Values{"client_id": {kcClientID}, "redirect_uri": {redirect}, "response_type": {"code"}, "scope": {"openid"}, "state": {"s"}, "nonce": {"n"}}
		if pkce {
			q.Set("code_challenge", "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM")
			q.Set("code_challenge_method", "S256")
		}
		resp, err := noFollow.Get(k.issuer() + "/protocol/openid-connect/auth?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<18))
		return resp.StatusCode, resp.Header.Get("Location"), string(b)
	}
	// a redirect address that is not the registered one: an error PAGE, never a login form, never a redirect to the other address
	st, loc, body := auth("https://evil.example.test/cb", true)
	t.Logf("a wrong redirect address: status %d, redirected=%v, the page says 'Invalid parameter: redirect_uri': %v", st, loc != "", strings.Contains(body, "Invalid parameter: redirect_uri"))
	if loc != "" || st == 200 && strings.Contains(strings.ToLower(body), "type=\"password\"") {
		t.Errorf("Keycloak went on with a redirect address that is not registered (status %d, location %q)", st, loc)
	}
	// the registered address without PKCE: refused (the client requires S256)
	st, loc, body = auth(callbackURL, false)
	t.Logf("a login without PKCE: status %d, location=%q, mentions the missing parameter: %v", st, strings.SplitN(loc, "?", 2)[0], strings.Contains(body, "code_challenge") || strings.Contains(loc, "code_challenge"))
	if st == 200 && strings.Contains(strings.ToLower(body), "type=\"password\"") {
		t.Error("Keycloak showed the login form for a request with no PKCE although the client requires S256")
	}
}
