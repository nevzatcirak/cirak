package dashboard

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// ADR-038 A4 CN6 (D100, D107): the OpenCode provider rows and Add a provider. The rows read the body's references and the secrets' metadata; no value is in the model.

const provBody = `{"provider":{"anthropic":{"name":"Anthropic","options":{"apiKey":{"secret":"anthropic_key"}}},"openai":{"options":{"apiKey":{"secret":"openai_key"}}},` +
	`"local":{"options":{"baseURL":"http://127.0.0.1:11434/v1"}},"login":{"options":{"apiKey":{"secret":"claude_oauth_token"}}},"zed":{"options":{"apiKey":{"secret":"zed_key"}}}}}`

func provModel(body string, secrets ...ProfileSecretRow) ProfilesModel {
	m := pfModel()
	m.Profiles = []ProfileRow{{Name: "default", Version: 4, OpenCode: body, Secrets: secrets}}
	return m
}

func provCard(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `id="pf-providers"`)
	if i < 0 {
		t.Fatalf("no provider card in %s", body)
	}
	rest := body[i:]
	if j := strings.Index(rest, "</div>\n<div class=\"card\">"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func provRowOf(t *testing.T, card, id string) string {
	t.Helper()
	i := strings.Index(card, `data-provider="`+id+`"`)
	if i < 0 {
		t.Fatalf("no row for %s in %s", id, card)
	}
	rest := card[i:]
	if j := strings.Index(rest[1:], `data-provider="`); j >= 0 {
		rest = rest[:j+1]
	}
	return rest
}

func TestOneRowPerProviderOfTheBodyWithTheStateOfItsKey(t *testing.T) {
	day := 24 * time.Hour
	m := provModel(provBody,
		ProfileSecretRow{Name: "anthropic_key", Fingerprint: "0a1b2c3d", SetAt: pfNow.Add(-day), Expires: pfNow.Add(5 * day)},
		ProfileSecretRow{Name: "claude_oauth_token", Fingerprint: "11223344", SetAt: pfNow})
	card := provCard(t, pfGet(t, &fakeProfiles{model: m}, "/profiles/default").Body.String())
	ids := regexp.MustCompile(`data-provider="([^"]+)"`).FindAllStringSubmatch(card, -1)
	var got []string
	for _, x := range ids {
		got = append(got, x[1])
	}
	if strings.Join(got, " ") != "anthropic local login openai zed" {
		t.Fatalf("rows %v, want the five providers of the body, by id", got)
	}
	for id, want := range map[string]string{"anthropic": "key set", "openai": "key missing", "local": "no key", "login": "refused", "zed": "key missing"} {
		row := provRowOf(t, card, id)
		if !strings.Contains(row, ">"+want+"</span>") {
			t.Errorf("%s: want state %q in %s", id, want, row)
		}
	}
	if row := provRowOf(t, card, "anthropic"); !strings.Contains(row, "<strong>Anthropic</strong>") || !strings.Contains(row, "<code>anthropic_key</code>") || !strings.Contains(row, "chip--error") || !strings.Contains(row, "2026-12-26 (5 days)") {
		t.Errorf("the set key's row lacks its label, its secret, its expiry and the expiry's colour: %s", row)
	}
	if row := provRowOf(t, card, "openai"); !strings.Contains(row, "chip--warn") || !strings.Contains(row, `data-setkey="openai_key"`) {
		t.Errorf("a missing key is in the warning colour with Set the key: %s", row)
	}
	// Set the key only where the key is missing: not for a set key, no key, or a refused reference
	if n := strings.Count(card, "data-setkey="); n != 2 {
		t.Errorf("%d Set the key buttons, want 2 (openai and zed)", n)
	}
	for _, id := range []string{"anthropic", "local", "login"} {
		if strings.Contains(provRowOf(t, card, id), "data-setkey") {
			t.Errorf("%s has a Set the key button", id)
		}
	}
	if row := provRowOf(t, card, "login"); !strings.Contains(row, "harness login") || !strings.Contains(row, "chip--error") {
		t.Errorf("a reference to a login secret is refused in words: %s", row)
	}
}

// Nothing of the card carries a value: a literal under apiKey (which the store would have refused) is not shown, and a secret's value is not in the model at all.
func TestTheProviderRowsNeverShowAKey(t *testing.T) {
	canary := "sk-CANARYCANARYCANARY"
	body := `{"provider":{"x":{"options":{"apiKey":"` + canary + `"}},"y":{"name":"` + "Y" + `","options":{"apiKey":{"secret":"y_key"}}}}}`
	m := provModel(body, ProfileSecretRow{Name: "y_key", Fingerprint: "0a1b2c3d", SetAt: pfNow})
	card := provCard(t, pfGet(t, &fakeProfiles{model: m}, "/profiles/default").Body.String())
	if strings.Contains(card, canary) {
		t.Errorf("a literal key of the body is in the provider card: %s", card)
	}
	if row := provRowOf(t, card, "x"); !strings.Contains(row, ">no key</span>") {
		t.Errorf("a provider whose key is not a reference reads as no key: %s", row)
	}
	if regexp.MustCompile(`<input[^>]*\svalue=`).MatchString(card) {
		t.Errorf("a field of the card is filled: %s", card)
	}
}

func TestTheFixedTextTheVendorsTableAndTheAddFormAreOnThePage(t *testing.T) {
	body := pfGet(t, &fakeProfiles{model: provModel(provBody)}, "/profiles/default").Body.String()
	card := provCard(t, body)
	for _, want := range []string{
		"The key is stored here, written once and never shown again. OpenCode reads it from a file the Bridge makes for each new workspace; keys you change reach new workspaces and, after a restart, running ones.",
		`<form id="pf-addprov"`, `type="password" autocomplete="new-password"`, `id="pf-apexp" name="expires" type="date"`, `<option value="custom">A custom provider</option>`,
	} {
		if !strings.Contains(card, want) {
			t.Errorf("the card lacks %q", want)
		}
	}
	for _, v := range providerVendors {
		if !strings.Contains(card, `<option value="`+v.ID+`">`+v.Label+`</option>`) || !strings.Contains(card, "<code>"+v.KeyPage+"</code>") {
			t.Errorf("the closed list or the table lacks %s", v.ID)
		}
		if strings.Contains(v.KeyPage, "://") {
			t.Errorf("%s: a vendor page is text without a scheme (the page carries no external address)", v.ID)
		}
	}
	if len(providerVendors) != 4 {
		t.Errorf("the closed list is anthropic, openai, openrouter, google and a custom one: %d vendors", len(providerVendors))
	}
	if !strings.Contains(card, `id="pf-addprov" data-profile="default"`) || !strings.Contains(card, " hidden>") {
		t.Errorf("the form is hidden until its script shows it (no dead form without it)")
	}
	if strings.Count(body, `role="status"`) != 1 {
		t.Errorf("the page has %d status regions, want its one", strings.Count(body, `role="status"`))
	}
}

func TestTheProviderRowsAreBoundedAndTheBodyThatCannotBeReadSaysSo(t *testing.T) {
	var ps []string
	for i := 0; i < maxProviderRows+3; i++ {
		ps = append(ps, fmt.Sprintf(`"p%02d":{}`, i))
	}
	card := provCard(t, pfGet(t, &fakeProfiles{model: provModel(`{"provider":{` + strings.Join(ps, ",") + `}}`)}, "/profiles/default").Body.String())
	if n := strings.Count(card, `data-provider="`); n != 16 {
		t.Errorf("%d rows, want exactly 16", n)
	}
	if !strings.Contains(card, "and 3 more providers") {
		t.Errorf("the rows left out are counted: %s", card)
	}
	card = provCard(t, pfGet(t, &fakeProfiles{model: provModel(`{not json`)}, "/profiles/default").Body.String())
	if !strings.Contains(card, "could not be read just now") || strings.Contains(card, `data-provider=`) {
		t.Errorf("an unreadable body: %s", card)
	}
	card = provCard(t, pfGet(t, &fakeProfiles{model: provModel(``)}, "/profiles/default").Body.String())
	if !strings.Contains(card, "names no provider") {
		t.Errorf("no body: %s", card)
	}
}

// A deployment the Bridge refuses (same user, owner unknown): the rows are shown, there is no form and no button and the script is not loaded (D91).
func TestABlockedDeploymentDrawsNoProviderControlAndLoadsNoScript(t *testing.T) {
	m := provModel(provBody)
	m.Blocked = "same_user"
	body := pfGet(t, &fakeProfiles{model: m}, "/profiles/default").Body.String()
	card := provCard(t, body)
	for _, bad := range []string{"<form", "<button", "<input", "<select", "data-setkey"} {
		if strings.Contains(card, bad) {
			t.Errorf("a blocked deployment draws %q in the provider card", bad)
		}
	}
	if strings.Contains(body, scriptConnections) || strings.Contains(body, scriptProfiles) {
		t.Errorf("a blocked deployment loads a script: %v", scriptSrcs(body))
	}
}

// Only the page of one profile loads the script, after the forms' script; the list and every other page do not.
func TestOnlyTheProfilePageLoadsTheConnectionsScript(t *testing.T) {
	one := scriptSrcs(pfGet(t, &fakeProfiles{model: provModel(provBody)}, "/profiles/default").Body.String())
	if strings.Join(one, " ") != "/theme.js /dashboard.js /dashboard-ask.js /dashboard-profiles.js /dashboard-connections.js" {
		t.Errorf("the profile page loads %v", one)
	}
	list := scriptSrcs(pfGet(t, &fakeProfiles{model: provModel(provBody)}, "/profiles").Body.String())
	if strings.Join(list, " ") != "/theme.js /dashboard.js /dashboard-ask.js /dashboard-profiles.js" {
		t.Errorf("the list loads %v", list)
	}
	for target, body := range goldenPages(t) {
		if strings.Contains(body, scriptConnections) {
			t.Errorf("%s loads the connections script", target)
		}
	}
}

// D107: its own cap, outside the D94 sum, pinned at both edges; the real file is inside it.
func TestTheConnectionsScriptHasACapOfItsOwnOutsideTheD94Sum(t *testing.T) {
	full := map[string]int{"dashboard.js": 16384, "dashboard-list.js": 16384, "dashboard-detail.js": 8192}
	with := func(n int) map[string]int {
		m := map[string]int{scriptConnections: n}
		for k, v := range full {
			m[k] = v
		}
		return m
	}
	if got := scriptCapFailures(with(4096)); len(got) != 0 {
		t.Errorf("4 096 bytes beside a full D94 sum: %v", got)
	}
	if got := scriptCapFailures(with(4097)); len(got) != 1 {
		t.Errorf("4 097 bytes: %v", got)
	}
	raw, err := os.ReadFile("assets/" + scriptConnections)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > scriptCap(scriptConnections) {
		t.Errorf("%d bytes, over the 4 KiB cap", len(raw))
	}
	if scriptCap(scriptConnections) != 4096 {
		t.Errorf("the cap is %d, D107 says 4 KiB", scriptCap(scriptConnections))
	}
}

// The provider card fits a phone: the new rules have no fixed width and let long text wrap.
func TestTheProviderCardFitsAPhone(t *testing.T) {
	css := cssFile(t)
	for _, sel := range []string{`\.conn-keys\s*\{[^}]*\}`, `#pf-providers \.pform\s*\{[^}]*\}`} {
		rule := regexp.MustCompile(sel).FindString(css)
		if rule == "" {
			t.Fatalf("no rule %s", sel)
		}
		if regexp.MustCompile(`[^-]width:\s*\d+px`).MatchString(rule) {
			t.Errorf("a fixed width in %q", rule)
		}
	}
	if r := regexp.MustCompile(`\.conn-keys\s*\{[^}]*\}`).FindString(css); !strings.Contains(r, "overflow-wrap: anywhere") || !strings.Contains(r, "min-width: 0") {
		t.Errorf("the address list can widen the page: %q", r)
	}
}

// D107 is recorded in the ADR with its numbers.
func TestD107IsRecordedInTheADR(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A4-connect-accounts-from-the-console.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"D107", "dashboard-connections.js", "4 KiB", "outside the D94 sum"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the ADR lacks %q", want)
		}
	}
}
