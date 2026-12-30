package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
)

// SETTINGS-S4: the settings socket, in process, with a fake tree and no listener.
type setRig struct {
	svc   *settingsService
	dir   string
	env   map[string]string
	audit []config.ChangeAudit
}

func newSetRig(t *testing.T, pin map[string]config.Source) *setRig {
	r := &setRig{dir: filepath.Join(t.TempDir(), "settings"), env: map[string]string{}}
	ch := &config.Changer{Dir: r.dir, UID: uint32(os.Geteuid()), Started: time.Now().Add(-time.Hour), Now: time.Now, Eff: func(e string) string { return r.env[e] },
		Source: func(p string) config.Source { return pin[p] }, Audit: func(a config.ChangeAudit) { r.audit = append(r.audit, a) }, Locked: func() []string { return nil }}
	r.svc = &settingsService{ch: ch, userGate: func() (string, string) { return "", "" }}
	return r
}

func (r *setRig) do(method, path, ct, body, operator string) (int, map[string]any) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	if operator != "" {
		req.Header.Set("X-Cirak-Operator", operator)
	}
	w := httptest.NewRecorder()
	r.svc.ServeHTTP(w, req)
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

func TestTheSettingsSocketChangesAFreeKeyAndSaysRestartNeeded(t *testing.T) {
	r := newSetRig(t, nil)
	code, m := r.do("POST", "/settings/change", "application/json", `{"key":"liveness.no_progress_s","value":300}`, "ada")
	if code != 200 || m["restart_needed"] != true {
		t.Fatalf("%d %v", code, m)
	}
	if len(r.audit) != 1 || r.audit[0].Who != "ada" || r.audit[0].New != "300" || r.audit[0].Outcome != "applied" {
		t.Errorf("audit: %+v", r.audit)
	}
	if f, _ := config.ReadOverlay(r.dir, uint32(os.Geteuid())); f == nil || f.EnvForm("liveness.no_progress_s") != "300" {
		t.Error("not written")
	}
	code, m = r.do("GET", "/settings", "", "", "ada")
	rows, _ := m["rows"].([]any)
	if code != 200 || len(rows) != 15 {
		t.Fatalf("list: %d %v", code, m)
	}
	found := false
	for _, x := range rows {
		row := x.(map[string]any)
		if row["Key"] == "liveness.no_progress_s" {
			found = true
			if row["State"] != config.StateRestartDue {
				t.Errorf("state after a change: %v", row)
			}
		}
	}
	if !found {
		t.Error("key missing from the list")
	}
}

func TestTheSettingsSocketRefusesWithClosedWordsAndNeverAValue(t *testing.T) {
	pin := map[string]config.Source{"liveness.tool_long_s": config.FromEnv}
	r := newSetRig(t, pin)
	for _, c := range []struct {
		name, key, val string
		status         int
		reason         string
	}{
		{"second yes", "server.listen", `"0.0.0.0:1"`, 403, config.ChangeSecondYes},
		{"closed", "settings.dir", `"/x"`, 403, config.ChangeClosed},
		{"pinned", "liveness.tool_long_s", `700`, 403, config.ChangePinned},
		{"unknown", "no.such_key", `1`, 404, config.ChangeUnknownKey},
		{"invalid", "liveness.no_progress_s", `"fast"`, 400, config.ChangeInvalid},
	} {
		code, m := r.do("POST", "/settings/change", "application/json", `{"key":"`+c.key+`","value":`+c.val+`}`, "ada")
		if code != c.status || m["reason"] != c.reason || m["error_code"] != "REFUSED" {
			t.Errorf("%s: %d %v", c.name, code, m)
		}
		if b, _ := json.Marshal(m); strings.Contains(string(b), "0.0.0.0") || strings.Contains(string(b), "fast") {
			t.Errorf("%s: a value in the answer: %s", c.name, b)
		}
	}
	for _, a := range r.audit {
		if a.Outcome != "refused" || a.Old != "" || a.New != "" {
			t.Errorf("a refusal line carries a value: %+v", a)
		}
	}
}

func TestTheSettingsSocketChecksTheRequestBeforeAskingAnything(t *testing.T) {
	r := newSetRig(t, nil)
	ok := `{"key":"liveness.no_progress_s","value":300}`
	for _, c := range []struct {
		name, method, path, ct, body, op string
		status                           int
	}{
		{"no operator", "POST", "/settings/change", "application/json", ok, "", 403},
		{"a bad operator", "POST", "/settings/change", "application/json", ok, "a b", 403},
		{"wrong method on change", "GET", "/settings/change", "", "", "ada", 405},
		{"wrong method on list", "POST", "/settings", "application/json", ok, "ada", 405},
		{"another path", "POST", "/settings/other", "application/json", ok, "ada", 404},
		{"a query", "POST", "/settings/change?x=1", "application/json", ok, "ada", 404},
		{"no content type", "POST", "/settings/change", "", ok, "ada", 400},
		{"text content type", "POST", "/settings/change", "text/plain", ok, "ada", 400},
		{"an extra field", "POST", "/settings/change", "application/json", `{"key":"liveness.no_progress_s","value":1,"x":1}`, "ada", 400},
		{"no value", "POST", "/settings/change", "application/json", `{"key":"liveness.no_progress_s"}`, "ada", 400},
		{"a key twice", "POST", "/settings/change", "application/json", `{"key":"liveness.no_progress_s","key":"x","value":1}`, "ada", 400},
		{"a bad key shape", "POST", "/settings/change", "application/json", `{"key":"../../etc","value":1}`, "ada", 400},
		{"trailing data", "POST", "/settings/change", "application/json", ok + `{}`, "ada", 400},
		{"too large", "POST", "/settings/change", "application/json", `{"key":"harness.claude.model","value":"` + strings.Repeat("x", settingsBodyMax) + `"}`, "ada", 400},
	} {
		code, _ := r.do(c.method, c.path, c.ct, c.body, c.op)
		if code != c.status {
			t.Errorf("%s: %d, want %d", c.name, code, c.status)
		}
	}
	if len(r.audit) != 0 {
		t.Errorf("a request refused before the change was audited as a change: %+v", r.audit)
	}
	if _, err := os.Stat(r.dir); err == nil {
		t.Error("something was written")
	}
}

func TestTheSettingsSocketAsksTheSameUserGateOnEveryRequest(t *testing.T) {
	r := newSetRig(t, nil)
	n := 0
	r.svc.userGate = func() (string, string) { n++; return gateOwnerUnknown, "x" }
	for _, p := range [][2]string{{"GET", "/settings"}, {"POST", "/settings/change"}} {
		if code, m := r.do(p[0], p[1], "application/json", `{"key":"liveness.no_progress_s","value":300}`, "ada"); code != 403 || m["reason"] != gateOwnerUnknown {
			t.Errorf("%v: %d %v", p, code, m)
		}
	}
	if n != 2 {
		t.Errorf("the gate was asked %d times", n)
	}
	if _, err := os.Stat(r.dir); err == nil {
		t.Error("something was written")
	}
	r.svc.userGate = nil
	if code, _ := r.do("GET", "/settings", "", "", "ada"); code != 403 {
		t.Errorf("no gate configured: %d", code)
	}
}

func TestTheSettingsSocketIsOffWithoutASettingsDirAndNeedsOneWhenItsKeyIsSet(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if svc := settingsServiceFromEnv(env(nil), settingsChangerFromEnv(env(nil), mustResolve(t), time.Now())); svc != nil {
		t.Error("a service without settings.dir")
	}
	if s, err := openSettingsSocket(env(nil), nil, false); s != nil || err != nil {
		t.Errorf("unset: %v %v", s, err)
	}
	sock := map[string]string{"CIRAK_CONSOLE_SETTINGS_SOCKET": filepath.Join(t.TempDir(), "s.sock")}
	if _, err := openSettingsSocket(env(sock), nil, false); err == nil || !strings.Contains(err.Error(), "settings.dir") {
		t.Errorf("a socket with nowhere to write: %v", err)
	}
	if s, err := openSettingsSocket(env(sock), nil, true); s != nil || err != nil {
		t.Errorf("read-only: %v %v", s, err)
	}
	both := map[string]string{"CIRAK_CONSOLE_SETTINGS_SOCKET": "/run/x.sock", "CIRAK_CONSOLE_WORKSPACES_SOCKET": "/run/x.sock"}
	if _, err := openSettingsSocket(env(both), nil, false); err == nil || !strings.Contains(err.Error(), "own socket") {
		t.Errorf("a shared path: %v", err)
	}
	var b *settingsSocket
	b.Close() // safe on nil
}

func TestTheAuditLineOfAChangeCarriesOldAndNewOnlyWhenApplied(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(prev)
	slogSettingsAudit(config.ChangeAudit{Who: "ada", Key: "liveness.tool_long_s", Old: "600", New: "700", Outcome: "applied"})
	slogSettingsAudit(config.ChangeAudit{Who: "ada", Key: "server.listen", Outcome: "refused", Reason: config.ChangeSecondYes})
	out := buf.String()
	if !strings.Contains(out, "old=600") || !strings.Contains(out, "new=700") || !strings.Contains(out, "restart_needed=true") || !strings.Contains(out, "reason=second_yes_needed") {
		t.Errorf("audit text:\n%s", out)
	}
	if lines := strings.Split(strings.TrimSpace(out), "\n"); len(lines) != 2 || strings.Contains(lines[1], "old=") || strings.Contains(lines[1], "new=") {
		t.Errorf("a refusal carries a value:\n%s", out)
	}
	_ = http.StatusOK
}

func mustResolve(t *testing.T) *config.Result {
	t.Helper()
	res, err := config.Resolve(config.Input{Env: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// FIX-2697 (B's P2-1 and P3-1 in #2707): the names are exact and each stands once, however the JSON is spelt; a nested "key" in a value is a value.
func TestTheSettingsBodyHasExactNamesEachOnceAndNothingElse(t *testing.T) {
	for name, body := range map[string]string{
		"B's first":                 `{"Key":"server.read_only","key":"harness.claude.model","value":"x"}`,
		"B's second":                `{"key":"harness.claude.model","KEY":"server.read_only","value":"x"}`,
		"B's third":                 `{"key":"harness.claude.model","value":"x","Value":"y"}`,
		"a capital name alone":      `{"Key":"harness.claude.model","value":"x"}`,
		"an escaped twin":           `{"key":"a.b","key":"server.read_only","value":"x"}`,
		"a mixed case twin of both": `{"kEy":"a.b","value":"x"}`,
		"a capital value name":      `{"key":"a.b","Value":"x"}`,
		"a name twice":              `{"key":"a.b","value":"x","value":"y"}`,
		"no value":                  `{"key":"a.b"}`,
		"no key":                    `{"value":"x"}`,
		"an extra name":             `{"key":"a.b","value":"x","note":"y"}`,
		"not an object":             `["key","a.b"]`,
		"a key that is not text":    `{"key":1,"value":"x"}`,
		"trailing data":             `{"key":"a.b","value":"x"} {}`,
		"trailing garbage":          `{"key":"a.b","value":"x"}x`,
		"a shape that is not a key": `{"key":"A B","value":"x"}`,
		"empty":                     ``,
	} {
		if k, v, ok := decodeSettingsChange([]byte(body)); ok {
			t.Errorf("%s: accepted as %q %s", name, k, v)
		}
	}
	for name, c := range map[string]struct{ body, key, value string }{
		"plain":                     {`{"key":"a.b","value":"x"}`, "a.b", `"x"`},
		"value first":               {`{"value":1,"key":"a.b"}`, "a.b", `1`},
		"a nested key in a value":   {`{"key":"harness.claude.model","value":{"key":1,"Key":2}}`, "harness.claude.model", `{"key":1,"Key":2}`},
		"an escaped name is a name": {`{"key":"a.b","value":null}`, "a.b", `null`},
		"spaces":                    {" {\n \"key\" : \"a.b\" ,\n \"value\" : [1, 2]\n}\n", "a.b", `[1, 2]`},
	} {
		k, v, ok := decodeSettingsChange([]byte(c.body))
		if !ok || k != c.key || string(v) != c.value {
			t.Errorf("%s: %q %s %v", name, k, v, ok)
		}
	}
}
