package dashboard

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

// ADR-038 A4 CN1 (D100): the Connections card of the profile page and the expiry banners. The card reads state only: names, fingerprints are not even shown, the set-at and
// the expiry, and one closed word per account that says why its Connect is not available. No button, form or link of a connect is drawn while no handler exists.

func connModel(w ConnectWords) ProfilesModel {
	m := pfModel()
	m.Connect = w
	return m
}

func connCard(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `id="pf-connect"`)
	if i < 0 {
		t.Fatalf("no Connections card in %s", body)
	}
	rest := body[i:]
	if j := strings.Index(rest, "</div>\n<div class=\"card\">"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func connRowOf(t *testing.T, card, account string) string {
	t.Helper()
	i := strings.Index(card, `data-account="`+account+`"`)
	if i < 0 {
		t.Fatalf("no row for %s in %s", account, card)
	}
	rest := card[i:]
	if j := strings.Index(rest[1:], `data-account="`); j >= 0 {
		rest = rest[:j+1]
	}
	return rest
}

// The state words are a closed set and each is decided by the secret's presence and its expiry alone (A2 2.4: 30, 7 and 0 days).
func TestTheConnectionStateIsDecidedByPresenceAndExpiryAlone(t *testing.T) {
	day := 24 * time.Hour
	now := pfNow
	for name, tc := range map[string]struct {
		present bool
		exp     time.Time
		want    string
	}{
		"absent":                     {false, time.Time{}, "not connected"},
		"absent with a stale expiry": {false, now.Add(-day), "not connected"},
		"no expiry known":            {true, time.Time{}, "connected"},
		"far":                        {true, now.Add(200 * day), "connected"},
		"31 days":                    {true, now.Add(31*day + time.Hour), "connected"},
		"30 days":                    {true, now.Add(30 * day), "expiring"},
		"29 days":                    {true, now.Add(29 * day), "expiring"},
		"7 days":                     {true, now.Add(7 * day), "expiring"},
		"1 hour":                     {true, now.Add(time.Hour), "expiring"},
		"this very instant":          {true, now, "expired"},
		"yesterday":                  {true, now.Add(-day), "expired"},
	} {
		if got := connState(now, tc.present, tc.exp); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// One row per account, in the order the card shows them, each with its state; a row that is not connected and cannot be connected says `unavailable` with the reason.
func TestTheCardHasOneRowPerAccountWithItsState(t *testing.T) {
	body := pfGet(t, &fakeProfiles{model: connModel(ConnectWords{Claude: "not_built", ClaudeLogin: "no_helper_runtime", GitHub: "not_built"})}, "/profiles/default").Body.String()
	card := connCard(t, body)
	order := []string{"claude", "claude_login", "github"}
	last := -1
	for _, a := range order {
		i := strings.Index(card, `data-account="`+a+`"`)
		if i < 0 || i < last {
			t.Fatalf("row %s missing or out of order", a)
		}
		last = i
	}
	if r := connRowOf(t, card, "claude"); !strings.Contains(r, ">expiring<") {
		t.Errorf("Claude holds a token that expires in 25 days: %s", r)
	}
	if r := connRowOf(t, card, "github"); !strings.Contains(r, ">expiring<") {
		t.Errorf("GitHub holds a token that expires in 5 days: %s", r)
	}
	r := connRowOf(t, card, "claude_login")
	if !strings.Contains(r, ">unavailable<") || strings.Contains(r, "not connected") {
		t.Errorf("Claude login holds nothing and cannot be connected: %s", r)
	}
}

// Every closed word has its sentence, an unknown word is the owner gate's (fail closed), an empty one is not_built, and no row draws a button, a form or a link of a connect.
func TestEveryWordHasASentenceAndNoRowDrawsAConnectControl(t *testing.T) {
	sentences := map[string]string{
		"socket_off":        "the profiles socket is not set",
		"same_user":         "runs as the same user as the Bridge",
		"owner_unknown":     "could not be determined",
		"no_helper_runtime": "no throwaway container runtime",
		"no_client_id":      "client id is not set on this Bridge",
		"not_built":         "not available in this version",
	}
	for word, want := range sentences {
		card := connCard(t, pfGet(t, &fakeProfiles{model: connModel(ConnectWords{Claude: word, ClaudeLogin: word, GitHub: word})}, "/profiles/work").Body.String())
		for _, a := range []string{"claude", "claude_login", "github"} {
			if r := connRowOf(t, card, a); !strings.Contains(r, ">unavailable<") || !strings.Contains(r, want) {
				t.Errorf("%s/%s: no state unavailable or lacks %q: %s", word, a, want, r)
			}
		}
		for _, bad := range []string{"<button", "<form", "<input", "/connect", "data-connect", "hidden"} {
			if strings.Contains(card, bad) {
				t.Errorf("%s: the card draws %q", word, bad)
			}
		}
	}
	for _, odd := range []string{"", "workers_same_user", "connect_busy", "<b>x</b>"} {
		card := connCard(t, pfGet(t, &fakeProfiles{model: connModel(ConnectWords{Claude: odd, ClaudeLogin: odd, GitHub: odd})}, "/profiles/work").Body.String())
		want := sentences["owner_unknown"]
		if odd == "" {
			want = sentences["not_built"] // an empty word is the fail-closed one
		}
		if r := connRowOf(t, card, "github"); !strings.Contains(r, want) || strings.Contains(r, "<b>x") || strings.Contains(r, "<button") {
			t.Errorf("word %q: %s", odd, r)
		}
	}
	// "enabled" is the Bridge's word that a Connect may be made; only GitHub has a handler, so a Claude account that is told "enabled" is still not built and draws nothing
	card := connCard(t, pfGet(t, &fakeProfiles{model: connModel(ConnectWords{Claude: "enabled", ClaudeLogin: "enabled", GitHub: "socket_off"})}, "/profiles/work").Body.String())
	for _, a := range []string{"claude", "claude_login"} {
		if r := connRowOf(t, card, a); !strings.Contains(r, sentences["not_built"]) || strings.Contains(r, "<button") {
			t.Errorf("%s told enabled: %s", a, r)
		}
	}
}

// The card is above the Secrets card, says plainly what each account is for, and uses no name of a slice or a decision (the page speaks to a person).
func TestTheCardSitsAboveTheSecretsAndSpeaksToAPerson(t *testing.T) {
	body := pfGet(t, &fakeProfiles{model: connModel(ConnectWords{Claude: "not_built", ClaudeLogin: "not_built", GitHub: "not_built"})}, "/profiles/default").Body.String()
	if i, j := strings.Index(body, `id="pf-connect"`), strings.Index(body, "<h2>Secrets</h2>"); i < 0 || j < 0 || i > j {
		t.Errorf("the card is not above the secrets: %d %d", i, j)
	}
	text := regexp.MustCompile(`<[^>]*>`).ReplaceAllString(connCard(t, body), " ")
	for _, want := range []string{"Claude", "GitHub", "Paste a token", "set by you"} {
		if !strings.Contains(text, want) {
			t.Errorf("the card lacks %q", want)
		}
	}
	for _, bad := range []string{"CN1", "CN3", "CN5", "slice", "ADR-", "D9", "D100", "HP", "workersUIDGate"} {
		if strings.Contains(text, bad) {
			t.Errorf("the card says %q", bad)
		}
	}
}

// The banners at 30, 7 and 0 days, on the profile page and on the list (A4 section 6): a secret out to 30 days is a warning, within 7 days or past its date an error.
func TestTheExpiryBannersAre30And7And0DaysOnThePageAndTheList(t *testing.T) {
	day := 24 * time.Hour
	m := ProfilesModel{Profiles: []ProfileRow{{Name: "p1", Version: 1, Secrets: []ProfileSecretRow{
		{Name: "k30", Fingerprint: "00000001", SetAt: pfNow, Expires: pfNow.Add(29*day + time.Hour)},
		{Name: "k7", Fingerprint: "00000002", SetAt: pfNow, Expires: pfNow.Add(6*day + time.Hour)},
		{Name: "k0", Fingerprint: "00000003", SetAt: pfNow, Expires: pfNow.Add(-day)},
		{Name: "k90", Fingerprint: "00000004", SetAt: pfNow, Expires: pfNow.Add(90 * day)},
		{Name: "knone", Fingerprint: "00000005", SetAt: pfNow},
	}}, {Name: "p2", Version: 1, Secrets: []ProfileSecretRow{{Name: "fine", Fingerprint: "00000006", SetAt: pfNow, Expires: pfNow.Add(90 * day)}}}}}
	for _, target := range []string{"/profiles/p1", "/profiles"} {
		body := pfGet(t, &fakeProfiles{model: m}, target).Body.String()
		i := strings.Index(body, `id="pf-expiry"`)
		if i < 0 {
			t.Fatalf("%s: no banner", target)
		}
		b := body[i:]
		b = b[:strings.Index(b, "</div>")]
		for name, cls := range map[string]string{"k30": "chip--warn", "k7": "chip--error", "k0": "chip--error"} {
			line := regexp.MustCompile(`(?m)^<li>[^\n]*<code>` + name + `</code>[^\n]*</li>$`).FindString(b)
			if line == "" || !strings.Contains(line, cls) {
				t.Errorf("%s: the banner line of %s lacks %s: %q", target, name, cls, line)
			}
		}
		if i0, i7, i30 := strings.Index(b, "<code>k0</code>"), strings.Index(b, "<code>k7</code>"), strings.Index(b, "<code>k30</code>"); !(i0 < i7 && i7 < i30) {
			t.Errorf("%s: the banner is not the soonest first: %d %d %d", target, i0, i7, i30)
		}
		for _, no := range []string{"k90", "knone", "fine"} {
			if strings.Contains(b, "<code>"+no+"</code>") {
				t.Errorf("%s: the banner names %s, which does not expire within 30 days", target, no)
			}
		}
		if target == "/profiles" && !strings.Contains(b, "p1") {
			t.Errorf("the list banner does not name the profile: %s", b)
		}
	}
	// no secret near its date: no banner at all
	if body := pfGet(t, &fakeProfiles{model: ProfilesModel{Profiles: []ProfileRow{{Name: "q", Version: 1}}}}, "/profiles/q").Body.String(); strings.Contains(body, `id="pf-expiry"`) {
		t.Error("a banner with nothing to say")
	}
}

// The banner and the card are bounded: many secrets near their date do not make the page without end.
func TestTheBannerIsBounded(t *testing.T) {
	var secs []ProfileSecretRow
	for i := 0; i < maxProfileSecret; i++ {
		secs = append(secs, ProfileSecretRow{Name: "s" + strings.Repeat("a", i%5) + string(rune('a'+i%26)), Fingerprint: "00000001", SetAt: pfNow, Expires: pfNow.Add(time.Hour)})
	}
	body := pfGet(t, &fakeProfiles{model: ProfilesModel{Profiles: []ProfileRow{{Name: "big", Version: 1, Secrets: secs}}}}, "/profiles/big").Body.String()
	i := strings.Index(body, `id="pf-expiry"`)
	b := body[i:]
	b = b[:strings.Index(b, "</div>")]
	if n := strings.Count(b, "<li"); n > maxBannerLines {
		t.Errorf("%d banner lines, bound %d", n, maxBannerLines)
	}
	if !strings.Contains(b, "more") {
		t.Errorf("the banner does not say that there are more: %s", b)
	}
}

// The rows do not widen the page: no fixed pixel width, and text that cannot shrink wraps (390 and 320 px; scripts/ui/phone-check.js loads this page in a real browser).
func TestTheCardFitsAPhone(t *testing.T) {
	css := cssFile(t)
	rule := regexp.MustCompile(`\.conn\s*\{[^}]*\}`).FindString(css)
	if rule == "" {
		t.Fatal("no .conn rule")
	}
	if regexp.MustCompile(`[^-]width:\s*\d+px`).MatchString(rule) || !strings.Contains(rule, "min-width: 0") || !strings.Contains(rule, "overflow-wrap: anywhere") {
		t.Errorf("the row can widen the page: %q", rule)
	}
}
