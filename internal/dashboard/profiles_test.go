package dashboard

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// ADR-038 A2 HP1: the harness profile pages. The model has no field for a value; the forms hold none and the script empties the one field it reads.

var pfNow = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

type fakeProfiles struct {
	model ProfilesModel
	err   error
	calls int
}

func (f *fakeProfiles) Profiles(context.Context) (ProfilesModel, error) {
	f.calls++
	m := f.model
	m.Now = pfNow
	return m, f.err
}

func pfModel() ProfilesModel {
	day := 24 * time.Hour
	return ProfilesModel{Profiles: []ProfileRow{
		{Name: "default", Description: "the default", Version: 4, Model: "claude-opus-5-5", GitName: "Cirak Worker", GitEmail: "w@users.noreply.github.com", Secrets: []ProfileSecretRow{
			{Name: "github_token", Fingerprint: "0a1b2c3d", SetAt: pfNow.Add(-day), Expires: pfNow.Add(5 * day)},
			{Name: "claude_oauth_token", Fingerprint: "11223344", SetAt: pfNow.Add(-2 * day), Expires: pfNow.Add(25 * day)},
			{Name: "old_key", Fingerprint: "deadbeef", SetAt: pfNow.Add(-90 * day), Expires: pfNow.Add(-day)},
			{Name: "no_expiry", Fingerprint: "99887766", SetAt: pfNow},
			{Name: "far", Fingerprint: "55667788", SetAt: pfNow, Expires: pfNow.Add(200 * day)},
		}},
		{Name: "work", Description: "", Version: 1},
	}}
}

func pfGet(t *testing.T, src ProfilesSource, target string) *httptest.ResponseRecorder {
	t.Helper()
	h := NewHandlerOptions(NullSource{}, nil, Options{Profiles: src, Label: "box", CodeToStarter: true}) // as Open builds it for the gate's socket (the TCP listener draws no code: codetransport_test.go)
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set(operatorHeader, "nevzat")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestProfilesSourceMethodSetIsOneRead(t *testing.T) {
	typ := reflect.TypeOf((*ProfilesSource)(nil)).Elem()
	if typ.NumMethod() != 1 || typ.Method(0).Name != "Profiles" {
		t.Fatalf("method set: %d", typ.NumMethod())
	}
	for _, ty := range []reflect.Type{reflect.TypeOf(ProfilesModel{}), reflect.TypeOf(ProfileRow{}), reflect.TypeOf(ProfileSecretRow{})} {
		for i := 0; i < ty.NumField(); i++ {
			if n := strings.ToLower(ty.Field(i).Name); n == "value" || n == "secret" || n == "token" || n == "password" || n == "key" {
				t.Errorf("%s has a field %s in which a value could travel", ty.Name(), ty.Field(i).Name)
			}
		}
	}
}

func TestTheProfileListShowsNamesAndTheNextExpiryAndNoValue(t *testing.T) {
	rec := pfGet(t, &fakeProfiles{model: pfModel()}, "/profiles")
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, `<h1 id="h-main">Accounts for agents</h1>`) {
		t.Fatalf("%d %s", rec.Code, body)
	}
	for _, want := range []string{`<a class="sname" href="/profiles/default">default</a>`, `<a class="sname" href="/profiles/work">work</a>`, "the default", "version 4", "5 secrets", "expired 2026-12-20"} {
		if !strings.Contains(body, want) {
			t.Errorf("the list lacks %q", want)
		}
	}
	// task #1529: the list carries the create form (profiles_form_test.go), never a fingerprint or a secret field
	for _, bad := range []string{"0a1b2c3d", "type=\"password\""} {
		if strings.Contains(body, bad) {
			t.Errorf("the list holds %q", bad)
		}
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("cache-control %q", rec.Header().Get("Cache-Control"))
	}
}

func TestOneProfilePageShowsFingerprintsAndExpiryAndNeverAValue(t *testing.T) {
	rec := pfGet(t, &fakeProfiles{model: pfModel()}, "/profiles/default")
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("%d", rec.Code)
	}
	for _, want := range []string{
		`<h1 id="h-main">Profile <code>default</code></h1>`, "version 4", `value="the default"`, `value="claude-opus-5-5"`, `value="Cirak Worker"`,
		`<li class="prow" data-secret="github_token"><span class="prow-top"><code class="sname">github_token</code><span class="sval"><span class="chip chip--error">2026-12-26 (5 days)</span></span></span>`, "fingerprint <code>0a1b2c3d</code> · set 2026-12-20 12:00 UTC", `<span class="prow-act"><button class="btn btn--danger" type="button" data-delete="github_token" aria-label="Delete the secret github_token" hidden>Delete</button></span>`,
		`<span class="chip chip--warn">2027-01-15 (25 days)</span>`, `<span class="chip chip--error">expired 2026-12-20</span>`, "none entered", "2027-07-09",
		"write-only", "is never shown",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if n := strings.Count(body, "<textarea"); n != 1 || !strings.Contains(body, `<textarea id="pf-ocbody"`) {
		t.Errorf("%d textareas, want the one OpenCode field", n)
	}
	// nothing inline; the forms (task #1529, D94) are pinned in profiles_form_test.go, and the value field is never filled
	for _, bad := range []string{" style=", " onclick=", "javascript:", "http://", "https://", `type="password" autocomplete="new-password" maxlength="1024" required spellcheck="false" value=`} {
		if strings.Contains(body, bad) {
			t.Errorf("the page holds %q", bad)
		}
	}
}

// A blocked deployment says so on the page; an unknown word gets the fail-closed sentence.
func TestABlockedDeploymentSaysSoOnTheProfilePage(t *testing.T) {
	for word, sentence := range map[string]string{"same_user": "the same user as the Bridge", "owner_unknown": "could not be determined", "something_new": "could not be determined"} {
		m := pfModel()
		m.Blocked = word
		body := pfGet(t, &fakeProfiles{model: m}, "/profiles/default").Body.String()
		if !strings.Contains(body, "Changes from the console are off in this deployment") || !strings.Contains(body, sentence) {
			t.Errorf("%s: the reason is missing", word)
		}
	}
	if body := pfGet(t, &fakeProfiles{model: pfModel()}, "/profiles/default").Body.String(); strings.Contains(body, "Changes from the console are off in this deployment") {
		t.Error("an unblocked deployment says it is blocked")
	}
}

func TestAHostileDescriptionIsEscaped(t *testing.T) {
	m := pfModel()
	m.Profiles[0].Description = `"><script>alert(1)</script><img src=x onerror=alert(1)>`
	m.Profiles[0].GitName = `x" onfocus="alert(1)`
	for _, target := range []string{"/profiles", "/profiles/default"} {
		body := pfGet(t, &fakeProfiles{model: m}, target).Body.String()
		for _, bad := range []string{"<script>alert", "<img src", `" onfocus="`} {
			if strings.Contains(body, bad) {
				t.Errorf("%s holds %q", target, bad)
			}
		}
	}
}

func TestProfilePageStates(t *testing.T) {
	if rec := pfGet(t, nil, "/profiles"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "not enabled") || strings.Contains(rec.Body.String(), "<form") {
		t.Errorf("no source: %d", rec.Code)
	}
	if rec := pfGet(t, nil, "/profiles/default"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "not enabled") || strings.Contains(rec.Body.String(), "dashboard-profiles.js") {
		t.Errorf("no source, one profile: %d", rec.Code)
	}
	rec := pfGet(t, &fakeProfiles{err: errors.New("open /var/lib/cirak/ws/profiles/profiles.json: permission denied")}, "/profiles/default")
	if rec.Code != 503 || strings.Contains(rec.Body.String(), "/var/lib") || strings.Contains(rec.Body.String(), "permission") || strings.Contains(rec.Body.String(), "<form") {
		t.Errorf("an unreadable store: %d %s", rec.Code, rec.Body.String())
	}
	if rec := pfGet(t, &fakeProfiles{model: pfModel()}, "/profiles/nope"); rec.Code != 404 {
		t.Errorf("an unknown profile: %d", rec.Code)
	}
	for _, target := range []string{"/profiles/", "/profiles/Default", "/profiles/a.b", "/profiles/default/secrets/k", "/profiles/" + strings.Repeat("a", 33)} { // an escaped name is the gate's refusal (cleanPath), the handler sees it decoded
		if rec := pfGet(t, &fakeProfiles{model: pfModel()}, target); rec.Code != 404 {
			t.Errorf("%s: %d", target, rec.Code)
		}
	}
}

func TestTheProfilePagesRefuseEveryWriteMethod(t *testing.T) {
	src := &fakeProfiles{model: pfModel()}
	h := NewHandlerOptions(NullSource{}, nil, Options{Profiles: src})
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		for _, target := range []string{"/profiles", "/profiles/default", "/profiles/default/secrets/k", "/dashboard-profiles.js"} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(m, target, strings.NewReader(`{"action":"set","value":"v"}`)))
			if rec.Code != 405 && rec.Code != 404 {
				t.Errorf("%s %s: %d", m, target, rec.Code)
			}
		}
	}
	if src.calls != 0 {
		t.Errorf("a refused method read the store")
	}
}

// a fingerprint that is not 8 hex characters is never shown as it is (a damaged record or a source that put something else there)
func TestAMalformedFingerprintIsShownAsUnknown(t *testing.T) {
	m := pfModel()
	m.Profiles[0].Secrets[0].Fingerprint = "<b>CANARY-not-a-fingerprint</b>"
	body := pfGet(t, &fakeProfiles{model: m}, "/profiles/default").Body.String()
	if strings.Contains(body, "CANARY") || strings.Contains(body, "<b>") || !strings.Contains(body, "<code>unknown</code>") {
		t.Errorf("a malformed fingerprint was shown")
	}
}

// ADR-038 A2 HP4: the page shows the profile's canonical OpenCode body, read-only: references, never a value, and a hostile string in it is escaped.
func TestTheProfilePageShowsTheOpenCodeBodyReadOnlyAndEscaped(t *testing.T) {
	m := pfModel()
	m.Profiles[1].OpenCode = "{\n  \"agent\": {\n    \"a\": {\n      \"description\": \"</pre><script>alert(1)</script>\",\n      \"prompt\": \"x\"\n    }\n  }\n}\n"
	rec := pfGet(t, &fakeProfiles{model: m}, "/profiles/work")
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, `id="pf-opencode"`) || strings.Contains(body, "<script>alert") || !strings.Contains(body, "&lt;/pre&gt;&lt;script&gt;") {
		t.Fatalf("%d\n%s", rec.Code, body)
	}
	// the body is in the editor field, once, escaped, and nowhere else on the page (task #1545)
	if strings.Count(body, "&lt;/pre&gt;&lt;script&gt;") != 1 || !strings.Contains(body, `<textarea id="pf-ocbody"`) {
		t.Error("the body is not in the editor field exactly once")
	}
	// a profile with no body has an empty field
	rec = pfGet(t, &fakeProfiles{model: m}, "/profiles/default")
	if !strings.Contains(rec.Body.String(), `class="input"></textarea>`) {
		t.Errorf("%s", rec.Body.String())
	}
	// the list page carries no body
	if list := pfGet(t, &fakeProfiles{model: m}, "/profiles").Body.String(); strings.Contains(list, "alert(1)") {
		t.Error("the list shows a body")
	}
}

func TestAnOversizeOpenCodeBodyIsCutBeforeItIsPrinted(t *testing.T) {
	m := pfModel()
	m.Profiles[1].OpenCode = strings.Repeat("a", 100<<10)
	rec := pfGet(t, &fakeProfiles{model: m}, "/profiles/work")
	if rec.Code != 200 || rec.Body.Len() > 80<<10 {
		t.Errorf("%d, %d bytes", rec.Code, rec.Body.Len())
	}
}

// review #1521 P3-2: the cut of a long string never splits a character.
func TestCapTextCutsOnACharacterBoundary(t *testing.T) {
	s := strings.Repeat("a", 9) + "\u00e9\u00e9" // 9 + 2*2 bytes
	for max := 0; max <= len(s); max++ {
		if got := capText(s, max); !utf8.ValidString(got) || len(got) > max {
			t.Errorf("max %d: %q", max, got)
		}
	}
	if got := capText(s, 10); got != strings.Repeat("a", 9) {
		t.Errorf("%q", got)
	}
}

// review #1521 P3-3 and #1520 P2-4: the card says that a body reaches new workspaces only and names the reserved secrets.
func TestTheOpenCodeCardSaysWhenABodyTakesEffectAndWhichSecretsAreReserved(t *testing.T) {
	body := pfGet(t, &fakeProfiles{model: pfModel()}, "/profiles/work").Body.String()
	if !strings.Contains(body, "reaches only a new workspace") || !strings.Contains(body, "claude_oauth_token") || !strings.Contains(body, "claude_credentials") {
		t.Error("the card text")
	}
}

// SECRETS-KEY (task #1592, D98): the page says whether workspace.profile_secrets is open, on the list and on a profile.
func TestTheProfilePagesSayWhetherTheSecretsGateIsOpen(t *testing.T) {
	for _, tc := range []struct{ word, want, never string }{
		{"closed", "workspace.profile_secrets is 0", "is 1"},
		{"open", "workspace.profile_secrets is 1", "is 0"},
		{"", "", "workspace.profile_secrets"},
	} {
		m := pfModel()
		m.SecretsGate = tc.word
		for _, target := range []string{"/profiles", "/profiles/work"} {
			body := pfGet(t, &fakeProfiles{model: m}, target).Body.String()
			if tc.want != "" && (!strings.Contains(body, tc.want) || !strings.Contains(body, `id="pf-gate"`)) {
				t.Errorf("%q %s: the gate is not said", tc.word, target)
			}
			if strings.Contains(body, tc.never) {
				t.Errorf("%q %s: says %q", tc.word, target, tc.never)
			}
		}
	}
}
