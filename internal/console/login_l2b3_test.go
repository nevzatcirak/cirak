package console

import (
	"net/http"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/oidccheck/oidctest"
)

// LOGIN-L2b-3 (task #2262, D161 item 1): the gate's template /login/settings: a strict body with a write-only secret, the proof, and an answer that carries nothing back.

const settingsBody = `{"issuer":"https://id.example.test/realms/a","client_id":"cirak-console","client_secret":"S3cret-Value_123","sub":"abc-123","name":"maintainer","code":"` + codeOK + `"}`

func TestTheSettingsBodyIsExactlySixKeysEachOnceAndNothingElse(t *testing.T) {
	if b, ok := DecodeLoginSettings([]byte(settingsBody)); !ok || b.ClientSecret != "S3cret-Value_123" || b.Code != codeOK || b.Sub != "abc-123" {
		t.Fatalf("%+v %v", b, ok)
	}
	bad := map[string]string{
		"duplicate key":       `{"issuer":"https://a.example.test","issuer":"https://b.example.test","client_id":"c","client_secret":"","sub":"s","name":"","code":""}`,
		"upper-case key":      `{"Issuer":"https://a.example.test","client_id":"c","client_secret":"","sub":"s","name":"","code":""}`,
		"unknown key":         `{"issuer":"https://a.example.test","client_id":"c","client_secret":"","sub":"s","name":"","code":"","x":"y"}`,
		"a missing key":       `{"issuer":"https://a.example.test","client_id":"c","client_secret":"","sub":"s","code":""}`,
		"an escape":           `{"issuer":"https://a.example.test","client_id":"c\u0041","client_secret":"","sub":"s","name":"","code":""}`,
		"a number":            `{"issuer":"https://a.example.test","client_id":"c","client_secret":5,"sub":"s","name":"","code":""}`,
		"null":                `{"issuer":null,"client_id":"c","client_secret":"","sub":"s","name":"","code":""}`,
		"a nested object":     `{"issuer":{"a":"b"},"client_id":"c","client_secret":"","sub":"s","name":"","code":""}`,
		"data after it":       settingsBody + `{}`,
		"an array":            `[` + settingsBody + `]`,
		"empty issuer":        `{"issuer":"","client_id":"c","client_secret":"","sub":"s","name":"","code":""}`,
		"empty sub":           `{"issuer":"https://a.example.test","client_id":"c","client_secret":"","sub":"","name":"","code":""}`,
		"a secret with space": `{"issuer":"https://a.example.test","client_id":"c","client_secret":"abc def ghi","sub":"s","name":"","code":""}`,
		"a long value":        `{"issuer":"https://a.example.test","client_id":"` + strings.Repeat("c", 513) + `","client_secret":"","sub":"s","name":"","code":""}`,
		"a bad code":          `{"issuer":"https://a.example.test","client_id":"c","client_secret":"","sub":"s","name":"","code":"XYZ"}`,
	}
	for name, body := range bad {
		if _, ok := DecodeLoginSettings([]byte(body)); ok {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestASettingsWriteGoesToTheLoginSocketAsOneFixedBodyAndTheAnswerCarriesNothing(t *testing.T) {
	r := newLoginSockRig(t, "both", oidctest.Knobs{})
	r.sock.body = `{"ticket":"` + strings.Repeat("ab", 16) + `","issuer":"https://leak.example.test","client_secret":"leak","extra":"x"}`
	w := serve(r.g, wreq("/login/settings", settingsBody))
	if w.Code != 200 || w.Body.String() != `{"ticket":"`+strings.Repeat("ab", 16)+`"}` {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
	if len(r.sock.calls) != 1 || r.sock.calls[0].URL.Path != "/login/settings" || r.sock.bodies[0] != string(EncodeLoginSettings(LoginSettingsBody{Issuer: "https://id.example.test/realms/a", ClientID: "cirak-console", ClientSecret: "S3cret-Value_123", Sub: "abc-123", Name: "maintainer", Code: codeOK})) {
		t.Fatalf("%+v %q", r.sock.calls, r.sock.bodies)
	}
	if len(r.acts) != 1 {
		t.Fatalf("%+v", r.acts)
	}
	for _, a := range r.acts { // the audit has the closed words and never a value
		if a.Action != "settings" || a.Event != "login_settings" || strings.Contains(a.Action+a.Reason+a.Code+a.Operator+a.Route+a.Project+a.Worker, "S3cret") || strings.Contains(a.Action+a.Reason+a.Code+a.Operator+a.Route, codeOK) {
			t.Fatalf("%+v", a)
		}
	}
}

func TestTheSettingsNeedTheShellCodeFromTheProxyPathAndAreRefusedFromASession(t *testing.T) {
	r := newLoginSockRig(t, "both", oidctest.Knobs{})
	noCode := strings.Replace(settingsBody, `"code":"`+codeOK+`"`, `"code":""`, 1)
	if w := serve(r.g, wreq("/login/settings", noCode)); w.Code != 403 {
		t.Errorf("no code: %d", w.Code)
	}
	if len(r.sock.calls) != 0 {
		t.Fatalf("a refusal reached the socket")
	}
	r.turnOn(t)
	sess := r.l2Rig.login(t)
	w := serve(r.g, wreq("/login/settings", settingsBody, func(q *http.Request) {
		q.Header.Del(HeaderGate)
		q.Header.Del(HeaderUser)
		q.Header.Del(HeaderEmail)
		q.AddCookie(sess)
	}))
	if w.Code != 403 || len(r.sock.calls) != 0 {
		t.Fatalf("from a session of the provider itself (it could change the provider that signs it in): %d, %d calls", w.Code, len(r.sock.calls))
	}
}

func TestTheSettingsAreNotATemplateWithoutTheLoginSocketAndTheSecretIsInNoAnswerOfTheGate(t *testing.T) {
	g, up, _ := newGate(t, func(o *Options) { o.ProjectsTransport = &fakeProjects{} })
	w := serve(g, wreq("/login/settings", settingsBody))
	if w.Code != http.StatusNotFound || up.count() != 0 || strings.Contains(w.Body.String(), "S3cret") {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
}
