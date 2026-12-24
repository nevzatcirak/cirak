package dashboard

import (
	"regexp"
	"strings"
	"testing"
)

// ADR-038 A4 CN5 (D100 item 2): the GitHub row of the Connections card. A Connect button exists only when the Bridge says "enabled" and the page loads its script (else it would be
// dead); while a flow runs the row shows the code and the configured link and a Cancel; the label "all my repositories" and the line "least privilege: no" are always there.

const ghLink = "https://github.com/login/device"

func ghModel(word string, flow ConnectFlow) ProfilesModel {
	m := connModel(ConnectWords{Claude: "not_built", ClaudeLogin: "not_built", GitHub: word})
	m.GitHub = flow
	return m
}

func ghRow(t *testing.T, m ProfilesModel, profile string) (row, page string) {
	t.Helper()
	page = pfGet(t, &fakeProfiles{model: m}, "/profiles/"+profile).Body.String()
	return connRowOf(t, connCard(t, page), "github"), page
}

func TestTheGitHubConnectButtonExistsOnlyWhenEnabledAndTheScriptLoads(t *testing.T) {
	row, page := ghRow(t, ghModel("enabled", ConnectFlow{}), "work")
	if !strings.Contains(row, `<button type="button" class="btn" id="pf-gh-go" hidden>Connect GitHub (all my repositories)</button>`) {
		t.Errorf("no Connect button: %s", row)
	}
	if strings.Contains(row, "pf-gh-cancel") || strings.Contains(row, "<form") || strings.Contains(row, "<input") || !strings.Contains(page, `src="/dashboard-profiles.js"`) {
		t.Errorf("a control that is not the one button, or no script: %s", row)
	}
	// a blocked deployment loads no script, so the button is not drawn (a dead button)
	m := ghModel("enabled", ConnectFlow{})
	m.Blocked = "same_user"
	if row, _ := ghRow(t, m, "work"); strings.Contains(row, "<button") {
		t.Errorf("a button on a page without its script: %s", row)
	}
	for _, w := range []string{"socket_off", "same_user", "owner_unknown", "no_client_id", "not_built", ""} {
		if row, _ := ghRow(t, ghModel(w, ConnectFlow{}), "work"); strings.Contains(row, "<button") {
			t.Errorf("word %q draws a button: %s", w, row)
		}
	}
}

func TestTheGitHubRowAlwaysSaysAllMyRepositoriesAndLeastPrivilegeNo(t *testing.T) {
	for _, w := range []string{"enabled", "socket_off", "no_client_id", "not_built"} {
		row, _ := ghRow(t, ghModel(w, ConnectFlow{}), "work")
		for _, want := range []string{"All my repositories", "Least privilege: no", "stays the default"} {
			if !strings.Contains(row, want) {
				t.Errorf("%s: the row lacks %q", w, want)
			}
		}
	}
	for _, a := range []string{"claude", "claude_login"} {
		card := connCard(t, pfGet(t, &fakeProfiles{model: ghModel("enabled", ConnectFlow{})}, "/profiles/work").Body.String())
		if r := connRowOf(t, card, a); strings.Contains(r, "All my repositories") {
			t.Errorf("%s carries the GitHub label", a)
		}
	}
}

func TestARunningFlowShowsTheCodeTheLinkAndCancelOnItsOwnProfileOnly(t *testing.T) {
	flow := ConnectFlow{Profile: "work", State: "connecting", Code: "WDJB-MJHT", Link: ghLink, SecondsLeft: 540}
	row, page := ghRow(t, ghModel("enabled", flow), "work")
	for _, want := range []string{`<code>WDJB-MJHT</code>`, `href="` + ghLink + `"`, `rel="noopener noreferrer"`, "Open this link only if you pressed Connect just now, and enter exactly this code. GitHub shows the name of the app you are approving.", "about 9 minutes left", `id="pf-gh-cancel"`} {
		if !strings.Contains(row, want) {
			t.Errorf("the running row lacks %q: %s", want, row)
		}
	}
	if strings.Contains(row, "pf-gh-go") || !strings.Contains(page, `id="pf-connect" data-profile="work" data-waiting="1"`) {
		t.Errorf("a Connect beside a running flow, or no waiting mark: %s", row)
	}
	// another profile of the same Bridge: no code, no cancel, no start; it says one connect runs at a time
	other, page2 := ghRow(t, ghModel("enabled", flow), "default")
	if strings.Contains(other, "WDJB") || strings.Contains(other, "<button") || !strings.Contains(other, "Only one connect runs at a time") || strings.Contains(page2, "data-waiting") {
		t.Errorf("the other profile: %s", other)
	}
	// under a minute
	flow.SecondsLeft = 12
	if row, _ := ghRow(t, ghModel("enabled", flow), "work"); !strings.Contains(row, "less than a minute left") {
		t.Errorf("12 seconds: %s", row)
	}
}

// The code and the link are escaped; a model that carried markup in them cannot make the page run it.
func TestTheCodeAndTheLinkAreEscapedOnThePage(t *testing.T) {
	flow := ConnectFlow{Profile: "work", State: "connecting", Code: `<script>alert(1)</script>`, Link: `javascript:alert(1)`, SecondsLeft: 60}
	row, _ := ghRow(t, ghModel("enabled", flow), "work")
	if strings.Contains(row, "<script>") || strings.Contains(row, `href="javascript:`) {
		t.Errorf("markup or a javascript link reached the page: %s", row)
	}
}

// Every closed ending has a sentence of its own, shown only on the profile it happened to and only when no flow runs; "connected" needs none.
func TestEveryEndOfAFlowHasItsOwnSentenceOnItsOwnProfile(t *testing.T) {
	seen := map[string]string{}
	for end := range connEnds {
		row, _ := ghRow(t, ghModel("enabled", ConnectFlow{Profile: "work", State: "idle", End: end}), "work")
		sentence := connEnds[end]
		if !strings.Contains(row, strings.ReplaceAll(sentence, "'", "&#39;")) {
			t.Errorf("%s: the row lacks its sentence: %s", end, row)
		}
		if prev, dup := seen[sentence]; dup {
			t.Errorf("%s and %s share a sentence", end, prev)
		}
		seen[sentence] = end
		if other, _ := ghRow(t, ghModel("enabled", ConnectFlow{Profile: "work", State: "idle", End: end}), "default"); strings.Contains(other, "Nothing was saved") || strings.Contains(other, "GitHub says") {
			t.Errorf("%s shown on another profile: %s", end, other)
		}
	}
	if len(connEnds) != 11 {
		t.Errorf("%d ending sentences, want 11 (every word of githubflow but connected)", len(connEnds))
	}
	if row, _ := ghRow(t, ghModel("enabled", ConnectFlow{Profile: "work", State: "idle", End: "connected"}), "work"); regexp.MustCompile(`role="note"`).MatchString(row) {
		t.Errorf("a note for a connected end: %s", row)
	}
}

// A GitHub token with no expiry says so and where to revoke it; nothing in the row names a slice, a decision or a task.
func TestAGitHubTokenWithNoExpirySaysWhereToRevokeIt(t *testing.T) {
	m := ghModel("enabled", ConnectFlow{})
	m.Profiles[0].Secrets = []ProfileSecretRow{{Name: "github_token", Fingerprint: "0a1b2c3d", SetAt: pfNow}}
	row, _ := ghRow(t, m, "default")
	if !strings.Contains(row, ">connected<") || !strings.Contains(row, "no expiry known; reconnect or revoke it at github.com/settings/applications") || !strings.Contains(row, "Reconnect with a code") {
		t.Errorf("row: %s", row)
	}
	text := regexp.MustCompile(`<[^>]*>`).ReplaceAllString(row, " ")
	for _, bad := range []string{"CN5", "ADR-", "D100", "D79", "#16"} {
		if strings.Contains(text, bad) {
			t.Errorf("the row names %q", bad)
		}
	}
}
