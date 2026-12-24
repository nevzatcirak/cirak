package dashboard

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ADR-038 A2 HP1 (D90): the harness profile pages. The dashboard READS the profiles through a separate read-only interface; a change is the page script's POST
// to the console gate (task #1529, after D94 raised the D34 sum to 40 KiB), which forwards it to the Bridge's profiles socket. A secret is WRITE-ONLY: the model
// carries only its name, a fingerprint, the set-at time and the expiry; there is no field in which a value could travel, and the value field of the form is
// never filled by the page.

// ProfileSecretRow is one secret as the page shows it: never its value.
type ProfileSecretRow struct {
	Name        string
	Fingerprint string
	SetAt       time.Time
	Expires     time.Time // zero: none entered
}

// ProfileWorkspaceRow is one workspace rendered from a profile (ADR-038 A2 HP2): its ID and the profile version it was rendered with. Never a value.
type ProfileWorkspaceRow struct {
	ID      string
	Version int
}

// ProfileRow is one profile.
type ProfileRow struct {
	Name, Description string
	Version           int
	Model             string
	GitName, GitEmail string
	OpenCode          string // the canonical OpenCode body (ADR-038 A2 HP4): references to secrets, never a value; empty: none
	Secrets           []ProfileSecretRow
	Workspaces        []ProfileWorkspaceRow // the workspaces rendered from it (HP2), with the version each has
}

// ProfilesModel is what a source of the pages returns.
type ProfilesModel struct {
	Profiles []ProfileRow
	Now      time.Time
	// Blocked is a closed word (same_user, owner_unknown) when the Bridge refuses profile changes in this deployment: the page says so.
	Blocked string
	// SecretsGate is "open" or "closed": the state of workspace.profile_secrets (D98), which decides whether a profile's secrets reach a workspace. Empty: not known, nothing is said.
	SecretsGate string
	// Connect is the closed word of each account's Connect (A4 section 7, D100 item 4), computed by the Bridge from the rule of internal/profiles. Empty: not_built (fail closed).
	Connect ConnectWords
	// GitHub is the Bridge's one running or last device flow (CN5); a zero value is "no flow".
	GitHub ConnectFlow
}

// ProfilesSource is the read-only reader of the pages. Its method set is pinned by a test and carries no write method.
type ProfilesSource interface {
	Profiles(ctx context.Context) (ProfilesModel, error)
}

const (
	profilesRoute        = "/profiles"
	profilesPrefix       = "/profiles/"
	maxProfileRows       = 64
	maxProfileSecret     = 32
	maxProfileWorkspaces = 100
)

// ocReservedRefs are the secret names the editor never offers as a key reference: they hold a harness login (ADR-038 A2, review #1520 P2-4). The list is
// ocrender.ReservedSecretNames, which this package may not import (internal/ocrender/pin_test.go pins that the two agree).
var ocReservedRefs = map[string]bool{"claude_oauth_token": true, "claude_credentials": true}

var profileNameRe = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
var profileWorkspaceRe = regexp.MustCompile(`^ws_[a-z2-7]{26}$`)

var profileBlockedSentences = map[string]string{
	"same_user":     "the harness server runs as the same user as the Bridge, so a process of that user could read the secret files",
	"owner_unknown": "who runs the harness server could not be determined, so profile changes are refused (fail closed)",
}

type profView struct {
	Title string
	topBar
	Note        string
	BlockedText string
	GateText    string
	List        []profListRow
	One         *profOne
	// Forms is true when the page carries the forms (every page that read the store); Script when it also loads their script (not in a deployment the
	// Bridge refuses: the forms are then shown disabled with the reason, D91's rule).
	Forms, Script bool
	// Banner is the secrets that expire within 30 days or have expired (A4 section 6), the soonest first; BannerMore counts the ones not listed.
	Banner     []bannerLine
	BannerMore int
	// Waiting is true while the page shows a GitHub code: the script reloads the page every few seconds until the flow ends.
	Waiting bool
	// BannerMoreText is the sentence that counts them.
	BannerMoreText string
	// Vendors is the static table of the Add a provider list (providers.go).
	Vendors []vendorRow
}
type vendorRow struct{ ID, Label, KeyPage string }
type profListRow struct {
	Name, Description, Href string
	Version, Secrets        int
	Soonest                 string
}
type profOne struct {
	Name, Description, Model, GitName, GitEmail string
	OpenCode                                    string
	Version                                     int
	Secrets                                     []profSecretRow
	Workspaces                                  []profWorkspaceRow
	SecretNames                                 string    // the names, space separated: a name in the list is a replace
	RefNames                                    []string  // the secret names an OpenCode body may refer to: every one but the harness logins
	Conn                                        []connRow // the Connections card (A4 section 2)
	Prov                                        []provRow // the OpenCode provider rows (A4 section 5, CN6)
	ProvMoreText                                string
	ProvUnreadable                              bool
}
type profWorkspaceRow struct {
	ID            string
	Used, Current int
	Stale         bool
}
type profSecretRow struct{ Name, Fingerprint, SetAt, Expires, Class string }

func expiryText(now, exp time.Time) (string, string) {
	if exp.IsZero() {
		return "none entered", ""
	}
	days := int(exp.Sub(now).Hours() / 24)
	switch {
	case !exp.After(now):
		return "expired " + exp.UTC().Format("2006-01-02"), "chip chip--error"
	case days <= 7:
		return exp.UTC().Format("2006-01-02") + " (" + strconv.Itoa(days) + " days)", "chip chip--error"
	case days <= 30:
		return exp.UTC().Format("2006-01-02") + " (" + strconv.Itoa(days) + " days)", "chip chip--warn"
	}
	return exp.UTC().Format("2006-01-02"), ""
}

// profFieldInputs are the four non-secret fields of a profile, the same in the edit and the create form; the limits are the store's (internal/profiles).
const profFieldInputs = `<div class="field"><label for="pf-description">Description</label><input id="pf-description" name="description" maxlength="200" value="{{with .One}}{{.Description}}{{end}}" autocomplete="off" class="input"><p class="field-hint">A few words on what this profile is for.</p></div>
<div class="field"><label for="pf-model">Default Claude model</label><input id="pf-model" name="model" maxlength="64" value="{{with .One}}{{.Model}}{{end}}" autocomplete="off" spellcheck="false" class="input"><p class="field-hint">The model Claude Code starts with in a new workspace, for example claude-opus-5-5. Empty: its own default.</p></div>
<div class="field"><label for="pf-git-name">Git user name</label><input id="pf-git-name" name="git_name" maxlength="100" value="{{with .One}}{{.GitName}}{{end}}" autocomplete="off" class="input"><p class="field-hint">The name on the commits a new workspace makes.</p></div>
<div class="field"><label for="pf-git-email">Git user email</label><input id="pf-git-email" name="git_email" type="email" maxlength="100" value="{{with .One}}{{.GitEmail}}{{end}}" autocomplete="off" spellcheck="false" class="input"><p class="field-hint">The address on those commits.</p></div>`

var profilesTemplate = template.Must(template.New("prof").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">
<script src="/theme.js"></script>
</head>
<body>
<a class="skip" href="#content">Skip to content</a>
` + siteHeader + `<main id="content" tabindex="-1" class="wrap">
<section aria-labelledby="h-main" class="cards">
{{if .Note}}<h1 id="h-main">Harness profiles</h1>
<div class="card"><div class="state"><h2>Nothing to show</h2><p>{{.Note}}</p></div></div>
{{else if .One}}<h1 id="h-main">Profile <code>{{.One.Name}}</code></h1>
<p class="label"><a href="/profiles">All profiles</a> · version {{.One.Version}}</p>
{{if .BlockedText}}<div class="card" id="pf-blocked"><p class="label">Changes from the console are off in this deployment: {{.BlockedText}}.</p></div>
{{end}}{{if .GateText}}<p class="label" id="pf-gate">{{.GateText}}</p>
{{end}}{{if .Banner}}<div class="card" id="pf-expiry" role="region" aria-label="Secrets near their date"><p class="label">These secrets expire within 30 days or have expired:</p>
<ul>
{{range .Banner}}<li>{{if .Profile}}Profile <a href="{{.Href}}">{{.Profile}}</a>, secret{{else}}Secret{{end}} <code>{{.Secret}}</code> <span class="{{.Class}}">{{.Text}}</span></li>
{{end}}</ul>{{if .BannerMore}}<p class="label">{{.BannerMoreText}}</p>{{end}}</div>
{{end}}<div class="card">
<h2>Settings</h2>
{{if .Forms}}<form id="pf-fields" data-profile="{{.One.Name}}" data-version="{{.One.Version}}" action="/profiles/{{.One.Name}}" method="post" class="pform">
<fieldset{{if .BlockedText}} disabled{{end}}>
<legend class="visually-hidden">The settings of this profile</legend>
` + profFieldInputs + `
<p><button class="btn btn--primary" type="submit" id="pf-fields-go"{{if .BlockedText}} disabled{{else}} hidden{{end}}>Save the settings</button></p>
</fieldset>
</form>
{{end}}</div>
<div class="card" id="pf-opencode">
<h2>OpenCode</h2>
<p class="label">The OpenCode configuration of every new workspace of this profile: provider keys only as references to the secrets below, never a value. A key reference cannot name a secret that holds a harness login (<code>claude_oauth_token</code>, <code>claude_credentials</code>). The rendered file is never shown. A body set or changed after a workspace was created reaches only a new workspace (a restart keeps what the workspace was created with).</p>
{{if .Forms}}<form id="pf-oc" data-profile="{{.One.Name}}" data-version="{{.One.Version}}" action="/profiles/{{.One.Name}}/opencode" method="post" class="pform">
<fieldset{{if .BlockedText}} disabled{{end}}>
<legend>Edit the OpenCode body</legend>
<div class="field"><label for="pf-ocbody">OpenCode body</label><textarea id="pf-ocbody" name="body" rows="16" maxlength="16384" spellcheck="false" autocomplete="off" aria-describedby="pf-ocmsg pf-ochint" class="input">{{.One.OpenCode}}</textarea><p class="field-hint" id="pf-ochint">One JSON object of the closed shape. A key is a reference, <code>{"secret":"name"}</code>, never the key itself. An empty field clears the body.</p></div>
<p class="label" id="pf-ocmsg" aria-live="polite"></p>
{{if .One.RefNames}}<div class="field"><label for="pf-ocref">Secret to refer to</label><select id="pf-ocref" class="input">{{range .One.RefNames}}<option>{{.}}</option>{{end}}</select></div>
<p><button class="btn" type="button" id="pf-ocins"{{if .BlockedText}} disabled{{else}} hidden{{end}}>Insert the reference</button></p>
{{end}}<p><button class="btn btn--primary" type="submit" id="pf-oc-go"{{if .BlockedText}} disabled{{else}} hidden{{end}}>Save the body</button> <button class="btn" type="button" id="pf-occlear"{{if .BlockedText}} disabled{{else}} hidden{{end}}>Clear the body</button></p>
</fieldset>
</form>
{{else}}{{if .One.OpenCode}}<pre class="code">{{.One.OpenCode}}</pre>{{else}}<p>No OpenCode body is set.</p>{{end}}{{end}}
</div>
<div class="card" id="pf-connect" data-profile="{{.One.Name}}"{{if .Waiting}} data-waiting="1"{{end}}>
<h2>Connections</h2>
<p class="label">The accounts this profile signs the workspaces in with. Only whether each is there and when it expires is shown, never the secret itself.</p>
{{range .One.Conn}}<div class="conn" data-account="{{.ID}}">
<p class="conn-head"><strong>{{.Label}}</strong> <span class="{{.Class}}">{{.State}}</span></p>
<p class="field-hint">{{.For}}</p>
{{if .Until}}<p class="field-hint">Until: {{.Until}}</p>
{{end}}{{if .Warn}}<p class="field-hint">{{.Warn}}</p>
{{end}}{{if .Say}}<p class="field-hint">{{.Say}}</p>
{{end}}{{if .Code}}<p class="conn-code"><code>{{.Code}}</code></p>
<p class="field-hint">Open <a href="{{.Link}}" rel="noopener noreferrer" target="_blank">{{.Link}}</a>. {{.Lure}} ({{.Remaining}})</p>
{{end}}{{if .End}}<p class="field-hint" role="note">{{.End}}</p>
{{end}}{{if .Replace}}<p class="field-hint" role="note">{{.Replace}}</p>
{{end}}{{if .CanStart}}<p><button type="button" class="btn" id="pf-gh-go" hidden>Connect GitHub (all my repositories)</button></p>
{{end}}{{if .CanCancel}}<p><button type="button" class="btn" id="pf-gh-cancel" hidden>Cancel</button></p>
{{end}}</div>
{{end}}</div>
<div class="card" id="pf-providers">
<h2>OpenCode provider keys</h2>
<p class="label">One row per provider named in the OpenCode body above, with the secret its key refers to. Only whether the key is there and when it expires is shown, never the key itself.</p>
{{if .One.ProvUnreadable}}<p class="label">The OpenCode body could not be read just now. Nothing was changed.</p>
{{end}}{{range .One.Prov}}<div class="conn" data-provider="{{.ID}}">
<p class="conn-head"><strong>{{.Label}}</strong> <span class="{{.Class}}">{{.State}}</span></p>
{{if .Ref}}<p class="field-hint">Key: <code>{{.Ref}}</code></p>
{{end}}{{if .Until}}<p class="field-hint">{{.Until}}</p>
{{end}}<p class="field-hint">{{.Say}}</p>
{{if .Missing}}{{if $.Script}}<p><button class="btn" type="button" data-setkey="{{.Ref}}" hidden>Set the key</button></p>
{{end}}{{end}}</div>
{{else}}{{if not .One.ProvUnreadable}}<p>The OpenCode body names no provider.</p>
{{end}}{{end}}{{if .One.ProvMoreText}}<p class="label">{{.One.ProvMoreText}}</p>
{{end}}{{if .Script}}<form id="pf-addprov" data-profile="{{.One.Name}}" data-version="{{.One.Version}}" data-secrets="{{.One.SecretNames}}" action="/profiles/{{.One.Name}}" method="post" class="pform" hidden>
<fieldset>
<legend>Add a provider</legend>
<div class="field"><label for="pf-apname">Provider</label><select id="pf-apname" name="provider" class="input">{{range .Vendors}}<option value="{{.ID}}">{{.Label}}</option>
{{end}}<option value="custom">A custom provider</option></select></div>
<div class="field"><label for="pf-apcustom">Custom provider id</label><input id="pf-apcustom" name="custom" maxlength="24" pattern="[a-z0-9][a-z0-9\-]{0,23}" autocomplete="off" spellcheck="false" class="input"><p class="field-hint">Only for a custom provider: a-z, 0-9 and -.</p></div>
<div class="field"><label for="pf-apkey">Key</label><input id="pf-apkey" name="key" type="password" autocomplete="new-password" data-1p-ignore data-lpignore="true" data-bwignore="true" data-form-type="other" maxlength="1024" required spellcheck="false" class="input"><p class="field-hint">Sent once, in the request body, and cleared from the page. The secret is named <code>provider_key</code> and the provider is added to the body with a reference to it. A secret of that name that the provider does not already use is never replaced here.</p></div>
<div class="field"><label for="pf-apexp">Remind me on (optional)</label><input id="pf-apexp" name="expires" type="date" class="input"><p class="field-hint">Provider keys do not expire by themselves; the default is none.</p></div>
<p><button class="btn btn--primary" type="submit" id="pf-ap-go">Add the provider</button></p>
<p class="label" id="pf-apmsg" aria-live="polite"></p>
</fieldset>
</form>
<p class="label">Where a key is made (an address to type, not a link):</p>
<ul class="conn-keys">
{{range .Vendors}}<li>{{.Label}}: <code>{{.KeyPage}}</code></li>
{{end}}</ul>
{{end}}<p class="label">The key is stored here, written once and never shown again. OpenCode reads it from a file the Bridge makes for each new workspace; keys you change reach new workspaces and, after a restart, running ones.</p>
</div>
<div class="card">
<h2>Secrets</h2>
<p class="label">A secret is write-only: it is never shown. Only a fingerprint, the time it was set and its expiry are shown.</p>
{{if .One.Secrets}}<div class="table-wrap" tabindex="0" role="region" aria-labelledby="pf-cap">
<table class="sessions">
<caption class="visually-hidden" id="pf-cap">Secrets of profile {{.One.Name}}</caption>
<thead><tr><th scope="col">Name</th><th scope="col">Fingerprint</th><th scope="col">Set at</th><th scope="col">Expires</th>{{if .Script}}<th scope="col">Change</th>{{end}}</tr></thead>
<tbody>
{{range .One.Secrets}}<tr data-secret="{{.Name}}"><td><code>{{.Name}}</code></td><td><code>{{.Fingerprint}}</code></td><td>{{.SetAt}}</td><td>{{if .Class}}<span class="{{.Class}}">{{.Expires}}</span>{{else}}{{.Expires}}{{end}}</td>{{if $.Script}}<td><button class="btn" type="button" data-delete="{{.Name}}" aria-label="Delete the secret {{.Name}}" hidden>Delete</button></td>{{end}}</tr>
{{end}}</tbody></table></div>
{{else}}<p>No secret is set.</p>{{end}}
{{if .Forms}}<form id="pf-secret" data-profile="{{.One.Name}}" data-secrets="{{.One.SecretNames}}" action="/profiles/{{.One.Name}}" method="post" class="pform">
<fieldset{{if .BlockedText}} disabled{{end}}>
<legend>Set or replace a secret</legend>
<div class="field"><label for="pf-sname">Secret name</label><input id="pf-sname" name="secret" maxlength="32" pattern="[a-z0-9_]{1,32}" required autocomplete="off" spellcheck="false" class="input"><p class="field-hint">a-z, 0-9 and _. A name that is already set is replaced.</p></div>
<div class="field"><label for="pf-svalue">Value</label><input id="pf-svalue" name="value" type="password" autocomplete="new-password" data-1p-ignore data-lpignore="true" data-bwignore="true" data-form-type="other" maxlength="1024" required spellcheck="false" class="input"><p class="field-hint">Sent once and never shown again; this page clears it as soon as you save.</p></div>
<div class="field"><label for="pf-sexp">Expires (optional)</label><input id="pf-sexp" name="expires" type="date" class="input"><p class="field-hint">The page warns when it is near.</p></div>
<p><button class="btn btn--primary" type="submit" id="pf-secret-go"{{if .BlockedText}} disabled{{else}} hidden{{end}}>Save the secret</button></p>
</fieldset>
</form>
{{end}}</div>
<div class="card">
<h2>Workspaces</h2>
{{if .One.Workspaces}}<div class="table-wrap" tabindex="0" role="region" aria-labelledby="pw-cap">
<table class="sessions">
<caption class="visually-hidden" id="pw-cap">Workspaces rendered from profile {{.One.Name}}</caption>
<thead><tr><th scope="col">Workspace</th><th scope="col">Version in use</th><th scope="col">Current</th><th scope="col">State</th></tr></thead>
<tbody>
{{range .One.Workspaces}}<tr data-workspace="{{.ID}}"><td><code>{{.ID}}</code></td><td>{{.Used}}</td><td>{{.Current}}</td><td>{{if .Stale}}<span class="chip chip--warn">stale: restart to apply</span>{{else}}current{{end}}</td></tr>
{{end}}</tbody></table></div>
{{else}}<p>No workspace uses this profile.</p>{{end}}
</div>
{{else}}<h1 id="h-main">Harness profiles</h1>
<div class="card">
<p class="label">A profile is a named set of defaults for new workspaces: a Claude model, a git identity, an OpenCode configuration and secrets. Secrets are write-only: they can be replaced or deleted, never read back.</p>
<div class="table-wrap" tabindex="0" role="region" aria-labelledby="pl-cap">
<table class="sessions">
<caption class="visually-hidden" id="pl-cap">Harness profiles</caption>
<thead><tr><th scope="col">Name</th><th scope="col">Description</th><th scope="col">Version</th><th scope="col">Secrets</th><th scope="col">Next expiry</th></tr></thead>
<tbody>
{{range .List}}<tr><td><a href="{{.Href}}">{{.Name}}</a></td><td>{{.Description}}</td><td>{{.Version}}</td><td>{{.Secrets}}</td><td>{{.Soonest}}</td></tr>
{{end}}</tbody></table></div>
</div>
{{if .BlockedText}}<div class="card" id="pf-blocked"><p class="label">Changes from the console are off in this deployment: {{.BlockedText}}.</p></div>
{{end}}{{if .GateText}}<p class="label" id="pf-gate">{{.GateText}}</p>
{{end}}{{if .Banner}}<div class="card" id="pf-expiry" role="region" aria-label="Secrets near their date"><p class="label">These secrets expire within 30 days or have expired:</p>
<ul>
{{range .Banner}}<li>{{if .Profile}}Profile <a href="{{.Href}}">{{.Profile}}</a>, secret{{else}}Secret{{end}} <code>{{.Secret}}</code> <span class="{{.Class}}">{{.Text}}</span></li>
{{end}}</ul>{{if .BannerMore}}<p class="label">{{.BannerMoreText}}</p>{{end}}</div>
{{end}}{{if .Forms}}<div class="card">
<form id="pf-create" data-version="0" action="/profiles" method="post" class="pform">
<fieldset{{if .BlockedText}} disabled{{end}}>
<legend>Create a profile</legend>
<div class="field"><label for="pf-name">Name</label><input id="pf-name" name="name" maxlength="32" pattern="[a-z0-9-]{1,32}" required autocomplete="off" spellcheck="false" class="input"><p class="field-hint">a-z, 0-9 and -. A workspace that names no profile gets the one called <code>default</code>.</p></div>
` + profFieldInputs + `
<p><button class="btn btn--primary" type="submit" id="pf-create-go"{{if .BlockedText}} disabled{{else}} hidden{{end}}>Create the profile</button></p>
</fieldset>
</form>
</div>
{{end}}{{end}}{{if .Forms}}<p class="label" id="pf-result" role="status" aria-live="polite"></p>
{{if .Script}}<noscript><p class="label">The forms need the page script.</p></noscript>
{{end}}{{end}}</section>
</main>
<script src="/` + scriptCore + `"></script>
{{if .Script}}<script src="/` + scriptProfiles + `"></script>
{{if .One}}<script src="/` + scriptConnections + `"></script>
{{end}}{{end}}</body>
</html>
`))

// profilesHandler serves GET /profiles; profileHandler serves GET /profiles/{name}.
// codeViewer is the name the device code is compared with: the operator of the request when the handler was built for the gate's socket, and nothing otherwise, so a request that
// did not come through that socket never matches a starter (fail closed).
func (d *dash) codeViewer(ctx context.Context) string {
	if !d.codeToStarter {
		return ""
	}
	return operatorFrom(ctx)
}

func (d *dash) profilesHandler(one bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := ""
		if one {
			name = strings.TrimPrefix(r.URL.Path, profilesPrefix)
			if !profileNameRe.MatchString(name) {
				http.NotFound(w, r)
				return
			}
		}
		v := profView{Title: "Harness profiles - Cirak", topBar: d.topBarFor(r.Context(), "profiles")}
		for _, x := range providerVendors {
			v.Vendors = append(v.Vendors, vendorRow(x))
		}
		status := http.StatusOK
		if d.profiles == nil {
			v.Note = "Harness profiles are not enabled on this Bridge (workspace.state_dir is not set)."
		} else if m, err := d.profiles.Profiles(r.Context()); err != nil {
			v.Note = "The profiles could not be read just now. Nothing was changed."
			status = http.StatusServiceUnavailable
		} else {
			v.BlockedText = ""
			if m.Blocked != "" {
				v.BlockedText = profileBlockedSentences[m.Blocked]
				if v.BlockedText == "" {
					v.BlockedText = profileBlockedSentences["owner_unknown"]
				}
			}
			v.Forms, v.Script = true, v.BlockedText == ""
			switch m.SecretsGate {
			case "open":
				v.GateText = "Secrets of a profile reach a workspace: workspace.profile_secrets is 1 (the profile secrets gate is open)."
			case "closed":
				v.GateText = "Secrets of a profile do not reach a workspace: workspace.profile_secrets is 0 (the profile secrets gate is closed). A workspace of a profile with a secret is refused."
			}
			now := m.Now
			if now.IsZero() {
				now = time.Now()
			}
			rows := m.Profiles
			if len(rows) > maxProfileRows {
				rows = rows[:maxProfileRows]
			}
			if one {
				for _, p := range rows {
					if p.Name != name {
						continue
					}
					o := &profOne{Name: p.Name, Description: p.Description, Model: p.Model, GitName: p.GitName, GitEmail: p.GitEmail, OpenCode: capText(p.OpenCode, 24<<10), Version: p.Version}
					for i, s := range p.Secrets {
						if i >= maxProfileSecret {
							break
						}
						exp, cls := expiryText(now, s.Expires)
						fp := s.Fingerprint
						if len(fp) != 8 {
							fp = "unknown"
						}
						o.Secrets = append(o.Secrets, profSecretRow{Name: s.Name, Fingerprint: fp, SetAt: s.SetAt.UTC().Format("2006-01-02 15:04 UTC"), Expires: exp, Class: cls})
						if !ocReservedRefs[s.Name] {
							o.RefNames = append(o.RefNames, s.Name)
						}
						if o.SecretNames != "" {
							o.SecretNames += " "
						}
						o.SecretNames += s.Name
					}
					for _, w := range p.Workspaces {
						if len(o.Workspaces) >= maxProfileWorkspaces {
							break
						}
						if !profileWorkspaceRe.MatchString(w.ID) || w.Version < 1 {
							continue
						}
						o.Workspaces = append(o.Workspaces, profWorkspaceRow{ID: w.ID, Used: w.Version, Current: p.Version, Stale: p.Version > w.Version})
					}
					o.Conn = connRows(p, m.Connect, now, m.GitHub, v.Script, d.codeViewer(r.Context()))
					v.Waiting = m.GitHub.State == "connecting" && m.GitHub.Profile == p.Name
					var more int
					o.Prov, more, o.ProvUnreadable = providerRows(p, now)
					if more > 0 {
						o.ProvMoreText = providerMoreText(more)
					}
					v.Banner, v.BannerMore = bannerLines([]ProfileRow{p}, now, false)
					v.One, v.Title = o, "Profile "+p.Name+" - Cirak"
				}
				if v.One == nil {
					http.NotFound(w, r)
					return
				}
			} else {
				for _, p := range rows {
					row := profListRow{Name: p.Name, Description: p.Description, Href: profilesPrefix + p.Name, Version: p.Version, Secrets: len(p.Secrets), Soonest: "none entered"}
					var soon time.Time
					for _, s := range p.Secrets {
						if !s.Expires.IsZero() && (soon.IsZero() || s.Expires.Before(soon)) {
							soon = s.Expires
						}
					}
					if t, _ := expiryText(now, soon); !soon.IsZero() {
						row.Soonest = t
					}
					v.List = append(v.List, row)
				}
				v.Banner, v.BannerMore = bannerLines(rows, now, true)
			}
		}
		if v.BannerMore > 0 {
			v.BannerMoreText = moreText(v.BannerMore)
		}
		var buf bytes.Buffer
		if profilesTemplate.Execute(&buf, v) != nil {
			http.Error(w, "page unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
	})
}

// capText bounds what the page prints of a string the source gave it.
func capText(s string, max int) string {
	if len(s) > max {
		for max > 0 && !utf8.RuneStart(s[max]) {
			max-- // never in the middle of a character
		}
		return s[:max]
	}
	return s
}
