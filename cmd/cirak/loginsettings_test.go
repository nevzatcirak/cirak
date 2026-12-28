package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/console/loginsettings"
	"github.com/nevzatcirak/cirak/internal/console/loginstate"
)

// LOGIN-L2b-3 (task #2262, D161): the Bridge's write of the provider's settings behind the login socket.

const canary = "CanarySecret-ZZ0123456789"

type lsetRig struct {
	svc      *loginService
	st       *loginstate.Store
	settings string
	env      map[string]string
	logs     *bytes.Buffer
}

func newLsetRig(t *testing.T, mode string, mod func(env map[string]string, dir string)) *lsetRig {
	t.Helper()
	d := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	env := goodConsoleEnv()
	env["CIRAK_CONSOLE_LOGIN"], env["CIRAK_CONSOLE_LOGIN_STATE_FILE"] = mode, filepath.Join(d, "state.json")
	env["CIRAK_CONSOLE_LOGIN_SETTINGS_FILE"] = filepath.Join(d, "settings.json")
	if mod != nil {
		mod(env, d)
	}
	cfg, err := console.ConfigFromEnv(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	r := &lsetRig{svc: &loginService{cfg: &cfg, uid: os.Geteuid(), userGate: func() (string, string) { return "", "" }}, st: &loginstate.Store{Path: cfg.LoginStateFile}, settings: env["CIRAK_CONSOLE_LOGIN_SETTINGS_FILE"], env: env, logs: &bytes.Buffer{}}
	log.SetOutput(r.logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return r
}

func (r *lsetRig) body(mod map[string]string, code string) string {
	m := map[string]string{"issuer": "https://id.example.test/realms/a", "client_id": "cirak-console", "client_secret": canary, "sub": "abc-123", "name": "maintainer", "code": code}
	for k, v := range mod {
		m[k] = v
	}
	b := EncodeBody(m)
	return b
}

// EncodeBody is the body of the settings request in the page's key order.
func EncodeBody(m map[string]string) string {
	b, _ := json.Marshal(m)
	return string(b)
}

func (r *lsetRig) post(body string) (int, map[string]any, string) {
	q := httptest.NewRequest("POST", "/login/settings", strings.NewReader(body))
	q.Header.Set("Content-Type", "application/json")
	q.Header.Set("X-Cirak-Operator", "maintainer")
	w := httptest.NewRecorder()
	r.svc.ServeHTTP(w, q)
	var o map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &o)
	return w.Code, o, w.Body.String()
}

func (r *lsetRig) code(t *testing.T) string {
	t.Helper()
	c, err := r.st.NewCode()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (r *lsetRig) files(t *testing.T) []string {
	t.Helper()
	ents, _ := os.ReadDir(filepath.Dir(r.settings))
	var out []string
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), "state.json") { // the state file, its audit and its lock are the state's
			out = append(out, e.Name())
		}
	}
	return out
}

func TestTheFirstSettingsMakeBothFilesTheProviderDraftAndTheSecretAppearsNowhereElse(t *testing.T) {
	r := newLsetRig(t, "both", nil)
	code := r.code(t)
	st, o, raw := r.post(r.body(nil, code))
	if st != 200 || len(o) != 0 {
		t.Fatalf("%d %s", st, raw)
	}
	p, present, err := loginsettings.Read(r.settings)
	if err != nil || !present || p.Issuer != "https://id.example.test/realms/a" || p.ClientID != "cirak-console" {
		t.Fatalf("%+v %v %v", p, present, err)
	}
	for _, f := range []string{r.settings, loginsettings.SecretPath(r.settings)} {
		if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s %v %v", f, fi, err)
		}
	}
	rec, _ := r.st.Read()
	cfg, _ := console.ConfigFromEnv(func(k string) string { return r.env[k] })
	set := console.LoginSettings(console.EffectiveProvider(cfg.Providers[0], rec.Linked), cfg.Hosts[0])
	if rec.State != loginstate.Draft || rec.Digest != set.Digest || loginstate.SignIn(rec, set) || rec.CodeHash != "" {
		t.Fatalf("%+v", rec)
	}
	// the secret is in its file and in no other place: not the answer, a log, the audit, the state, the settings
	all := raw + r.logs.String()
	for _, f := range r.files(t) {
		b, _ := os.ReadFile(filepath.Join(filepath.Dir(r.settings), f))
		if f == filepath.Base(loginsettings.SecretPath(r.settings)) {
			if string(b) != canary+"\n" {
				t.Fatalf("the secret file: %q", b)
			}
			continue
		}
		all += string(b)
	}
	if strings.Contains(all, canary) || strings.Contains(all, code) {
		t.Fatalf("the secret or the code is in an answer, a log or a file that is not the secret's: %s", all)
	}
	aud, _ := os.ReadFile(r.st.Path + ".audit")
	if !strings.Contains(string(aud), `"action":"settings"`) || !strings.Contains(string(aud), `"outcome":"done"`) {
		t.Fatalf("audit: %s", aud)
	}
	if len(r.files(t)) != 2 { // settings and secret (no temporary file is left)
		t.Fatalf("%v", r.files(t))
	}
}

func TestASettingsWriteNeedsTheCodeAndARefusalWritesAndSpendsNothing(t *testing.T) {
	r := newLsetRig(t, "both", nil)
	if st, o, _ := r.post(r.body(nil, "")); st != 400 || o["reason"] != "json" {
		t.Fatalf("no code: %d %v", st, o)
	}
	if st, o, _ := r.post(r.body(nil, strings.Repeat("0", 20))); st != 403 || o["reason"] != "login_no_code" {
		t.Fatalf("a wrong code: %d %v", st, o)
	}
	code := r.code(t)
	bad := map[string]map[string]string{
		"http issuer":     {"issuer": "http://id.example.test"},
		"loopback issuer": {"issuer": "https://127.0.0.1"},
		"private issuer":  {"issuer": "https://192.168.0.9/x"},
		"localhost":       {"issuer": "https://localhost"},
		"bad client id":   {"client_id": "a b"},
		"bad sub":         {"sub": "a b"},
		"no secret":       {"client_secret": ""},
	}
	for name, mod := range bad {
		st, o, _ := r.post(r.body(mod, code))
		if st != 400 {
			t.Errorf("%s: %d %v", name, st, o)
		}
	}
	if len(r.files(t)) != 0 {
		t.Fatalf("a refusal wrote a file: %v", r.files(t))
	}
	if rec, _ := r.st.Read(); rec.CodeHash == "" {
		t.Fatal("a refusal spent the code")
	}
	if st, _, raw := r.post(r.body(nil, code)); st != 200 {
		t.Fatalf("the code still stands: %d %s", st, raw)
	}
}

func TestAnIssuerAnswerNamesTheClosedWordsOnly(t *testing.T) {
	r := newLsetRig(t, "both", nil)
	_, o, raw := r.post(r.body(map[string]string{"issuer": "https://10.0.0.1"}, r.code(t)))
	if o["reason"] != "login_settings_issuer" || o["error_code"] != "INVALID_INPUT" || strings.Contains(raw, "10.0.0.1") || strings.Contains(raw, canary) {
		t.Fatalf("%s", raw)
	}
	_, o, raw = r.post(r.body(map[string]string{"client_secret": ""}, r.code(t)))
	if o["reason"] != "login_settings_no_secret" {
		t.Fatalf("%s", raw)
	}
}

func TestAChangeKeepsTheSecretWhenEmptyRotatesItWhenGivenAndEndsTheProviderThatWasOn(t *testing.T) {
	r := newLsetRig(t, "both", nil)
	if st, _, raw := r.post(r.body(nil, r.code(t))); st != 200 {
		t.Fatal(raw)
	}
	before, _, _ := loginsettings.Read(r.settings)
	oldSet := func() loginstate.Settings {
		return console.LoginSettings(before, "console.example.test")
	}
	if err := r.st.Test(oldSet(), "abc-123"); err != nil {
		t.Fatal(err)
	}
	if err := r.st.On(oldSet()); err != nil {
		t.Fatal(err)
	}
	// the same secret kept (empty) with another client id
	if st, _, raw := r.post(r.body(map[string]string{"client_secret": "", "client_id": "other"}, r.code(t))); st != 200 {
		t.Fatal(raw)
	}
	mid, _, _ := loginsettings.Read(r.settings)
	if mid.SecretID != before.SecretID || mid.ClientID != "other" {
		t.Fatalf("%+v", mid)
	}
	sb, _ := os.ReadFile(loginsettings.SecretPath(r.settings))
	if string(sb) != canary+"\n" {
		t.Fatal("an empty secret changed the secret")
	}
	rec, _ := r.st.Read()
	if rec.State != loginstate.Draft || loginstate.SignIn(rec, oldSet()) { // the gate that holds the old settings ends its sessions
		t.Fatalf("the provider that was on is not draft for the old gate: %+v", rec)
	}
	// a new secret is a new id and a new digest
	if st, _, raw := r.post(r.body(map[string]string{"client_id": "other", "client_secret": "RotatedSecret-9876543210"}, r.code(t))); st != 200 {
		t.Fatal(raw)
	}
	after, _, _ := loginsettings.Read(r.settings)
	if after.SecretID == mid.SecretID || after.Digest() == mid.Digest() {
		t.Fatal("a rotated secret is not a change")
	}
	if b, _ := os.ReadFile(loginsettings.SecretPath(r.settings)); string(b) != "RotatedSecret-9876543210\n" {
		t.Fatalf("%q", b)
	}
}

func TestTheSettingsAreRefusedUnderOidcWhileTheProviderIsTheWayInAndWithTwoSources(t *testing.T) {
	r := newLsetRig(t, "both", nil)
	if st, _, raw := r.post(r.body(nil, r.code(t))); st != 200 { // the first setup is made under `both`: `oidc` alone does not start without a provider
		t.Fatal(raw)
	}
	r.env["CIRAK_CONSOLE_LOGIN"] = "oidc"
	cfg, _ := console.ConfigFromEnv(func(k string) string { return r.env[k] })
	r.svc.cfg = &cfg
	set := console.LoginSettings(console.EffectiveProvider(cfg.Providers[0], nil), cfg.Hosts[0])
	_ = r.st.Test(set, "abc-123")
	_ = r.st.On(set)
	code := r.code(t)
	st, o, _ := r.post(r.body(nil, code))
	if st != 409 || o["reason"] != "login_last_way_in" {
		t.Fatalf("%d %v", st, o)
	}
	if b, _ := os.ReadFile(loginsettings.SecretPath(r.settings)); string(b) != canary+"\n" {
		t.Fatal("a refusal changed the secret")
	}
	if rec, _ := r.st.Read(); rec.State != loginstate.On || rec.CodeHash == "" {
		t.Fatalf("a refusal changed the state: %+v", rec)
	}

	// the key console.login_providers is the source: the console's write is refused and nothing is written
	k := newLsetRig(t, "both", func(env map[string]string, dir string) {
		env["CIRAK_CONSOLE_LOGIN_PROVIDERS"] = l2Providers
	})
	if st, o, _ := k.post(k.body(nil, k.code(t))); st != 409 || o["reason"] != "login_two_sources" {
		t.Fatalf("%d %v", st, o)
	}
	if _, err := os.Stat(k.settings); err == nil {
		t.Fatal("a settings file was written beside console.login_providers")
	}
	// no settings key: nothing to write
	n := newLsetRig(t, "both", func(env map[string]string, dir string) { delete(env, "CIRAK_CONSOLE_LOGIN_SETTINGS_FILE") })
	if st, o, _ := n.post(n.body(nil, n.code(t))); st != 409 {
		t.Fatalf("%d %v", st, o)
	}
}

func TestLinkedIdentitiesStayForTheSameIssuerAndGoWithAnotherOne(t *testing.T) {
	r := newLsetRig(t, "both", nil)
	_, _, _ = r.post(r.body(nil, r.code(t)))
	if err := r.st.Link("both", []string{"abc-123"}, "linked-1"); err != nil {
		t.Fatal(err)
	}
	if err := r.st.Link("both", []string{"abc-123"}, "linked-2"); err != nil {
		t.Fatal(err)
	}
	_, _, _ = r.post(r.body(map[string]string{"client_secret": ""}, r.code(t)))
	if rec, _ := r.st.Read(); len(rec.Linked) != 2 {
		t.Fatalf("the same issuer keeps its linked sign-ins: %v", rec.Linked)
	}
	_, _, _ = r.post(r.body(map[string]string{"client_secret": "", "sub": "linked-1"}, r.code(t)))
	if rec, _ := r.st.Read(); len(rec.Linked) != 1 || rec.Linked[0] != "linked-2" {
		t.Fatalf("the new subject is not kept twice: %v", rec.Linked)
	}
	if st, _, _ := r.post(r.body(map[string]string{"client_secret": "", "issuer": "https://other.example.test"}, r.code(t))); st == 200 { // FIX-2269 (review #2272 P3-1): the old secret never goes to another issuer
		t.Fatal("a changed issuer was saved with the old secret")
	}
	if rec, _ := r.st.Read(); len(rec.Linked) != 1 {
		t.Fatalf("a refused change touched the state: %v", rec.Linked)
	}
	_, _, _ = r.post(r.body(map[string]string{"client_secret": "NewIssuerS3cret-123456", "issuer": "https://other.example.test"}, r.code(t)))
	if rec, _ := r.st.Read(); len(rec.Linked) != 0 {
		t.Fatalf("a subject of another issuer was kept: %v", rec.Linked)
	}
}

func TestTheSettingsRouteTakesOnlyPostAndAFixedShapeOfBody(t *testing.T) {
	r := newLsetRig(t, "both", nil)
	q := httptest.NewRequest("GET", "/login/settings", nil)
	q.Header.Set("X-Cirak-Operator", "maintainer")
	w := httptest.NewRecorder()
	r.svc.ServeHTTP(w, q)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("%d", w.Code)
	}
	code := r.code(t)
	for name, body := range map[string]string{
		"a duplicate key": strings.Replace(r.body(nil, code), `"sub":"abc-123"`, `"sub":"abc-123","sub":"x"`, 1),
		"an unknown key":  strings.Replace(r.body(nil, code), `{`, `{"x":"y",`, 1),
		"not an object":   `[]`,
		"empty":           ``,
	} {
		if st, _, _ := r.post(body); st != 400 {
			t.Errorf("%s: %d", name, st)
		}
	}
	if len(r.files(t)) != 0 {
		t.Fatalf("%v", r.files(t))
	}
}

func TestConfigCheckAndTheStartRefuseTwoSourcesWithOneSentenceThatNamesBoth(t *testing.T) {
	r := newLsetRig(t, "both", nil)
	if st, _, raw := r.post(r.body(nil, r.code(t))); st != 200 {
		t.Fatal(raw)
	}
	env := func(k string) string { return r.env[k] }
	rep := &report{out: &strings.Builder{}}
	checkConsoleLogin(rep, env, os.Getuid())
	if rep.code() != 0 {
		t.Fatalf("the settings file alone: %s", rep.out.(*strings.Builder).String())
	}
	if !strings.Contains(rep.out.(*strings.Builder).String(), "OIDC provider") {
		t.Fatalf("%s", rep.out.(*strings.Builder).String())
	}
	r.env["CIRAK_CONSOLE_LOGIN_PROVIDERS"] = l2Providers
	for _, mode := range []string{"proxy", "both"} { // whatever the mode: the second source is refused
		r.env["CIRAK_CONSOLE_LOGIN"] = mode
		rep = &report{out: &strings.Builder{}}
		checkConsoleLogin(rep, env, os.Getuid())
		out := rep.out.(*strings.Builder).String()
		if rep.code() == 0 || !strings.Contains(out, "console.login_providers") || !strings.Contains(out, "console.login_settings_file") || !strings.Contains(out, "remove console.login_providers") {
			t.Fatalf("%s: %d %s", mode, rep.code(), out)
		}
		if strings.Contains(out, canary) {
			t.Fatal("the secret is in the check")
		}
		// the start: the console reads the same configuration and does not start
		cr := newConsoleRig(t, r.env)
		if code := runConsole([]string{"serve"}, cr.deps); code == 0 || len(cr.opened) != 0 {
			t.Fatalf("%s: the console started with two sources (%d)", mode, code)
		}
		if !strings.Contains(cr.errb.String(), "console.login_settings_file") {
			t.Fatalf("%s: %q", mode, cr.errb.String())
		}
	}
	// the first setup passes the check: no settings yet, the proxy path is the way in
	d := t.TempDir()
	first := map[string]string{"CIRAK_CONSOLE_LOGIN": "both", "CIRAK_CONSOLE_LOGIN_STATE_FILE": filepath.Join(d, "s.json"), "CIRAK_CONSOLE_LOGIN_SETTINGS_FILE": filepath.Join(d, "settings.json")}
	rep = &report{out: &strings.Builder{}}
	checkConsoleLogin(rep, func(k string) string { return first[k] }, os.Getuid())
	if rep.code() != 0 || !strings.Contains(rep.out.(*strings.Builder).String(), "no settings yet") {
		t.Fatalf("first setup: %d %s", rep.code(), rep.out.(*strings.Builder).String())
	}
	first["CIRAK_CONSOLE_LOGIN"] = "oidc"
	rep = &report{out: &strings.Builder{}}
	checkConsoleLogin(rep, func(k string) string { return first[k] }, os.Getuid())
	if rep.code() == 0 {
		t.Fatal("oidc with no provider passed the check")
	}
}
