package dashboard

import (
	"html/template"
	"strings"
	"time"
)

// PUB-3 part 2 (ADR-022 A3 section 14): the "Publishing" card of the console. On the list of projects: whether publishing is on, the write-only form of the token (with its expiry) and the
// operator's switch. On the page of one project: the project's switch, the explicit yes to a public repository, the last publishes and "Forget this branch". Every value is text through
// html/template and the script uses textContent only; nothing here reads a token, a path or a URL.

// PublishPage is what the console tells of publishing on this Bridge; nil on a Bridge where publishing is not configured (`publish.enabled`).
type PublishPage struct {
	OperatorOn      bool
	SameUser        bool // a program that runs agents may share the Bridge's user: switching on asks both statements (D155, D156)
	SameUserStated  bool
	TokenSet        bool
	TokenExpires    string // YYYY-MM-DD, "" when none was said
	TokenExpired    bool
	TokenNotRegular bool // a link, a directory or another kind of file is where the token file is: only removing it on the host helps
	TokenUnusable   bool // the file is there but the Bridge will not use it (its owner, mode or a link): saving the token again writes it afresh
	Problem         bool // the state could not be read: the card says so and offers no switch
}

// ProjectPublish is one project's publishing state; nil on a Bridge without publishing.
type ProjectPublish struct {
	On        bool
	PublicOK  bool
	Published []PublishedRow
	Problem   bool // the project's record could not be read
	// Merge (MRG-2) is "ask" when the project's merging from Chat is set to ask me each time ("" is off), MergeMethod its method, and Asks its last requests (the pending ones first).
	Merge, MergeMethod string
	Asks               []ProjectMergeAsk
}

// PublishedRow is one line of the last publishes.
type PublishedRow struct {
	Workspace, Agent, Commit, At string
	Branch                       string // D168: the branch on GitHub
	Pending                      bool
}

const (
	pubSaidText = "Publishing lets Chat publish an agent's branch to the project's own GitHub repository, as a branch the Bridge names itself (<type>/cirak-<workspace>, as <type>/cirak-<workspace>-<agent> when the workspace has several agents), and open a draft pull request for it when Chat asks; never main, never by force, and the merge stays yours. " +
		"A pushed branch runs the repository's CI before a person has read it: a repository whose CI holds secrets needs an environment with required reviewers at GitHub first. A public repository needs its own explicit yes, project by project."
	pubTokenText = "The publishing token is its own entry and never a profile's login. Paste a fine-grained token scoped to ONE repository, with Contents and Pull requests read and write and nothing else, and say when it expires. The value is never shown again, logged or sent back; the Bridge keeps it in its own file."
	pubGuardText = "A program that runs agents may run as the same user as this Bridge, and then it can read the token file. Switching on is allowed only when BOTH of these are true. The Bridge cannot check either of them. " +
		"An agent that reads the token can still write the other branches of that one repository."
	pubForgetText = "Forget this branch: the Bridge stops calling the branch its own. The branch on GitHub is not touched; delete it at GitHub yourself if you mean to publish under that name again, or the Bridge refuses the name."
	pubPublicText = "This repository is public, or I do not know: publish to it anyway. (A branch is read by everyone the moment it is pushed.)"
)

type pubListView struct {
	Intro, TokenIntro, GuardText string
	StateText, TokenText         string
	On, SameUser, ShowGuard      bool
	TokenSet                     bool
	FormOn                       bool
	Problem                      bool
}

type pubOneView struct {
	Intro, ForgetText, PublicText string
	StateText                     string
	On, PublicOK                  bool
	Rows                          []pubRowView
	Problem                       bool
	FormOn                        bool
	OperatorOn                    bool
	Merge                         *pubMergeView // MRG-2: merging from Chat; nil where publishing is off for the project
}

type pubRowView struct {
	Workspace, Agent, Commit, When string
	WhenISO                        string // RFC 3339 when the record's time is one: the reader's own zone is written by dashboard-time.js
	Branch                         string
	Pending                        bool
}

func pubListViewOf(p *PublishPage, formOn bool) *pubListView {
	if p == nil {
		return nil
	}
	v := &pubListView{Intro: pubSaidText, TokenIntro: pubTokenText, GuardText: pubGuardText, On: p.OperatorOn, SameUser: p.SameUser, TokenSet: p.TokenSet, FormOn: formOn && !p.Problem, Problem: p.Problem}
	v.ShowGuard = p.SameUser && !p.OperatorOn
	switch {
	case p.Problem:
		v.StateText = "The state of publishing could not be read just now. Nothing was changed."
	case p.OperatorOn:
		v.StateText = "Publishing is switched on for this Bridge. Each project has its own switch, off until you turn it on."
	default:
		v.StateText = "Publishing is switched off for this Bridge."
	}
	switch {
	case p.TokenNotRegular:
		v.TokenText = "Something that is not a plain file (a link, a directory) is where the token file belongs. The Bridge never writes through it: remove it on the host, then save the token here."
	case p.TokenUnusable:
		v.TokenText = "A token file is there but the Bridge will not use it (its owner, its permissions or a link are not as they must be). Save the token again below: that writes the file afresh."
	case p.TokenSet && p.TokenExpired:
		v.TokenText = "A token is set and it expired on " + capText(p.TokenExpires, 10) + ": GitHub no longer accepts it. Replace it."
	case p.TokenSet && p.TokenExpires != "":
		v.TokenText = "A token is set; it expires on " + capText(p.TokenExpires, 10) + "."
	case p.TokenSet:
		v.TokenText = "A token is set; no expiry was said."
	default:
		v.TokenText = "Not set up yet: no token is set. Enter it below (it is written, never shown); nothing can be published until you do."
	}
	return v
}

func pubOneViewOf(project string, p *ProjectPublish, op *PublishPage, formOn bool) *pubOneView {
	if p == nil || op == nil {
		return nil
	}
	v := &pubOneView{Intro: pubSaidText, ForgetText: pubForgetText, PublicText: pubPublicText, On: p.On, PublicOK: p.PublicOK, OperatorOn: op.OperatorOn, Problem: p.Problem,
		FormOn: formOn && !p.Problem && !op.Problem}
	v.Merge = pubMergeViewOf(project, p, v.FormOn, time.Now())
	if v.Merge != nil {
		v.Merge.PublicOK, v.Merge.ProjectName = p.PublicOK, project
	}
	switch {
	case p.On && !op.OperatorOn:
		v.StateText = "Publishing is switched on for this project, but it is off for the whole Bridge: nothing is published."
	case p.On:
		v.StateText = "Publishing is switched on for this project."
	default:
		v.StateText = "Publishing is switched off for this project."
	}
	n := 0
	for _, r := range p.Published {
		if n == maxPublishedShown || !agentNameOK(r.Agent) || !agentNameOK(r.Workspace) {
			continue
		}
		n++
		v.Rows = append(v.Rows, pubRowView{Workspace: r.Workspace, Agent: r.Agent, Commit: capHex(r.Commit), When: publishTime(r.At), WhenISO: publishISO(r.At), Branch: capText(r.Branch, 80), Pending: r.Pending})
	}
	return v
}

const maxPublishedShown = 20

func agentNameOK(s string) bool {
	if s == "" || len(s) > 32 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

func capHex(s string) string {
	if len(s) > 12 {
		s = s[:12]
	}
	for i := 0; i < len(s); i++ {
		if !(s[i] >= '0' && s[i] <= '9' || s[i] >= 'a' && s[i] <= 'f') {
			return ""
		}
	}
	return s
}

func init() {
	template.Must(projectsTemplate.Parse(pubTemplates))
}

// pubTemplates is parsed into the page template: "pubListCard" and "pubOneCard".
var pubTemplates = strings.Join([]string{
	`{{define "pubListCard"}}{{with .Pub}}<div class="card" id="pub-card">
<h2>Publishing</h2>
<p class="label">{{.Intro}}</p>
<p id="pub-state">{{.StateText}}</p>
<p id="pub-token-state">{{.TokenText}}</p>
{{if .FormOn}}<form id="pub-token-form" class="pform" action="/publish/token" method="post">
<fieldset>
<legend>The publishing token (write-only)</legend>
<p class="label">{{.TokenIntro}}</p>
<div class="field"><label for="pub-token">Fine-grained token</label><input id="pub-token" name="value" type="password" autocomplete="off" spellcheck="false" class="input"></div>
<div class="field"><label for="pub-expires">Expires on (YYYY-MM-DD)</label><input id="pub-expires" name="expires" type="text" inputmode="numeric" placeholder="2027-01-31" autocomplete="off" class="input"></div>
<p><button class="btn btn--primary" type="submit" id="pub-token-go" hidden>Save the token</button>{{if .TokenSet}} <button class="btn" type="button" id="pub-token-clear" hidden>Remove the token</button>{{end}}</p>
</fieldset>
</form>
<form id="pub-op-form" class="pform" action="/publish/switch" method="post" data-on="{{if .On}}1{{else}}0{{end}}">
<fieldset>
<legend>{{if .On}}Publishing is on{{else}}Publishing is off{{end}}</legend>
{{if .ShowGuard}}<p class="label">{{.GuardText}}</p>
<div class="field"><label><input id="pub-one-repo" type="checkbox"> The token is a fine-grained token scoped to one repository.</label></div>
<div class="field"><label><input id="pub-ruleset" type="checkbox"> <code>main</code> of that repository is protected by a ruleset.</label></div>
{{end}}<p><button class="btn btn--primary" type="submit" id="pub-op-go" hidden>{{if .On}}Switch publishing off{{else}}Switch publishing on{{end}}</button></p>
</fieldset>
</form>
<p class="label" id="pub-result" role="status" aria-live="polite"></p>
<noscript><p class="label">The forms need the page script.</p></noscript>
{{else}}<p class="label">{{if .Problem}}Nothing can be changed until the state is readable.{{else}}Changing publishing from the console is not switched on (console.projects_socket).{{end}}</p>
{{end}}</div>
{{else}}<div class="card"><h2>Publishing</h2><p class="label">Publishing is not switched on for this Bridge (publish.enabled).</p></div>
{{end}}{{end}}`,
	`{{define "pubMergeCard"}}{{with .Merge}}<h3 id="pub-merge-h">Merging pull requests from Chat</h3>
<p class="label">{{.Setting}}</p>
{{if .Pending}}<ul class="needs" aria-label="Requests that wait for your yes">
{{range .Pending}}<li class="need">{{if .Face}}<img class="face" src="{{.Face}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<div class="need-body"><h4 class="need-title">{{.Title}}</h4><p class="need-sub">{{.Sub}}</p><p class="need-acts"><button class="btn btn--primary" type="button" data-merge="merge" data-project="{{.Project}}" data-request="{{.Request}}" hidden>Merge</button> <button class="btn" type="button" data-merge="decline" data-project="{{.Project}}" data-request="{{.Request}}" hidden>Decline</button> <a class="btn" href="{{.SeeHref}}" rel="noopener noreferrer">See {{.FilesText}}</a> <span class="label">Commit <code>{{.Commit}}</code></span></p><p class="label" role="status" aria-live="polite" data-merge-result></p></div></li>
{{end}}</ul>
{{end}}{{if .FormOn}}<form id="pub-merge-form" class="pform" data-project="{{.ProjectName}}" data-public="{{if .PublicOK}}1{{else}}0{{end}}" action="/projects/{{.ProjectName}}/publish" method="post">
<fieldset>
<legend>Merging from Chat is {{if .Ask}}set to ask you each time{{else}}off{{end}}</legend>
<div class="field"><label><input type="radio" name="pub-merge" value="off"{{if not .Ask}} checked{{end}}> Off</label></div>
<div class="field"><label><input type="radio" name="pub-merge" value="ask"{{if .Ask}} checked{{end}}> Ask me each time</label></div>
<div class="field"><label for="pub-merge-method">Way of merging</label> <select id="pub-merge-method" class="input"><option value="squash"{{if eq .Method "squash"}} selected{{end}}>Squash (one commit)</option><option value="merge"{{if eq .Method "merge"}} selected{{end}}>Merge commit</option><option value="rebase"{{if eq .Method "rebase"}} selected{{end}}>Rebase</option></select></div>
<p class="label">{{.Before}}</p>
<p class="label">{{.Stolen}}</p>
<p class="label">{{.Cannot}}</p>
<p><button class="btn btn--primary" type="submit" id="pub-merge-go" hidden>Save</button></p>
</fieldset>
<p class="label" id="pub-merge-result" role="status" aria-live="polite"></p>
</form>
{{end}}{{if .Done}}<h4>Last requests</h4>
<ul class="srows" aria-label="Last requests to merge">
{{range .Done}}<li><span class="srow"><span class="sname">{{.Title}}</span><span class="sval">{{.State}}{{if .When}} · <time datetime="{{.WhenISO}}">{{.When}}</time>{{end}}</span></span></li>
{{end}}</ul>
{{end}}{{end}}{{end}}`,
	`{{define "pubOneCard"}}{{with .OnePub}}<div class="card" id="pub-card">
<h2>Publishing</h2>
<p id="pub-state">{{.StateText}}</p>
<details class="rest"><summary>How publishing works</summary><p class="label">{{.Intro}}</p><p class="label">{{.ForgetText}}</p></details>
{{if .FormOn}}<form id="pub-proj-form" class="pform" data-project="{{$.One.Name}}" data-on="{{if .On}}1{{else}}0{{end}}" action="/projects/{{$.One.Name}}/publish" method="post">
<fieldset>
<legend>{{if .On}}Publishing is on for this project{{else}}Publishing is off for this project{{end}}</legend>
{{if not .On}}<div class="field"><label><input id="pub-public" type="checkbox"> {{.PublicText}}</label></div>
{{end}}<p><button class="btn btn--primary" type="submit" id="pub-proj-go" hidden>{{if .On}}Switch publishing off for this project{{else}}Switch publishing on for this project{{end}}</button></p>
</fieldset>
</form>
{{else}}<p class="label">{{if .Problem}}Nothing can be changed until the state is readable.{{else}}Changing publishing from the console is not switched on (console.projects_socket).{{end}}</p>
{{end}}{{template "pubMergeCard" .}}<h3>Last publishes</h3>
{{if .Problem}}<p class="label">The record of this project's publications could not be read just now.</p>
{{else if .Rows}}<ul class="prows" aria-label="Last publishes">
{{range $i, $r := .Rows}}<li class="prow"><span class="prow-top"><span class="sname">{{$r.Agent}} in {{$r.Workspace}}</span><span class="sval">{{if $r.WhenISO}}<time datetime="{{$r.WhenISO}}" data-loc="dt">{{$r.When}}</time>{{else}}{{$r.When}}{{end}}</span></span>
<span class="prow-sub label"><code>{{$r.Branch}}</code> · {{$r.Commit}}{{if $r.Pending}} (push not confirmed){{end}}</span>
{{if $.OnePub.FormOn}}<span class="prow-act"><button class="btn" type="button" id="pub-forget-{{$i}}" data-ws="{{$r.Workspace}}" data-agent="{{$r.Agent}}" hidden>Forget this branch</button></span>{{end}}</li>
{{end}}</ul>
{{else}}<p class="label">Nothing was published for this project yet.</p>
{{end}}<p class="label" id="pub-proj-result" role="status" aria-live="polite"></p>
</div>
{{else}}<div class="card"><h2>Publishing</h2><p class="label">Publishing is not switched on for this Bridge (publish.enabled).</p></div>
{{end}}{{end}}`,
}, "\n")

// publishISO is the record's time when it is an RFC 3339 time, so the page can write it in the reader's zone; "" for anything else.
func publishISO(at string) string {
	if t, err := time.Parse(time.RFC3339, at); err == nil {
		return t.UTC().Format(time.RFC3339)
	}
	return ""
}

// publishTime is the time as a person reads it without script: "2026-12-28 17:08 UTC" (CONSOLE-LIVE-27, item 5); text that is not a time is shown cut, as before.
func publishTime(at string) string {
	if t, err := time.Parse(time.RFC3339, at); err == nil {
		return t.UTC().Format("2006-01-02 15:04") + " UTC"
	}
	return capText(at, 25)
}

// hasTimes says a row of the last publishes carries a time the page script writes in the reader's zone.
func (v *pubOneView) hasTimes() bool {
	for _, r := range v.Rows {
		if r.WhenISO != "" {
			return true
		}
	}
	return false
}
