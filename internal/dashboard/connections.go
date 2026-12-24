package dashboard

import (
	"sort"
	"strconv"
	"time"
)

// ADR-038 A4 CN1 (D100): the Connections card of a profile and the expiry banners. The card READS state: whether the secret of each account is there, when it expires, and one
// closed word that says why its Connect is not available. It draws a control only for an account whose handler exists (no dead button): CN5 added GitHub's (a Connect and a
// Cancel, the code and the link while a flow runs); CN3 and CN4 add Claude's with their routes. Nothing here can carry a value: the model has no field for one, and the one
// short-lived thing it carries, a device code, is drawn only for the operator who pressed Connect: the page compares the flow's starter with the operator of the request (the gate's
// X-Cirak-Operator), and a flow whose starter is not known, or a reader whose name is not known, gets no code.

// ConnectWords is the closed word of each account's Connect, chosen by the Bridge from the rule of internal/profiles (socket_off, same_user, owner_unknown,
// no_helper_runtime, no_client_id, not_built, or "enabled"). An empty or unknown word is read as the fail-closed one, and "enabled" draws controls only for GitHub, the one
// account whose handler exists.
type ConnectWords struct{ Claude, ClaudeLogin, GitHub string }

// ConnectFlow is the Bridge's one running or last GitHub device flow (internal/githubflow), for the profile it belongs to. State is "connecting" or "idle"; End is the closed word of
// the last ending ("" if none). Code is the user code, Link the configured verification address (never one taken from GitHub's answer), SecondsLeft the time before the code expires. Starter is the operator who pressed Connect while the flow runs; the code is drawn only for a reader with that name.
type ConnectFlow struct {
	Profile, State, End, Code, Link, Starter string
	SecondsLeft                              int
}

// maxBannerLines bounds the banner of a page; more are counted, not listed.
const maxBannerLines = 8

// connAccounts are the rows of the card, in order. The secret names are the ones the store reserves (internal/profiles AccountSecret; a test in cmd/cirak pins that they agree,
// because this package may not import the store).
var connAccounts = []struct{ ID, Label, Secret, For string }{
	{"claude", "Claude", "claude_oauth_token", "Lets Claude Code in the workspaces run on your plan, with a long-lived token."},
	{"claude_login", "Claude login", "claude_credentials", "Lets Claude Code in a new workspace start already signed in, with a login file. It reaches new workspaces only."},
	{"github", "GitHub", "github_token", "Lets the workspaces reach your repositories as you. It is set up beside the token of one repository, never instead of it."},
}

// connState is one of: not connected, connected, expiring (30 days or fewer), expired (A2 2.4: 30, 7 and 0 days). An absent secret has no expiry to read.
func connState(now time.Time, present bool, exp time.Time) string {
	switch {
	case !present:
		return "not connected"
	case exp.IsZero():
		return "connected"
	case !exp.After(now):
		return "expired"
	case exp.Sub(now) <= 30*24*time.Hour:
		return "expiring"
	}
	return "connected"
}

// connSentences says, for each closed word, what the person sees and what to do instead. %s is Connect or Reconnect.
var connSentences = map[string]string{
	"socket_off":        "%s is off: the profiles socket is not set up on this Bridge, or the Bridge is read-only. Paste a token with the form below.",
	"same_user":         "%s is off: the harness server runs as the same user as the Bridge, so a process of that user could read the secret files. Run the OpenCode server as a separate user, or use the command line.",
	"owner_unknown":     "%s is off: who runs the harness server could not be determined, so it is refused. Use the command line, or settle that first.",
	"no_helper_runtime": "%s is off for Claude: no throwaway container runtime is set up for the workspaces. Paste a token with the form below.",
	"no_client_id":      "%s is off: the OAuth app's client id is not set on this Bridge (console.github_client_id; docs/deploy/CONSOLE.md says how). Paste a token with the form below.",
	"not_built":         "%s is not available in this version. Paste a token with the form below.",
	"enabled":           "%s with a code: press the button, open the link and type the code shown here on GitHub's page. Nothing is typed or pasted on this page.",
	"connect_busy":      "Another profile is connecting GitHub right now. Only one connect runs at a time.",
	"connect_hidden":    "A connection is in progress. Its code is shown only to the operator who started it, on the console.",
	"connect_other":     "A connection is in progress, started by another operator. The code is shown only to the operator who pressed Connect.",
}

// connEnds says what the last GitHub flow's closed ending means and what to do; "connected" needs no sentence, the row says it.
var connEnds = map[string]string{
	"denied":         "The last try was cancelled at GitHub. Nothing was saved.",
	"code_expired":   "The code expired at GitHub (it lasts 15 minutes). Nothing was saved. Press Connect to get a new one.",
	"timed_out":      "Nobody entered the code in time. Nothing was saved. Press Connect to get a new one.",
	"flow_disabled":  "GitHub says the device flow is not enabled for this app. Turn it on in the app's settings at GitHub, then press Connect again.",
	"bad_client_id":  "GitHub does not know the client id set on this Bridge. Check console.github_client_id. Nothing was saved.",
	"unreachable":    "GitHub could not be reached. Nothing was saved.",
	"refused":        "GitHub answered something unexpected. Nothing was saved.",
	"expiring_token": "This app issues tokens that expire in hours, and refreshing them is not built yet, so nothing was saved. Register the app to issue tokens that do not expire, or paste a token.",
	"scope_missing":  "The approved token lacks the repo permission, so nothing was saved. Approve again without editing the permissions.",
	"store_failed":   "The token could not be saved. Nothing was saved.",
	"cancelled":      "Cancelled. Nothing was saved.",
}

// githubScope is what the GitHub row says about reach, always, enabled or not: the label and the line the maintainer asked for (D100 item 2).
const githubScope = "All my repositories: this connects your whole GitHub account, so the workspaces of this profile can reach every repository you can. Least privilege: no. A fine-grained token of one repository, pasted below, stays the default."

// githubReplace is said before the press when a github_token is already held: the button replaces it at once, and the new one is not limited to the repository the held one was.
const githubReplace = "A GitHub token is held for this profile. Connect replaces it at once, and the new token reaches all your repositories, not only the one the held token may."

const githubLure = "Open this link only if you pressed Connect just now, and enter exactly this code. GitHub shows the name of the app you are approving."

// connWord maps what a source said to a word of the table: an empty word, "enabled" for an account whose handler does not exist, and a word nobody knows are read as the
// fail-closed ones. connect_busy and connect_other are the card's own words, never a source's.
func connWord(id, w string) string {
	if w == "" || (w == "enabled" && id != "github") {
		return "not_built"
	}
	if _, ok := connSentences[w]; !ok || w == "connect_busy" || w == "connect_other" || w == "connect_hidden" {
		return "owner_unknown"
	}
	return w
}

type connRow struct {
	ID, Label, For string
	State, Class   string
	Until          string // "" for a row that holds nothing
	Say            string
	// GitHub's controls: the scope line, the end of the last flow, the code with its link and time, and which buttons exist. A button is drawn only when the page also loads
	// its script (a page without it would show a dead button).
	Warn, End, Lure       string
	Replace               string // shown before the press when a github_token is held: Connect replaces it
	Code, Link, Remaining string
	CanStart, CanCancel   bool
}

func connWordOf(w ConnectWords, id string) string {
	switch id {
	case "claude":
		return w.Claude
	case "claude_login":
		return w.ClaudeLogin
	}
	return w.GitHub
}

// connRows builds the card of one profile.
func connRows(p ProfileRow, w ConnectWords, now time.Time, flow ConnectFlow, script bool, viewer string) []connRow {
	var out []connRow
	for _, a := range connAccounts {
		var sec *ProfileSecretRow
		for i := range p.Secrets {
			if p.Secrets[i].Name == a.Secret {
				sec = &p.Secrets[i]
				break
			}
		}
		r := connRow{ID: a.ID, Label: a.Label, For: a.For}
		var exp time.Time
		if sec != nil {
			exp = sec.Expires
		}
		r.State = connState(now, sec != nil, exp)
		verb := "Connect"
		switch r.State {
		case "connected":
			r.Class, verb = "chip chip--ok", "Reconnect"
		case "expiring":
			r.Class, verb = "chip chip--warn", "Reconnect"
			if _, cls := expiryText(now, exp); cls == "chip chip--error" {
				r.Class = "chip chip--error"
			}
		case "expired":
			r.Class, verb = "chip chip--error", "Reconnect"
		default:
			r.Class = "chip"
		}
		if sec != nil {
			t, _ := expiryText(now, exp)
			r.Until = t + " (set by you)"
			if a.ID == "github" && exp.IsZero() {
				r.Until = "no expiry known; reconnect or revoke it at github.com/settings/applications"
			}
		}
		word := connWord(a.ID, connWordOf(w, a.ID))
		if r.State == "not connected" {
			r.State = "unavailable" // nothing is held and a Connect cannot be made: the word says why (A4 section 2)
		}
		r.Say = sprintfSentence(connSentences[word], verb)
		if a.ID == "github" {
			r.Warn = githubScope
			mine := flow.Profile == p.Name
			switch {
			case flow.State == "connecting" && mine:
				// the code and the link only for the operator who started the flow; any other reader, and a flow or a reader that is not known by name, sees none
				if flow.Starter != "" && flow.Starter == viewer {
					r.Code, r.Link, r.Lure, r.Remaining = flow.Code, flow.Link, githubLure, remainingText(flow.SecondsLeft)
					r.Say = ""
				} else if viewer == "" {
					r.Say = connSentences["connect_hidden"] // not through the console's socket, or no name: the code is for the starter on the console only
				} else {
					r.Say = connSentences["connect_other"]
				}
				r.CanCancel = script && flow.Code != "" // a Cancel only once there is a flow to cancel (before GitHub answers there is none)
			case flow.State == "connecting" && word == "enabled":
				r.Say = connSentences["connect_busy"]
			case word == "enabled":
				r.CanStart = script
				if sec != nil && script {
					r.Replace = githubReplace
				}
			}
			if flow.State != "connecting" && mine {
				r.End = connEnds[flow.End]
			}
		}
		out = append(out, r)
	}
	return out
}

// remainingText is the time before the code expires, in words that do not tick (the page reloads every few seconds while a flow runs).
func remainingText(sec int) string {
	if sec < 60 {
		return "less than a minute left"
	}
	return "about " + strconv.Itoa((sec+59)/60) + " minutes left"
}

// sprintfSentence puts the verb in; the sentences have exactly one %s at their start.
func sprintfSentence(format, verb string) string {
	if len(format) < 2 || format[:2] != "%s" {
		return format
	}
	return verb + format[2:]
}

// bannerLine is one secret near its date (or past it), on a profile page or on the list.
type bannerLine struct {
	Profile, Href, Secret, Text, Class string
	at                                 time.Time
}

// bannerLines lists the secrets that expire within 30 days or have expired, the soonest first, bounded; the second value is how many more there were.
func bannerLines(rows []ProfileRow, now time.Time, withProfile bool) ([]bannerLine, int) {
	var all []bannerLine
	for _, p := range rows {
		for i, s := range p.Secrets {
			if i >= maxProfileSecret || s.Expires.IsZero() || s.Expires.Sub(now) > 30*24*time.Hour {
				continue
			}
			t, cls := expiryText(now, s.Expires)
			if cls == "" {
				continue
			}
			l := bannerLine{Secret: s.Name, Text: t, Class: cls, at: s.Expires}
			if withProfile {
				l.Profile, l.Href = p.Name, profilesPrefix+p.Name
			}
			all = append(all, l)
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].at.Before(all[j].at) })
	more := 0
	if len(all) > maxBannerLines {
		more = len(all) - maxBannerLines
		all = all[:maxBannerLines]
	}
	return all, more
}

func moreText(n int) string { return "and " + strconv.Itoa(n) + " more" }
