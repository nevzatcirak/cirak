package dashboard

import (
	"regexp"
	"strings"
	"testing"
	"time"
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
	flow := ConnectFlow{Profile: "work", State: "connecting", Starter: "nevzat", Code: "WDJB-MJHT", Link: ghLink, SecondsLeft: 540}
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
	flow := ConnectFlow{Profile: "work", State: "connecting", Starter: "nevzat", Code: `<script>alert(1)</script>`, Link: `javascript:alert(1)`, SecondsLeft: 60}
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

// ---- FIX-CN5 (task #1719, D108) ---------------------------------------------------------------------------------------------------------------------------------------

// Item 1: the code and the link are drawn only for the operator who started the flow (pfGet reads as the operator "nevzat"). Anyone else, and a flow whose starter is not known,
// sees that a connection is in progress, started by another operator, and no code.
func TestTheCodeIsDrawnOnlyForTheOperatorWhoStartedTheFlow(t *testing.T) {
	base := ConnectFlow{Profile: "work", State: "connecting", Code: "WDJB-MJHT", Link: ghLink, SecondsLeft: 540}
	cases := []struct {
		name, starter string
		code          bool
	}{{"the starter", "nevzat", true}, {"another operator", "mallory", false}, {"a flow with no known starter", "", false}, {"a name that only contains the reader's", "nevzat2", false}, {"another case", "Nevzat", false}}
	for _, c := range cases {
		f := base
		f.Starter = c.starter
		row, page := ghRow(t, ghModel("enabled", f), "work")
		has := strings.Contains(row, "WDJB-MJHT") || strings.Contains(row, "conn-code") || strings.Contains(row, ghLink)
		if has != c.code {
			t.Errorf("%s: code drawn %v, want %v: %s", c.name, has, c.code, row)
		}
		if strings.Contains(page, "WDJB-MJHT") != c.code {
			t.Errorf("%s: the code is on the page (outside the row) %v", c.name, !c.code)
		}
		if !c.code {
			if !strings.Contains(row, "A connection is in progress, started by another operator") || strings.Contains(row, "pf-gh-go") {
				t.Errorf("%s: %s", c.name, row)
			}
		}
	}
}

// The reader's name is unknown (no X-Cirak-Operator, as on a bare listener): nobody gets a code.
func TestAReaderWithNoNameGetsNoCode(t *testing.T) {
	flow := ConnectFlow{Profile: "work", State: "connecting", Starter: "", Code: "WDJB-MJHT", Link: ghLink, SecondsLeft: 540}
	rows := connRows(ProfileRow{Name: "work"}, ConnectWords{GitHub: "enabled"}, time.Unix(1_800_000_000, 0), flow, true, "")
	for _, r := range rows {
		if r.Code != "" || r.Link != "" {
			t.Fatalf("a code for a reader with no name: %+v", r)
		}
	}
	flow.Starter = ""
	if rows := connRows(ProfileRow{Name: "work"}, ConnectWords{GitHub: "enabled"}, time.Unix(1_800_000_000, 0), flow, true, ""); rows[2].Code != "" {
		t.Fatalf("empty starter equals empty reader: %+v", rows[2])
	}
}

// B's P3-3: before GitHub has answered there is no flow to cancel (the Bridge would say connect_not_waiting), so no Cancel is drawn for a flow with no code yet.
func TestNoCancelIsDrawnBeforeTheCodeExists(t *testing.T) {
	row, _ := ghRow(t, ghModel("enabled", ConnectFlow{Profile: "work", State: "connecting", Starter: "nevzat"}), "work")
	if strings.Contains(row, "pf-gh-cancel") {
		t.Errorf("a Cancel with no code: %s", row)
	}
	row, _ = ghRow(t, ghModel("enabled", ConnectFlow{Profile: "work", State: "connecting", Starter: "nevzat", Code: "WDJB-MJHT", Link: ghLink, SecondsLeft: 100}), "work")
	if !strings.Contains(row, "pf-gh-cancel") {
		t.Errorf("no Cancel with a code: %s", row)
	}
}

// Item 2: when a github_token is held, the row says before the press that Connect replaces it and that the new one reaches all repositories; it says nothing of the kind when none is
// held or when no button is drawn.
func TestTheRowSaysBeforeThePressThatConnectReplacesAHeldToken(t *testing.T) {
	held := ghModel("enabled", ConnectFlow{})
	held.Profiles[1].Secrets = append(held.Profiles[1].Secrets, ProfileSecretRow{Name: "github_token", Fingerprint: "0123abcd"})
	row, _ := ghRow(t, held, "work")
	i, j := strings.Index(row, "Connect replaces it at once"), strings.Index(row, "pf-gh-go")
	if i < 0 || j < 0 || i > j || !strings.Contains(row, "reaches all your repositories, not only the one the held token may") {
		t.Errorf("the replace line is missing or comes after the button: %s", row)
	}
	if row, _ := ghRow(t, ghModel("enabled", ConnectFlow{}), "work"); strings.Contains(row, "replaces it") {
		t.Errorf("a replace line with nothing held: %s", row)
	}
	held.Blocked = "same_user" // no script, no button: nothing to warn about before a press
	if row, _ := ghRow(t, held, "work"); strings.Contains(row, "replaces it") {
		t.Errorf("a replace line without a button: %s", row)
	}
	// the other accounts do not carry it
	card := connCard(t, pfGet(t, &fakeProfiles{model: ghModel("enabled", ConnectFlow{})}, "/profiles/work").Body.String())
	if strings.Contains(connRowOf(t, card, "claude"), "replaces it") {
		t.Error("the Claude row carries GitHub's line")
	}
}
