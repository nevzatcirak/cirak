package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/oauthstore"
)

// ADR-039 S5 (task #2225, D75): `cirak oauth list` and `revoke`, and what `cirak config check`, `cirak doctor` and `cirak connect` say in auth.mode both and oauth.

var s5Now = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

type s5Store struct {
	dir, path string
	s         *oauthstore.Store
	clock     *time.Time
}

// newS5Store opens a private store with a clock the test moves.
func newS5Store(t *testing.T, owner string) *s5Store {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	now := s5Now
	st := &s5Store{dir: dir, path: filepath.Join(dir, "oauth.json"), clock: &now}
	s, err := oauthstore.Open(st.path, []string{owner}, oauthstore.WithClock(func() time.Time { return *st.clock }))
	if err != nil {
		t.Fatal(err)
	}
	st.s = s
	return st
}

func (st *s5Store) grant(t *testing.T, owner, cid string) (string, oauthstore.Pair) {
	t.Helper()
	id, p, err := st.s.NewGrant(owner, cid, "https://claude.ai/api/mcp/auth_callback", "https://bridge.example/mcp")
	if err != nil {
		t.Fatal(err)
	}
	return id, p
}

func s5Redirect() []string { return []string{"https://claude.ai/api/mcp/auth_callback"} }

// ---- list and revoke ----

func TestOAuthListShowsIdsAndTimesAndStatesAndNeverATokenOrAHash(t *testing.T) {
	st := newS5Store(t, "operator")
	cid, secret, err := st.s.CreateClient(s5Redirect())
	if err != nil {
		t.Fatal(err)
	}
	*st.clock = s5Now.Add(-31 * 24 * time.Hour)
	oldID, oldP := st.grant(t, "operator", cid) // past its 30 idle days by the time of the listing, dead for one day (a week later the store drops it)
	*st.clock = s5Now
	liveID, liveP := st.grant(t, "operator", cid)
	revID, revP := st.grant(t, "operator", cid)
	if err := st.s.Revoke(revID); err != nil {
		t.Fatal(err)
	}
	code, out, errs := oauthRun(t, "list", "--store", st.path, "--owner", "operator")
	if code != 0 || errs != "" {
		t.Fatalf("list: %d %q", code, errs)
	}
	lines := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		lines[strings.Fields(l)[0]] = l
	}
	if len(lines) != 3 {
		t.Fatalf("three grants, got:\n%s", out)
	}
	for id, state := range map[string]string{oldID: "expired", liveID: "live", revID: "revoked"} {
		l := lines[id]
		if !strings.HasSuffix(l, " "+state) {
			t.Errorf("grant %s should end with %q: %q", id, state, l)
		}
		for _, f := range []string{"owner=operator", "client=" + cid, "created=", "last_used=", "idle_ends=", "ends="} {
			if !strings.Contains(l, f) {
				t.Errorf("grant %s lacks %q: %q", id, f, l)
			}
		}
	}
	if want := s5Now.Add(30 * 24 * time.Hour).Format(time.RFC3339); !strings.Contains(lines[liveID], "idle_ends="+want) {
		t.Errorf("the idle end is 30 days after the last use: %q (want %s)", lines[liveID], want)
	}
	if want := s5Now.Add(90 * 24 * time.Hour).Format(time.RFC3339); !strings.Contains(lines[liveID], "ends="+want+" ") {
		t.Errorf("the absolute end is 90 days after the grant: %q (want %s)", lines[liveID], want)
	}
	// nothing secret: not a token, not a secret, not a stored hash (every string value the file holds under a hash-like key)
	raw, err := os.ReadFile(st.path)
	if err != nil {
		t.Fatal(err)
	}
	var secrets []string
	secrets = append(secrets, secret, oldP.Access, oldP.Refresh, liveP.Access, liveP.Refresh, revP.Access, revP.Refresh)
	for _, m := range regexp.MustCompile(`"(?:hash|secret_hash|refresh|previous_refresh)":\s*"([0-9a-f]{16,})"`).FindAllStringSubmatch(string(raw), -1) {
		secrets = append(secrets, m[1])
	}
	if len(secrets) < 10 {
		t.Fatalf("the test found no stored hashes to look for: %d values", len(secrets))
	}
	for _, v := range secrets {
		if v != "" && strings.Contains(out, v) {
			t.Errorf("the listing holds a secret or a hash (%d bytes)", len(v))
		}
	}
	if strings.Contains(out, "cat_") || strings.Contains(out, "crt_") || strings.Contains(out, "ccs_") {
		t.Errorf("the listing holds something that looks like a token:\n%s", out)
	}
}

func TestOAuthRevokeSaysWhatItDidAndTheBridgeRefusesTheTokenAtOnce(t *testing.T) {
	st := newS5Store(t, "operator")
	cid, _, _ := st.s.CreateClient(s5Redirect())
	id, p := st.grant(t, "operator", cid)
	// the Bridge's own handle on the same file
	bridge, err := oauthstore.Open(st.path, []string{"operator"}, oauthstore.WithClock(func() time.Time { return *st.clock }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.Lookup(p.Access); err != nil {
		t.Fatalf("before: %v", err)
	}
	code, out, errs := oauthRun(t, "revoke", "--store", st.path, "--owner", "operator", id)
	if code != 0 || !strings.Contains(out, "revoked "+id) || !strings.Contains(out, "owner=operator") || !strings.Contains(out, "client="+cid) {
		t.Fatalf("revoke: %d %q %q", code, out, errs)
	}
	if _, err := bridge.Lookup(p.Access); err == nil {
		t.Fatal("the running Bridge still accepts the access token of a revoked grant")
	}
	code, out, _ = oauthRun(t, "revoke", "--store", st.path, "--owner", "operator", id)
	if code != 0 || !strings.Contains(out, "already revoked") {
		t.Errorf("a second revoke is said, not an error: %d %q", code, out)
	}
	if code, _, errs := oauthRun(t, "revoke", "--store", st.path, "--owner", "operator", "gnt_nope"); code != 1 || errs == "" {
		t.Errorf("an unknown grant: %d %q", code, errs)
	}
	if code, _, _ := oauthRun(t, "revoke", "--store", st.path, "--owner", "operator"); code != 2 {
		t.Errorf("no grant id: %d", code)
	}
	if code, _, _ := oauthRun(t, "revoke", "--store", st.path, "--owner", "operator", id, "extra"); code != 2 {
		t.Errorf("two ids: %d", code)
	}
}

// ---- config check ----

func s5Env(f *fixture, store string, extra map[string]string) map[string]string {
	m := map[string]string{
		"CIRAK_LISTEN": "172.18.0.1:8443", "CIRAK_PUBLIC_ORIGIN": "https://bridge.example", "CIRAK_PRINCIPAL": "operator",
		"CIRAK_TLS_CERT": "/not-opened/server.crt", "CIRAK_TLS_KEY": "/not-opened/server.key",
		"CIRAK_AUTH_MODE": "oauth", "CIRAK_OAUTH_STORE": store,
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

const s5NoTokenConfig = `{"acl":{"roots":["@WS@"],"sessions":["ses_abc"]},"writer":{"lock_dir":"@LOCKS@"}}`

// a store with one client and one live grant: the state a working oauth Bridge is in
func s5WorkingStore(t *testing.T) (*s5Store, oauthstore.Pair) {
	st := newS5Store(t, "operator")
	cid, _, _ := st.s.CreateClient(s5Redirect())
	_, p := st.grant(t, "operator", cid)
	*st.clock = s5Now
	return st, p
}

func TestConfigCheckInOAuthModeNeedsNoStaticTokenAndSaysTheStoreIsFine(t *testing.T) {
	f := newFixture(t)
	f.write(t, s5NoTokenConfig)
	st, p := s5WorkingStore(t)
	out, code := check(t, f, s5Env(f, st.path, nil), "--config", f.cfg)
	if code != 0 || !strings.Contains(out, "result: clean") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, want := range []string{"auth.mode=oauth", "token: not used", "oauth store: 1 client(s), 1 live grant(s)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "UNVERIFIED") || strings.Contains(out, "no token source") {
		t.Errorf("oauth mode still asks for a static token:\n%s", out)
	}
	for _, v := range []string{p.Access, p.Refresh} {
		if strings.Contains(out, v) {
			t.Errorf("a token is in the output")
		}
	}
}

func TestConfigCheckInBothModeStillWantsTheStaticTokenAndAddsTheStoreLines(t *testing.T) {
	f := newFixture(t)
	f.write(t, `{"token":{"file":"@TOKEN@"},"acl":{"roots":["@WS@"],"sessions":["ses_abc"]},"writer":{"lock_dir":"@LOCKS@"}}`)
	st, _ := s5WorkingStore(t)
	env := s5Env(f, st.path, map[string]string{"CIRAK_AUTH_MODE": "both", "CIRAK_TOKEN_EXPIRES": time.Now().Add(time.Hour).Format(time.RFC3339)})
	out, code := check(t, f, env, "--config", f.cfg)
	if code != 0 || !strings.Contains(out, "token source readable") || !strings.Contains(out, "auth.mode=both") || !strings.Contains(out, "oauth store: 1 client(s), 1 live grant(s)") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	// both without a token is still unverified, as before
	f.write(t, s5NoTokenConfig)
	out, code = check(t, f, env, "--config", f.cfg)
	if code == 0 || !strings.Contains(out, "UNVERIFIED token") {
		t.Fatalf("both without a token source: exit %d\n%s", code, out)
	}
}

func TestConfigCheckRefusesBothAndOAuthWithoutAStoreSetting(t *testing.T) {
	f := newFixture(t)
	f.write(t, s5NoTokenConfig)
	for _, mode := range []string{"oauth", "both"} {
		env := s5Env(f, "", map[string]string{"CIRAK_AUTH_MODE": mode, "CIRAK_TOKEN_EXPIRES": time.Now().Add(time.Hour).Format(time.RFC3339), "CIRAK_TOKEN_FILE": f.token})
		out, code := check(t, f, env, "--config", f.cfg)
		if code != 2 || !strings.Contains(out, "auth.oauth_store") {
			t.Errorf("%s: exit %d\n%s", mode, code, out)
		}
	}
}

func TestConfigCheckWarnsOnALeftoverTokenFileInOAuthModeWithoutReadingIt(t *testing.T) {
	f := newFixture(t)
	f.write(t, `{"token":{"file":"@TOKEN@"},"acl":{"roots":["@WS@"],"sessions":["ses_abc"]},"writer":{"lock_dir":"@LOCKS@"}}`)
	st, _ := s5WorkingStore(t)
	out, code := check(t, f, s5Env(f, st.path, nil), "--config", f.cfg)
	if code != 1 || !strings.Contains(out, "token.file is still set") || !strings.Contains(out, "auth.mode=oauth") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if strings.Contains(out, f.tokenValue) {
		t.Errorf("the token's value is in the output")
	}
	// a token file that cannot be read is no reason to refuse: oauth never reads it
	if err := os.Chmod(f.token, 0o644); err != nil {
		t.Fatal(err)
	}
	out, code = check(t, f, s5Env(f, st.path, nil), "--config", f.cfg)
	if code != 1 || strings.Contains(out, "REFUSED") {
		t.Fatalf("a loose leftover token file made oauth refuse: exit %d\n%s", code, out)
	}
}

// FIX-2227 (review #2230 P2-1): the four store states that make the Bridge's start fail (oauthstore.Open's error is log.Fatal in main) are REFUSED by the check, with the start's sentence, not warned
// with a 503 that only a running Bridge answers. A store file that is missing is not one of them: the Bridge starts with an empty store.
// B P3-2: the leftover token of oauth mode is found in each of its three forms, named by what it is.
func TestConfigCheckNamesEachFormOfALeftoverStaticTokenInOAuthMode(t *testing.T) {
	val := map[string]string{"CIRAK_TOKEN_CREDENTIAL": "must-not-be-read", "CIRAK_TOKEN": "value-that-must-not-be-read", "CIRAK_TOKEN_FILE": "/nonexistent/value-that-must-not-be-read"}
	for env, name := range map[string]string{"CIRAK_TOKEN_CREDENTIAL": "token.credential", "CIRAK_TOKEN": "CIRAK_TOKEN", "CIRAK_TOKEN_FILE": "token.file"} {
		f := newFixture(t)
		f.write(t, s5NoTokenConfig)
		st, _ := s5WorkingStore(t)
		out, code := check(t, f, s5Env(f, st.path, map[string]string{env: val[env]}), "--config", f.cfg)
		if !strings.Contains(out, name+" is still set") || strings.Contains(out, "must-not-be-read") {
			t.Errorf("%s: exit %d\n%s", env, code, out)
		}
	}
}

func TestConfigCheckRefusesTheStoreStatesTheStartRefuses(t *testing.T) {
	const start = "the Bridge does not start"
	f := newFixture(t)
	f.write(t, s5NoTokenConfig)
	st, _ := s5WorkingStore(t)
	refused := func(what string, want ...string) {
		t.Helper()
		out, code := check(t, f, s5Env(f, st.path, nil), "--config", f.cfg)
		if code != 2 || !strings.Contains(out, "REFUSED") || !strings.Contains(out, start) || strings.Contains(out, "live grant(s)") || strings.Contains(out, "warning  oauth store is not private") {
			t.Fatalf("%s: exit %d\n%s", what, code, out)
		}
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: no %q\n%s", what, w, out)
			}
		}
	}
	// 1. the file is not 0600
	if err := os.Chmod(st.path, 0o644); err != nil {
		t.Fatal(err)
	}
	refused("a group-readable file", "chmod 600", "a running one answers 503")
	if err := os.Chmod(st.path, 0o600); err != nil {
		t.Fatal(err)
	}
	// 2. the directory is writable by others
	if err := os.Chmod(st.dir, 0o770); err != nil {
		t.Fatal(err)
	}
	refused("a group-writable directory", "oauth store is not private: its directory")
	if err := os.Chmod(st.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// 3. a link in place of the file
	good, _ := os.ReadFile(st.path)
	if err := os.Remove(st.path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hostname", st.path); err != nil {
		t.Fatal(err)
	}
	refused("a link in place of the store", "oauth store is not private")
	// 4. a broken file
	if err := os.Remove(st.path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused("a broken file", "not a valid store file")
	// 5. a grant whose owner server.principal does not name
	if err := os.WriteFile(st.path, good, 0o600); err != nil {
		t.Fatal(err)
	}
	out, code := check(t, f, s5Env(f, st.path, map[string]string{"CIRAK_PRINCIPAL": "somebody-else"}), "--config", f.cfg)
	if code != 2 || !strings.Contains(out, "REFUSED") || !strings.Contains(out, start) || !strings.Contains(out, "server.principal") {
		t.Fatalf("an owner mismatch: exit %d\n%s", code, out)
	}
	// 6. the directory is missing: Open refuses it too
	out, code = check(t, f, s5Env(f, filepath.Join(st.dir, "nope", "oauth.json"), nil), "--config", f.cfg)
	if code != 2 || !strings.Contains(out, "REFUSED") || !strings.Contains(out, start) {
		t.Fatalf("a missing directory: exit %d\n%s", code, out)
	}
	// a missing FILE in a private directory stays a warning: the Bridge starts with an empty store
	if err := os.Remove(st.path); err != nil {
		t.Fatal(err)
	}
	out, code = check(t, f, s5Env(f, st.path, nil), "--config", f.cfg)
	if code != 1 || strings.Contains(out, "REFUSED") || !strings.Contains(out, "no store file yet") {
		t.Fatalf("a missing store file: exit %d\n%s", code, out)
	}
}

// B's probe of the 503 sentence: a doctor says the same, and OAUTH.md no longer says the Bridge answers 503 for a store the start refuses.
func TestDoctorRefusesAStoreThatIsNotPrivateAndTheDocumentSaysTheStartFails(t *testing.T) {
	h := newDH(t)
	h.f.write(t, s5NoTokenConfig)
	st, _ := s5WorkingStore(t)
	if err := os.Chmod(st.path, 0o644); err != nil {
		t.Fatal(err)
	}
	h.env = s5Env(h.f, st.path, nil)
	if code := h.run("--config", h.f.cfg); code != 2 || !strings.Contains(h.all(), "the Bridge does not start") {
		t.Fatalf("doctor exit %d\n%s", code, h.all())
	}
	doc := readRepoFile(t, "docs/deploy/OAUTH.md")
	if strings.Contains(doc, "otherwise the Bridge answers `503` to every `/mcp` request") || !strings.Contains(doc, "the Bridge does not start") {
		t.Error("OAUTH.md section 4 still gives the 503 as what the start does with a store that is not private")
	}
}

func TestConfigCheckWarnsWhenAuthorizeIsLockedAndTellsHowToUnlock(t *testing.T) {
	f := newFixture(t)
	f.write(t, s5NoTokenConfig)
	st, _ := s5WorkingStore(t)
	for i := 0; i < oauthstore.LockAfter; i++ {
		if _, err := st.s.RecordInvalidated(); err != nil {
			t.Fatal(err)
		}
	}
	out, code := check(t, f, s5Env(f, st.path, nil), "--config", f.cfg)
	if code != 1 || !strings.Contains(out, "/authorize is locked") || !strings.Contains(out, "cirak oauth unlock") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if code, _, _ := oauthRun(t, "unlock", "--store", st.path, "--owner", "operator"); code != 0 {
		t.Fatal("unlock")
	}
	if out, code := check(t, f, s5Env(f, st.path, nil), "--config", f.cfg); code != 0 {
		t.Fatalf("after unlock: exit %d\n%s", code, out)
	}
}

func TestConfigCheckSaysWhenOAuthModeHasNoClientOrNoLiveGrantOrNoFile(t *testing.T) {
	f := newFixture(t)
	f.write(t, s5NoTokenConfig)
	// no file at all
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	out, code := check(t, f, s5Env(f, filepath.Join(dir, "oauth.json"), nil), "--config", f.cfg)
	if code != 1 || !strings.Contains(out, "no store file yet") || !strings.Contains(out, "cirak oauth client") {
		t.Fatalf("no file: exit %d\n%s", code, out)
	}
	// a client and no grant: in oauth nobody can reach /mcp
	st := newS5Store(t, "operator")
	if _, _, err := st.s.CreateClient(s5Redirect()); err != nil {
		t.Fatal(err)
	}
	out, code = check(t, f, s5Env(f, st.path, nil), "--config", f.cfg)
	if code != 1 || !strings.Contains(out, "no live grant") || !strings.Contains(out, "nothing can reach /mcp") {
		t.Fatalf("no grant: exit %d\n%s", code, out)
	}
	// the same store in both mode: the static token still works, so it is a fact, not a warning
	f.write(t, `{"token":{"file":"@TOKEN@"},"acl":{"roots":["@WS@"],"sessions":["ses_abc"]},"writer":{"lock_dir":"@LOCKS@"}}`)
	env := s5Env(f, st.path, map[string]string{"CIRAK_AUTH_MODE": "both", "CIRAK_TOKEN_EXPIRES": time.Now().Add(time.Hour).Format(time.RFC3339)})
	if out, code := check(t, f, env, "--config", f.cfg); code != 0 || !strings.Contains(out, "0 live grant(s)") {
		t.Fatalf("both with no grant: exit %d\n%s", code, out)
	}
}

func TestConfigCheckRefusesAGrantWhoseOwnerTheConfigurationDoesNotList(t *testing.T) {
	f := newFixture(t)
	f.write(t, s5NoTokenConfig)
	st, _ := s5WorkingStore(t) // its grant belongs to "operator"
	out, code := check(t, f, s5Env(f, st.path, map[string]string{"CIRAK_PRINCIPAL": "somebody-else"}), "--config", f.cfg)
	if code != 2 || !strings.Contains(out, "an owner that server.principal does not name") || strings.Contains(out, "live grant(s)") {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

func TestConfigCheckOutputOfOAuthModeCarriesNoStoreContent(t *testing.T) {
	f := newFixture(t)
	f.write(t, s5NoTokenConfig)
	st := newS5Store(t, "operator")
	cid, secret, _ := st.s.CreateClient(s5Redirect())
	id, p := st.grant(t, "operator", cid)
	out, _ := check(t, f, s5Env(f, st.path, nil), "--config", f.cfg, "--print-effective")
	raw, _ := os.ReadFile(st.path)
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{secret, p.Access, p.Refresh, id, cid} {
		if strings.Contains(out, v) {
			t.Errorf("the output holds a store value (%d bytes)", len(v))
		}
	}
	if bytes.Contains([]byte(out), []byte("secret_hash")) {
		t.Error("the output names a hash field")
	}
}

// ---- doctor ----

func TestDoctorInOAuthModeAsksNoStaticTokenRotationAndWarnsOnAQuickTunnelAddress(t *testing.T) {
	h := newDH(t)
	h.f.write(t, s5NoTokenConfig)
	st, _ := s5WorkingStore(t)
	h.env = s5Env(h.f, st.path, map[string]string{"CIRAK_PUBLIC_ORIGIN": "https://calm-river-7.trycloudflare.com", "CIRAK_TOKEN_EXPIRES": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)})
	h.run("--config", h.f.cfg)
	out := h.all()
	if strings.Contains(out, "cirak token rotate") {
		t.Errorf("oauth mode has no static token to rotate:\n%s", out)
	}
	for _, want := range []string{"token deadline: not used", "auth.mode=oauth", "oauth store: 1 client(s), 1 live grant(s)", "quick-tunnel address", "bound to"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestDoctorInBothModeSaysARotationStopsOnlyTheStaticToken(t *testing.T) {
	h := newDH(t)
	h.f.write(t, `{"token":{"file":"@TOKEN@"},"acl":{"roots":["@WS@"],"sessions":["ses_abc"]},"writer":{"lock_dir":"@LOCKS@"}}`)
	st, _ := s5WorkingStore(t)
	h.env = s5Env(h.f, st.path, map[string]string{"CIRAK_AUTH_MODE": "both", "CIRAK_TOKEN_EXPIRES": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	h.run("--config", h.f.cfg)
	out := h.all()
	if !strings.Contains(out, "cirak token rotate") || !strings.Contains(out, "OAuth grants are not affected") {
		t.Errorf("both: the rotation hint must say what it does not touch:\n%s", out)
	}
}

func TestDoctorOfABearerBridgeIsWhatItWas(t *testing.T) {
	h := newDH(t)
	h.run("--config", h.f.cfg)
	out := h.all()
	checks := out
	if i := strings.Index(out, "effective settings"); i >= 0 {
		checks = out[:i] // the table of effective settings lists every key, auth.mode included, as it always did
	}
	if strings.Contains(strings.ToLower(checks), "oauth") || strings.Contains(checks, "auth.mode") || strings.Contains(out, "token deadline: not used") {
		t.Errorf("a bearer doctor names oauth:\n%s", out)
	}
	if !strings.Contains(out, "token deadline in") {
		t.Errorf("the bearer deadline line changed:\n%s", out)
	}
}

// ---- connect ----

func s5ConnectConfig(h *connectHarness, mode, store string) {
	h.writeConfig(func(m map[string]any) {
		m["server"] = map[string]any{"listen": "127.0.0.1:8443", "public_origin": "https://bridge.example.org", "principal": "me",
			"tls": map[string]any{"cert_file": "/etc/ssl/b.crt", "key_file": "/etc/ssl/b.key"}}
		m["auth"] = map[string]any{"mode": mode, "oauth_store": store}
		if mode == "oauth" {
			delete(m, "token")
		}
	})
}

func TestConnectInOAuthModeShowsNoHeaderAndSaysWhereTheClientComesFrom(t *testing.T) {
	h := newConnectHarness(t)
	h.outTTY = false
	s5ConnectConfig(h, "oauth", "/var/lib/cirak/oauth.json")
	if code := h.run(); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	out := h.out.String()
	want := "Connector values (Claude Chat, custom connector):\n" +
		"  URL:     https://bridge.example.org/mcp\n" +
		"  Auth:    OAuth, \"Your own OAuth client\": the client id and secret that `cirak oauth client` printed; there is no header and no token\n"
	if !strings.Contains(out, want) {
		t.Fatalf("the oauth values screen differs:\n--- got\n%s--- want\n%s", out, want)
	}
	for _, no := range []string{"Header:", "Token:", "--show-token", harnessToken} {
		if strings.Contains(out, no) {
			t.Errorf("an oauth values screen holds %q:\n%s", no, out)
		}
	}
}

func TestConnectInBothModeShowsTheHeaderAndTheOAuthWay(t *testing.T) {
	h := newConnectHarness(t)
	h.outTTY = false
	s5ConnectConfig(h, "both", "/var/lib/cirak/oauth.json")
	if code := h.run(); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	out := h.out.String()
	for _, want := range []string{"  URL:     https://bridge.example.org/mcp\n", "  Header:  Authorization: Bearer <the contents of " + h.tokenPath + ">\n", "  Token:   not shown (--show-token prints it on a terminal)\n", "  Or OAuth, \"Your own OAuth client\": the client id and secret that `cirak oauth client` printed\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestConnectTunnelIsRefusedInOAuthModeBecauseAGrantIsBoundToItsAddress(t *testing.T) {
	h := newConnectHarness(t)
	s5ConnectConfig(h, "oauth", "/var/lib/cirak/oauth.json")
	before := h.configBytes()
	h.stdin = "y\n"
	code := h.run("--tunnel", "cloudflared")
	out := h.out.String() + h.errb.String()
	if code == 0 || !strings.Contains(out, "auth.mode=oauth") || !strings.Contains(out, "address changes") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if h.starts != 0 || h.configBytes() != before {
		t.Fatalf("a tunnel was started or the config changed: starts %d", h.starts)
	}
}

func TestConnectTunnelInBothModeSaysTheGrantsDoNotSurviveTheAddress(t *testing.T) {
	h := newConnectHarness(t)
	h.outTTY = false
	st := newS5Store(t, defaultPrincipal) // a store the start accepts (an owner the principal names): the config check after the tunnel's config change REFUSES one it does not
	h.writeConfig(func(m map[string]any) {
		m["auth"] = map[string]any{"mode": "both", "oauth_store": st.path}
	})
	h.stdin = "y\n"
	done := h.runAsync("--tunnel", "cloudflared")
	h.waitOut("Quick tunnel (experimental): the address changes")
	h.cancel()
	h.await(done)
	if !strings.Contains(h.out.String(), "OAuth grant") {
		t.Errorf("both: the tunnel screen does not say what happens to OAuth grants:\n%s", h.out.String())
	}
}

// B P3-3: `--owner` is server.principal; a different one is said so (the store's own sentence is about the configuration, which the file commands do not read).
func TestOAuthCommandsSayThatOwnerMustBeTheServerPrincipalWhenTheOwnerDiffers(t *testing.T) {
	st := newS5Store(t, "operator")
	cid, _, _ := st.s.CreateClient(s5Redirect())
	st.grant(t, "operator", cid)
	for _, sub := range []string{"list", "revoke"} {
		args := []string{sub, "--store", st.path, "--owner", "me"}
		if sub == "revoke" {
			args = append(args, "gnt_x")
		}
		code, _, errs := oauthRun(t, args...)
		if code != 1 || !strings.Contains(errs, "--owner") || !strings.Contains(errs, "server.principal") {
			t.Errorf("%s: exit %d, %q", sub, code, errs)
		}
	}
}
