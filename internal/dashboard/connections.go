package dashboard

import (
	"sort"
	"strconv"
	"time"
)

// ADR-038 A4 CN1 (D100): the Connections card of a profile and the expiry banners. The card READS state: whether the secret of each account is there, when it expires, and one
// closed word that says why its Connect is not available. It draws no button, form or link of a connect while no handler exists (no dead button): CN3 and CN5 add the controls
// together with the routes. Nothing here can carry a value: the model has no field for one.

// ConnectWords is the closed word of each account's Connect, chosen by the Bridge from the rule of internal/profiles (socket_off, same_user, owner_unknown,
// no_helper_runtime, not_built; "enabled" never draws anything yet). An empty or unknown word is read as the fail-closed one.
type ConnectWords struct{ Claude, ClaudeLogin, GitHub string }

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
	"not_built":         "%s is not available in this version. Paste a token with the form below.",
}

// connWord maps what a source said to a word of the table: empty, "enabled" (nothing is built, so nothing is enabled) and a word nobody knows are read as the fail-closed ones.
func connWord(w string) string {
	if w == "" || w == "enabled" {
		return "not_built"
	}
	if _, ok := connSentences[w]; !ok {
		return "owner_unknown"
	}
	return w
}

type connRow struct {
	ID, Label, For string
	State, Class   string
	Until          string // "" for a row that holds nothing
	Say            string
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
func connRows(p ProfileRow, w ConnectWords, now time.Time) []connRow {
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
		}
		word := connWord(connWordOf(w, a.ID))
		if r.State == "not connected" {
			r.State = "unavailable" // nothing is held and a Connect cannot be made: the word says why (A4 section 2)
		}
		r.Say = sprintfSentence(connSentences[word], verb)
		out = append(out, r)
	}
	return out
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
