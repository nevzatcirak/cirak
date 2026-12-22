package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/profiles"
)

// ADR-038 A2 HP1: the Bridge's half of the profile forms. A canary secret goes through every route and must be in no answer, audit line, log line or model.

const hpCanary = "CANARY-sk-ant-oat01-0123456789abcdef-DO-NOT-LEAK"

type hpRig struct {
	svc   *profilesService
	dir   string
	audit []profilesAudit
	gate  string
}

func newHPRig(t *testing.T, gate string) *hpRig {
	t.Helper()
	d, err := os.MkdirTemp("", "hp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	rig := &hpRig{dir: filepath.Join(d, "profiles"), gate: gate}
	rig.svc = &profilesService{store: &profiles.Store{Dir: rig.dir}, audit: func(a profilesAudit) { rig.audit = append(rig.audit, a) },
		userGate: func() (string, string) { return rig.gate, "detail with /proc/12/exe" }}
	return rig
}

func (r *hpRig) post(path, body string, mods ...func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cirak-Operator", "nevzatcirak")
	for _, m := range mods {
		if m != nil {
			m(req)
		}
	}
	w := httptest.NewRecorder()
	r.svc.ServeHTTP(w, req)
	return w
}

func TestProfileFieldsAreVersionedThroughTheSocket(t *testing.T) {
	rig := newHPRig(t, "")
	fields := func(v int) string {
		return fmt.Sprintf(`{"version":%d,"description":"d","model":"claude-opus-5-5","git_name":"A","git_email":"a@b.example"}`, v)
	}
	if w := rig.post("/profiles/default", fields(1)); w.Code != 200 || w.Body.String() != `{"version":2}` {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
	if w := rig.post("/profiles/default", fields(1)); w.Code != 409 || !strings.Contains(w.Body.String(), `"reason":"stale"`) {
		t.Errorf("a stale version: %d %q", w.Code, w.Body.String())
	}
	if w := rig.post("/profiles/work", fields(-1)); w.Code != 400 {
		t.Errorf("version -1: %d", w.Code) // version 0 is a create (task #1529, profilesform_test.go)
	}
	if w := rig.post("/profiles/nope", fields(5)); w.Code != 404 || !strings.Contains(w.Body.String(), "not_found") {
		t.Errorf("an unknown profile: %d %q", w.Code, w.Body.String())
	}
	if len(rig.audit) != 4 || rig.audit[0] != (profilesAudit{Operator: "nevzatcirak", Profile: "default", Action: "update", Outcome: "accepted", Version: 2}) || rig.audit[1].Outcome != "refused" || rig.audit[1].Reason != "stale" {
		t.Errorf("audit %+v", rig.audit)
	}
}

func TestASecretIsSetReplacedAndDeletedAndNeverEchoed(t *testing.T) {
	var logs bytes.Buffer
	prevSlog, prevLog := slog.Default(), log.Writer()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	log.SetOutput(&logs)
	defer func() { slog.SetDefault(prevSlog); log.SetOutput(prevLog) }()
	rig := newHPRig(t, "")
	rig.svc.audit = slogProfilesAudit // the production line
	var answers []string
	run := func(body string) *httptest.ResponseRecorder {
		w := rig.post("/profiles/default/secrets/github_token", body)
		answers = append(answers, fmt.Sprintf("%d %s %v", w.Code, w.Body.String(), w.Header()))
		return w
	}
	w := run(`{"action":"set","value":"` + hpCanary + `","expires":"2030-01-02"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"fingerprint":"`) || !strings.Contains(w.Body.String(), `"version":2`) {
		t.Fatalf("set: %d %q", w.Code, w.Body.String())
	}
	if w := run(`{"action":"set","value":"` + hpCanary + `"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "exists") {
		t.Errorf("a second set: %d %q", w.Code, w.Body.String())
	}
	if w := run(`{"action":"replace","value":"` + hpCanary + `2"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"version":3`) {
		t.Errorf("replace: %d %q", w.Code, w.Body.String())
	}
	if w := run(`{"action":"set","value":"a b"}`); w.Code != 400 {
		t.Errorf("a value with a space: %d", w.Code)
	}
	if w := run(`{"action":"set","value":"` + hpCanary + `","expires":"2001-01-01"}`); w.Code != 400 || !strings.Contains(w.Body.String(), "json") && !strings.Contains(w.Body.String(), "expiry") {
		t.Errorf("a past expiry: %d %q", w.Code, w.Body.String())
	}
	p, _ := rig.svc.store.Get("default")
	if len(p.Secrets) != 1 || p.Secrets[0].Name != "github_token" || p.Secrets[0].Expires.IsZero() == false && p.Version != 3 {
		t.Errorf("%+v", p)
	}
	if b, _ := os.ReadFile(filepath.Join(rig.dir, "secrets", "default", "github_token")); string(b) != hpCanary+"2" {
		t.Errorf("the file is not the replaced value")
	}
	if w := run(`{"action":"delete"}`); w.Code != 200 || w.Body.String() != `{"version":4}` {
		t.Errorf("delete: %d %q", w.Code, w.Body.String())
	}
	if w := run(`{"action":"delete"}`); w.Code != 404 || !strings.Contains(w.Body.String(), "no_such_secret") {
		t.Errorf("a second delete: %d %q", w.Code, w.Body.String())
	}
	// the canary is in no answer, no log line and no file but the secret's own (which is gone)
	if all := strings.Join(answers, "\n") + logs.String() + fmt.Sprintf("%+v", rig.audit); strings.Contains(all, "CANARY") {
		t.Errorf("a value reached an answer or a log: %s", all)
	}
	if !strings.Contains(logs.String(), "profile_change") || !strings.Contains(logs.String(), "fingerprint=") || !strings.Contains(logs.String(), "secret=github_token") {
		t.Errorf("the AUDIT line lacks its fields: %s", logs.String())
	}
	if _, err := os.Lstat(filepath.Join(rig.dir, "secrets", "default", "github_token")); err == nil {
		t.Errorf("a deleted secret's file is still there")
	}
	if st, _ := os.ReadFile(filepath.Join(rig.dir, "profiles.json")); strings.Contains(string(st), "CANARY") {
		t.Errorf("profiles.json holds a value")
	}
}

func TestTheSocketRefusesBeforeItTouchesTheStore(t *testing.T) {
	big := `{"action":"set","value":"` + strings.Repeat("a", 5000) + `"}`
	for name, c := range map[string]struct {
		path, body string
		mod        func(*http.Request)
		status     int
	}{
		"no operator":       {"/profiles/default/secrets/k", `{"action":"set","value":"v"}`, func(r *http.Request) { r.Header.Del("X-Cirak-Operator") }, 403},
		"bad operator":      {"/profiles/default/secrets/k", `{"action":"set","value":"v"}`, func(r *http.Request) { r.Header.Set("X-Cirak-Operator", "a b") }, 403},
		"GET":               {"/profiles/default/secrets/k", ``, func(r *http.Request) { r.Method = "GET" }, 405},
		"PUT":               {"/profiles/default", ``, func(r *http.Request) { r.Method = "PUT" }, 405},
		"form type":         {"/profiles/default/secrets/k", `action=set&value=v`, func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }, 400},
		"two content types": {"/profiles/default/secrets/k", `{"action":"set","value":"v"}`, func(r *http.Request) { r.Header.Add("Content-Type", "application/json") }, 400},
		"oversize":          {"/profiles/default/secrets/k", big, nil, 400},
		"unknown key":       {"/profiles/default/secrets/k", `{"action":"set","value":"v","x":1}`, nil, 400},
		"query":             {"/profiles/default/secrets/k?x=1", `{"action":"set","value":"v"}`, nil, 404},
		"bad profile":       {"/profiles/De%20fault", `{}`, nil, 404},
		"bad secret":        {"/profiles/default/secrets/A-b", `{"action":"set","value":"v"}`, nil, 404},
		"other path":        {"/projects", `{}`, nil, 404},
		"root":              {"/", `{}`, nil, 404},
	} {
		rig := newHPRig(t, "")
		w := rig.post(c.path, c.body, c.mod)
		if w.Code != c.status {
			t.Errorf("%s: %d, want %d (%s)", name, w.Code, c.status, w.Body.String())
		}
		if _, err := os.Lstat(rig.dir); err == nil {
			t.Errorf("%s: the store directory was created", name)
		}
		if len(rig.audit) != 1 || rig.audit[0].Outcome != "refused" {
			t.Errorf("%s: audit %+v", name, rig.audit)
		}
	}
}

// ADR-040 3.1: asked on every change. A deployment that shares a uid with a harness refuses, writes no file, and the refusal word is the gate's.
func TestASameUserDeploymentRefusesEveryChangeAndWritesNothing(t *testing.T) {
	for _, word := range []string{gateSameUser, gateOwnerUnknown} {
		rig := newHPRig(t, word)
		var logs bytes.Buffer
		prev := log.Writer()
		log.SetOutput(&logs)
		w1 := rig.post("/profiles/default/secrets/k", `{"action":"set","value":"`+hpCanary+`"}`)
		w2 := rig.post("/profiles/default", `{"version":1,"description":"","model":"","git_name":"","git_email":""}`)
		log.SetOutput(prev)
		for _, w := range []*httptest.ResponseRecorder{w1, w2} {
			if w.Code != 403 || !strings.Contains(w.Body.String(), `"reason":"`+word+`"`) || strings.Contains(w.Body.String(), "/proc") || strings.Contains(w.Body.String(), "CANARY") {
				t.Errorf("%s: %d %q", word, w.Code, w.Body.String())
			}
		}
		if _, err := os.Lstat(rig.dir); err == nil {
			t.Errorf("%s: the store was touched", word)
		}
		if strings.Contains(logs.String(), "CANARY") {
			t.Errorf("%s: a value in the log: %s", word, logs.String())
		}
	}
	// the gate turning on after the start is honoured: the first change passes, the second is refused
	rig := newHPRig(t, "")
	if w := rig.post("/profiles/default/secrets/k", `{"action":"set","value":"v"}`); w.Code != 200 {
		t.Fatal(w.Code)
	}
	rig.gate = gateSameUser
	if w := rig.post("/profiles/default/secrets/k", `{"action":"delete"}`); w.Code != 403 {
		t.Errorf("after the deployment became same-user: %d", w.Code)
	}
	if p, _ := rig.svc.store.Get("default"); len(p.Secrets) != 1 {
		t.Errorf("a refused delete deleted: %+v", p)
	}
	var s dashboard.ProfilesSource = rig.svc
	m, err := s.Profiles(context.Background())
	if err != nil || m.Blocked != gateSameUser {
		t.Errorf("the page model must carry the reason: %+v %v", m, err)
	}
}

func TestTheProfileModelHasNoValueAndTheSourceIsNilWithoutAStateDir(t *testing.T) {
	rig := newHPRig(t, "")
	rig.post("/profiles/default/secrets/k", `{"action":"set","value":"`+hpCanary+`"}`)
	m, err := rig.svc.Profiles(context.Background())
	if err != nil || len(m.Profiles) != 1 || len(m.Profiles[0].Secrets) != 1 || len(m.Profiles[0].Secrets[0].Fingerprint) != 8 {
		t.Fatalf("%+v %v", m, err)
	}
	if out := fmt.Sprintf("%+v %#v", m, m); strings.Contains(out, "CANARY") {
		t.Errorf("the model holds a value: %s", out)
	}
	if s := profilesSource(func(string) string { return "" }); s != nil {
		t.Errorf("a source without a state directory: %v", s)
	}
	if s := profilesSource(func(k string) string {
		if k == "CIRAK_WORKSPACE_STATE_DIR" {
			return "relative/dir"
		}
		return ""
	}); s != nil {
		t.Errorf("a relative state directory: %v", s)
	}
	if d := profilesStoreDir(func(k string) string {
		if k == "CIRAK_WORKSPACE_STATE_DIR" {
			return "/var/lib/cirak/ws"
		}
		return ""
	}); d != "/var/lib/cirak/ws/profiles" {
		t.Errorf("store dir %q", d)
	}
}

func TestOpenProfilesSocketRefusalsAndSilence(t *testing.T) {
	rig := newHPRig(t, "")
	d := sockDir(t)
	p := filepath.Join(d, "pf.sock")
	key := console.EnvProfilesSocket
	if s, err := openProfilesSocket(psEnv(nil), rig.svc, false); s != nil || err != nil {
		t.Fatalf("unset: %v %v", s, err)
	}
	if _, err := openProfilesSocket(psEnv(map[string]string{key: p}), nil, false); err == nil || !strings.Contains(err.Error(), "state_dir") {
		t.Errorf("no store: %v", err)
	}
	if s, err := openProfilesSocket(psEnv(map[string]string{key: p}), rig.svc, true); s != nil || err != nil {
		t.Errorf("read-only: %v %v", s, err)
	}
	if _, err := os.Lstat(p); err == nil {
		t.Error("a read-only process created the socket")
	}
	for _, other := range []string{"CIRAK_ADMIN_SOCKET", "CIRAK_DASHBOARD_SOCKET", console.EnvProjectsSocket, console.EnvExtensionsSocket} {
		if _, err := openProfilesSocket(psEnv(map[string]string{key: p, other: p}), rig.svc, false); err == nil || !strings.Contains(err.Error(), "own socket") {
			t.Errorf("shared with %s: %v", other, err)
		}
	}
	rig.gate = gateSameUser
	if s, err := openProfilesSocket(psEnv(map[string]string{key: p}), rig.svc, false); s != nil || err != nil {
		t.Errorf("same user: %v %v", s, err)
	}
	if _, err := os.Lstat(p); err == nil {
		t.Error("a same-user deployment created the socket")
	}
	rig.gate = ""
	s, err := openProfilesSocket(psEnv(map[string]string{key: p}), rig.svc, false)
	if err != nil || s == nil {
		t.Fatalf("open: %v %v", s, err)
	}
	defer s.Close()
	if fi, err := os.Lstat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("socket mode: %v %v", fi, err)
	}
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", p)
	}}, Timeout: 5 * time.Second}
	req, _ := http.NewRequest("POST", "http://x.invalid/profiles/default/secrets/k", strings.NewReader(`{"action":"set","value":"v"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cirak-Operator", "nevzatcirak")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), "fingerprint") {
		t.Errorf("over the socket: %d %s", resp.StatusCode, b)
	}
	for _, path := range []string{"/projects", "/", "/workers/w1/extensions/approve", "/mcp", "/profiles"} {
		resp, err := c.Post("http://x.invalid"+path, "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Errorf("POST %s on the profiles socket: %d", path, resp.StatusCode)
		}
	}
}

func TestProfilesErrorWordsAreClosed(t *testing.T) {
	for err, want := range map[error]int{profiles.ErrStale: 409, profiles.ErrExists: 409, profiles.ErrTooMany: 409, profiles.ErrNotFound: 404, profiles.ErrNoSuchSec: 404,
		profiles.ErrName: 400, profiles.ErrSecret: 400, profiles.ErrField: 400, profiles.ErrValue: 400, profiles.ErrExpiry: 400, profiles.ErrStore: 500, os.ErrPermission: 500} {
		if e := profilesErrorAnswer(err); e.status != want || strings.ContainsAny(e.reason, "/ ") {
			t.Errorf("%v: %+v", err, e)
		}
	}
}

func TestChatSeesNamesAndDescriptionsOnly(t *testing.T) {
	rig := newHPRig(t, "")
	rig.post("/profiles/default", `{"version":1,"description":"for the team","model":"claude-opus-5-5","git_name":"A","git_email":"a@b.example"}`)
	rig.post("/profiles/default/secrets/k", `{"action":"set","value":"`+hpCanary+`"}`)
	rig.post("/profiles/work", `{"version":-1,"description":"x","model":"","git_name":"","git_email":""}`) // refused: a negative version is no version
	if _, err := rig.svc.store.SetFields("paths", 0, profiles.Fields{Description: "see /etc/passwd"}); err != nil {
		t.Fatal(err)
	}
	got := chatProfiles{store: rig.svc.store}.ChatProfiles()
	if len(got) != 2 || got[0].Name != "default" || got[0].Description != "for the team" || got[1].Name != "paths" || got[1].Description != "" {
		t.Errorf("%+v", got)
	}
	if out := fmt.Sprintf("%+v %#v", got, got); strings.Contains(out, "CANARY") || strings.Contains(out, "claude-opus") || strings.Contains(out, "a@b.example") {
		t.Errorf("Chat sees more than a name and a description: %s", out)
	}
	if got := (chatProfiles{store: &profiles.Store{Dir: filepath.Join(rig.dir, "nope")}}).ChatProfiles(); got != nil {
		t.Errorf("a missing store: %+v", got)
	}
	if profilesChat(func(string) string { return "" }) != nil {
		t.Error("a lister without a state directory (a typed nil?)")
	}
}

// Nothing outside the Bridge's profile socket writes a profile: no MCP, Chat, dashboard or client code calls a writer of the store.
func TestOnlyTheProfilesSocketWritesAProfile(t *testing.T) {
	writers := []string{".PutSecret(", ".DeleteSecret(", ".SetFields("}
	seen := 0
	for _, dir := range []string{"../../internal", "."} {
		_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.Contains(path, "internal/profiles/") {
				return nil
			}
			b, _ := os.ReadFile(path)
			for _, w := range writers {
				if strings.Contains(string(b), w) {
					if filepath.Base(path) != "profilessocket.go" {
						t.Errorf("%s calls %s", path, w)
					}
					seen++
				}
			}
			return nil
		})
	}
	if seen == 0 {
		t.Error("the scan found no writer call: it looks at the wrong places")
	}
	// that no function of internal/profiles can read a secret file is pinned in that package (TestNoCodeOfTheStoreOpensAFileForReadingButTheRecord)
}

func sprintv(v any) string  { return fmt.Sprintf("%+v", v) }
func sprintsv(v any) string { return fmt.Sprintf("%#v", v) }

// ---- HP4: the OpenCode body ---------------------------------------------------------------------------------------------------------------------------------

const hpOCBody = `{"model":"acme/big-1","provider":{"acme":{"options":{"apiKey":{"secret":"acme_key"}},"models":{"big-1":{}}}}}`

func hpOCReq(v int, body string) string { return fmt.Sprintf(`{"version":%d,"body":%s}`, v, body) }

func TestAnOpenCodeBodyIsSetThroughTheSocketKeptCanonicalAndAuditedWithoutIt(t *testing.T) {
	rig := newHPRig(t, "")
	if w := rig.post("/profiles/default/secrets/acme_key", `{"action":"set","value":"`+hpCanary+`"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	p, _ := rig.svc.store.Get("default")
	if w := rig.post("/profiles/default/opencode", hpOCReq(p.Version, hpOCBody)); w.Code != 200 || w.Body.String() != fmt.Sprintf(`{"version":%d}`, p.Version+1) {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
	got, _ := rig.svc.store.Get("default")
	if !strings.Contains(got.OpenCode, `"secret": "acme_key"`) || strings.Contains(got.OpenCode, hpCanary) {
		t.Errorf("stored body %q", got.OpenCode)
	}
	// the page model carries the canonical body (references only)
	m, err := rig.svc.Profiles(context.Background())
	if err != nil || len(m.Profiles) == 0 || m.Profiles[0].OpenCode != got.OpenCode {
		t.Errorf("model %+v %v", m, err)
	}
	last := rig.audit[len(rig.audit)-1]
	if last != (profilesAudit{Operator: "nevzatcirak", Profile: "default", Action: "opencode", Outcome: "accepted", Version: got.Version}) {
		t.Errorf("audit %+v", last)
	}
	if w := rig.post("/profiles/default/opencode", hpOCReq(got.Version, "null")); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if c, _ := rig.svc.store.Get("default"); c.OpenCode != "" {
		t.Errorf("not cleared: %q", c.OpenCode)
	}
	if last := rig.audit[len(rig.audit)-1]; last.Action != "opencode_clear" {
		t.Errorf("audit %+v", last)
	}
	if strings.Contains(fmt.Sprintf("%+v", rig.audit), "acme/big-1") {
		t.Errorf("the audit holds the body: %+v", rig.audit)
	}
}

func TestTheOpenCodeRouteRefusesWithClosedWordsAndChangesNothing(t *testing.T) {
	rig := newHPRig(t, "")
	p, _ := rig.svc.store.Get("default")
	for name, c := range map[string]struct {
		body   string
		status int
		reason string
	}{
		"missing secret": {hpOCReq(p.Version, hpOCBody), 400, "no_such_secret"},
		"widening key":   {hpOCReq(p.Version, `{"permission":{"bash":"allow"}}`), 400, "json"},
		"literal key":    {hpOCReq(p.Version, `{"provider":{"a":{"options":{"apiKey":"`+hpCanary+`"},"models":{"m":{}}}}}`), 400, "json"},
		"stale":          {hpOCReq(p.Version+5, "null"), 409, "stale"},
		"not json":       {`nope`, 400, "json"},
	} {
		w := rig.post("/profiles/default/opencode", c.body)
		if w.Code != c.status || !strings.Contains(w.Body.String(), `"reason":"`+c.reason+`"`) || strings.Contains(w.Body.String(), "CANARY") {
			t.Errorf("%s: %d %q", name, w.Code, w.Body.String())
		}
	}
	if got, _ := rig.svc.store.Get("default"); got.Version != p.Version || got.OpenCode != "" {
		t.Errorf("a refused request changed the profile: %+v", got)
	}
	for _, a := range rig.audit {
		if a.Outcome != "refused" || strings.Contains(fmt.Sprintf("%+v", a), "CANARY") {
			t.Errorf("audit %+v", a)
		}
	}
	// the same-user rule and the shape checks apply as on the other routes
	rig2 := newHPRig(t, "workers_same_user")
	if w := rig2.post("/profiles/default/opencode", hpOCReq(1, "null")); w.Code != 403 {
		t.Errorf("same-user: %d", w.Code)
	}
	if w := newHPRig(t, "").post("/profiles/default/opencode", hpOCReq(1, "null"), func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }); w.Code != 400 {
		t.Errorf("content type: %d", w.Code)
	}
	if w := newHPRig(t, "").post("/profiles/default/opencode", hpOCReq(1, "null"), func(r *http.Request) { r.Header.Del("X-Cirak-Operator") }); w.Code != 403 {
		t.Errorf("operator: %d", w.Code)
	}
	if w := newHPRig(t, "").post("/profiles/default/opencode?x=1", hpOCReq(1, "null")); w.Code != 404 {
		t.Errorf("query: %d", w.Code)
	}
}

func TestTheOpenCodeRouteTakesBodiesPastFourKiBAndTheOthersDoNot(t *testing.T) {
	rig := newHPRig(t, "")
	p, _ := rig.svc.store.Get("default")
	big := `{"agent":{"a":{"description":"d","prompt":"` + strings.Repeat("a", 4000) + `"},"b":{"description":"d","prompt":"` + strings.Repeat("b", 1500) + `"}}}`
	if w := rig.post("/profiles/default/opencode", hpOCReq(p.Version, big)); w.Code != 200 {
		t.Errorf("opencode body over 4 KiB: %d %s", w.Code, w.Body.String())
	}
	if w := rig.post("/profiles/default/opencode", hpOCReq(p.Version+1, `{"agent":{"a":{"description":"d","prompt":"`+strings.Repeat("a", 21<<10)+`"}}}`)); w.Code != 400 {
		t.Errorf("over the route bound: %d", w.Code)
	}
	// review #1521 P3-1: the 4 KiB bound of the two older routes is the Bridge's own, with the reason word "body" (a 20 KiB bound would answer another reason)
	if w := rig.post("/profiles/default", `{"version":1,"description":"`+strings.Repeat("a", 5000)+`","model":"","git_name":"","git_email":""}`); w.Code != 400 || !strings.Contains(w.Body.String(), `"reason":"body"`) {
		t.Errorf("fields over 4 KiB: %d %s", w.Code, w.Body.String())
	}
	if w := rig.post("/profiles/default/secrets/k", `{"action":"set","value":"`+strings.Repeat("a", 5000)+`"}`); w.Code != 400 || !strings.Contains(w.Body.String(), `"reason":"body"`) {
		t.Errorf("a secret request over 4 KiB: %d %s", w.Code, w.Body.String())
	}
}
