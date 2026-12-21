package dashboard

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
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
	h := NewHandlerOptions(NullSource{}, nil, Options{Profiles: src, Label: "box"})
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

func TestTheProfileListShowsNamesAndTheNextExpiryAndNoForm(t *testing.T) {
	rec := pfGet(t, &fakeProfiles{model: pfModel()}, "/profiles")
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, `<h1 id="h-main">Harness profiles</h1>`) {
		t.Fatalf("%d %s", rec.Code, body)
	}
	for _, want := range []string{`<a href="/profiles/default">default</a>`, `<a href="/profiles/work">work</a>`, "the default", "<td>4</td><td>5</td>", "expired 2026-12-20"} {
		if !strings.Contains(body, want) {
			t.Errorf("the list lacks %q", want)
		}
	}
	for _, bad := range []string{"<form", "<input", "dashboard-profiles.js", "0a1b2c3d"} {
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
		`<h1 id="h-main">Profile <code>default</code></h1>`, "version 4", `data-version="4"`, `value="claude-opus-5-5"`, `value="Cirak Worker"`,
		`<tr data-secret="github_token"><td><code>github_token</code></td><td><code>0a1b2c3d</code></td><td>2026-12-20 12:00 UTC</td><td><span class="chip chip--error">2026-12-26 (5 days)</span></td>`,
		`<span class="chip chip--warn">2027-01-15 (25 days)</span>`, `<span class="chip chip--error">expired 2026-12-20</span>`, "<td>none entered</td>", "<td>2027-07-09</td>",
		`type="password"`, `autocomplete="new-password"`, `maxlength="1024"`, `id="pf-set"`, `id="pf-replace"`, `class="btn pf-del"`, `<script src="/dashboard-profiles.js"></script>`,
		"write-only", "never shown again",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// no input of the page is pre-filled with a secret: the password field and the name field carry no value attribute
	for _, id := range []string{"pf-svalue", "pf-sname", "pf-sexpires"} {
		m := regexp.MustCompile(`<input[^>]*id="` + id + `"[^>]*>`).FindString(body)
		if m == "" || strings.Contains(m, " value=") {
			t.Errorf("input %s: %q", id, m)
		}
	}
	// nothing inline: no script body, no style attribute, no event handler, no external URL
	for _, bad := range []string{"<script>", " style=", " onclick=", " onsubmit=", "javascript:", "http://", "https://"} {
		if strings.Contains(body, bad) {
			t.Errorf("the page holds %q", bad)
		}
	}
	if strings.Contains(body, `disabled`) {
		t.Errorf("a writable page has a disabled control")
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

func TestABlockedDeploymentShowsTheFormsDisabledWithTheReason(t *testing.T) {
	for word, sentence := range map[string]string{"same_user": "the same user as the Bridge", "owner_unknown": "could not be determined", "something_new": "could not be determined"} {
		m := pfModel()
		m.Blocked = word
		body := pfGet(t, &fakeProfiles{model: m}, "/profiles/default").Body.String()
		if !strings.Contains(body, `id="pf-blocked"`) || !strings.Contains(body, sentence) {
			t.Errorf("%s: the reason is missing", word)
		}
		// every control is disabled: the fields, the secret form and every delete button
		for _, id := range []string{"pf-description", "pf-model", "pf-git-name", "pf-git-email", "pf-save", "pf-sname", "pf-svalue", "pf-sexpires", "pf-set", "pf-replace"} {
			if m := regexp.MustCompile(`<(input|button)[^>]*id="` + id + `"[^>]*>`).FindString(body); !strings.Contains(m, " disabled") {
				t.Errorf("%s: %s is not disabled: %q", word, id, m)
			}
		}
		for _, b := range regexp.MustCompile(`<button class="btn pf-del"[^>]*>`).FindAllString(body, -1) {
			if !strings.Contains(b, " disabled") {
				t.Errorf("%s: a delete button is enabled: %s", word, b)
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

func TestTheProfileScriptIsOneGuardedPostPerFormAndEmptiesTheValue(t *testing.T) {
	b, err := os.ReadFile("assets/" + scriptProfiles)
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	for _, bad := range []string{"'PUT'", "'PATCH'", "'DELETE'", "innerHTML", "document.write", "eval(", "localStorage", "sessionStorage", "http:", "https:", "location.href", "location.assign", "window.open",
		"sendBeacon", "WebSocket", "EventSource", "XMLHttpRequest", "importScripts", "console.", "document.cookie", "indexedDB", "setInterval"} {
		if strings.Contains(js, bad) {
			t.Errorf("the script contains %q", bad)
		}
	}
	if m := regexp.MustCompile(`method:\s*'(\w+)'`).FindAllStringSubmatch(js, -1); len(m) != 1 || m[0][1] != "POST" {
		t.Errorf("methods: %v", m)
	}
	if n := strings.Count(js, "fetch("); n != 1 {
		t.Errorf("%d fetch calls, want the one in post()", n)
	}
	for _, want := range []string{"'X-Cirak-Console-Action': '1'", "credentials: 'same-origin'", "redirect: 'error'", "'Content-Type': 'application/json'"} {
		if !strings.Contains(js, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	// the value is read once, the field emptied BEFORE the request is sent, and it is never put in a URL, an attribute or the page text
	i, j := strings.Index(js, "var body = { action: action, value: valueEl.value }"), strings.Index(js, "valueEl.value = ''")
	k := strings.Index(js, "post('/profiles/' + profile + '/secrets/' + name, body")
	if i < 0 || j < i || k < j {
		t.Errorf("order: read %d, empty %d, post %d", i, j, k)
	}
	if strings.Count(js, "valueEl.value") != 2 {
		t.Errorf("the value field is touched %d times, want 2 (read, empty)", strings.Count(js, "valueEl.value"))
	}
	for _, bad := range []string{"setAttribute('data-value", "textContent = body", "textContent = valueEl", "location.search", "location.hash", "history."} {
		if strings.Contains(js, bad) {
			t.Errorf("the script contains %q", bad)
		}
	}
	// every name that reaches a URL is checked against its closed pattern first
	for _, want := range []string{`/^[a-z0-9-]{1,32}$/.test(profile)`, `/^[a-z0-9_]{1,32}$/.test(name)`} {
		if strings.Count(js, want) < 1 {
			t.Errorf("the script lacks the check %q", want)
		}
	}
	// no other page loads it
	for target, body := range goldenPages(t) {
		if strings.Contains(body, scriptProfiles) {
			t.Errorf("%s loads the profile script", target)
		}
	}
	if len(b) > 6<<10 {
		t.Errorf("the script is %d bytes", len(b))
	}
}

func TestAllNamesOfTheProfilePageAreEscapedInTheirAttributes(t *testing.T) {
	m := pfModel()
	m.Profiles[0].Secrets[0].Name = `a"b`
	body := pfGet(t, &fakeProfiles{model: m}, "/profiles/default").Body.String()
	if strings.Contains(body, `data-secret="a"b"`) {
		t.Errorf("an attribute broke out")
	}
	_ = fmt.Sprint
}

// The named exception to the 32 KiB sum (DESIGN-QUESTION 1 of task #1472) is exactly one script, and it keeps the cap of one script.
func TestTheSumCapExceptionIsTheProfileScriptAloneAndKeepsItsOwnCap(t *testing.T) {
	if len(sumCapException) != 1 || sumCapException[scriptProfiles] == "" {
		t.Fatalf("exceptions: %v", sumCapException)
	}
	for name, c := range map[string]struct {
		sizes map[string]int
		fails int
	}{
		"the profile script at its cap beside a full sum": {map[string]int{"dashboard.js": 16384, "dashboard-list.js": 16384, scriptProfiles: 16384}, 0},
		"the profile script over its cap":                 {map[string]int{"dashboard.js": 100, scriptProfiles: 16385}, 1},
		"another script is still counted":                 {map[string]int{"dashboard.js": 16384, "dashboard-list.js": 16384, scriptTranscript: 1}, 1},
		"the extension script is still counted":           {map[string]int{"dashboard.js": 16384, "dashboard-list.js": 16384, scriptExtensions: 1}, 1},
	} {
		if got := scriptCapFailures(c.sizes); len(got) != c.fails {
			t.Errorf("%s: %v", name, got)
		}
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
