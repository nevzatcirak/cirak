package dashboard

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// D91 (task #1448, ADR-031/040 amendment): the add-worker page. The dashboard stays read-only: the page READS the state of one add through a read-only interface
// and carries one form whose script POSTs to the console gate (never to this server, which refuses every method but GET and HEAD). Where the Bridge refuses the
// action (same user, owner unknown, socket not set) the page says why and shows the links and the command instead (the fallback of D91).

// WorkerAddJob is the recorded state of one add. Phase is one of running, restart_pending, restarting, done, rolled_back, failed; Reason is a closed word.
type WorkerAddJob struct {
	Name, Repo, Phase, Reason string
	Started, Updated          time.Time
	ClaudeOK, GitHubOK        bool
	GitHubURL, ClaudeCommand  string
}

// WorkerAddModel is what a source returns for the page. Blocked is a closed word (same_user, workers_same_user, owner_unknown, not_enabled) when the Bridge refuses the console
// action in this deployment; the page then offers no control.
type WorkerAddModel struct {
	Blocked string
	Job     *WorkerAddJob
}

// WorkerAddSource is the read-only reader of the page; name "" asks for no job. Its method set is pinned by a test and carries no write method.
type WorkerAddSource interface {
	WorkerAdd(ctx context.Context, name string) (WorkerAddModel, error)
}

// tokenPrefix is where a recorded GitHub link must start to be shown (anything else is dropped: the page never renders a link the Bridge did not build).
const tokenPrefix = "https://github.com/settings/personal-access-tokens/new?"

// genericTokenURL is the fallback link: the documented query parameters only (name, description, expires_in and the three permissions of D79); the repository
// cannot be prefilled, so the page says which one to select.
const genericTokenURL = tokenPrefix + "name=cirak-worker&description=Cirak+worker+token&expires_in=30&contents=write&pull_requests=write&metadata=read"

var (
	workerAddBlocked = map[string]string{
		"same_user":         blockedSentences["same_user"],
		"workers_same_user": "the Claude workers run as the same user as the Bridge, so a process of that user could answer the request itself",
		"owner_unknown":     blockedSentences["owner_unknown"],
		"not_enabled":       "console.workers_socket is not set on this Bridge, or this Bridge is read-only",
	}
	workerAddPhases = map[string]string{
		"running":         "Adding the worker: the clone, the directories and the config.",
		"restart_pending": "The config is written. The restart is pending.",
		"restarting":      "The restart was requested. The Bridge that starts checks the worker.",
		"done":            "Done. The restarted Bridge passed the worker checks.",
		"rolled_back":     "The restart or the check failed. The config was restored.",
		"failed":          "Stopped. The worker was not added.",
	}
	workerAddReasons = map[string]string{
		"add_failed": "the add command stopped (run it on the host to see why)", "restart_failed": "the restart could not be requested", "health_failed": "the worker checks of the doctor refused",
		"rollback_failed": "the config could not be restored: check it by hand", "config_unusable": "the configuration could not be read", "store_unusable": "the job record could not be written",
		"interrupted": "the job was left unfinished",
	}
	tokenURLRe = regexp.MustCompile(`^` + regexp.QuoteMeta(tokenPrefix) + `[A-Za-z0-9_.%+=&-]{1,1000}$`)
	repoShape  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)
)

type workerAddView struct {
	Title, Operator, Label string
	Note                   string
	BlockedText            string
	Enabled                bool
	Job                    *workerAddJobView
	Refresh                bool
	GenericURL             string
}

type workerAddJobView struct {
	Name, Repo, PhaseText, ReasonText, Phase string
	ClaudeOK, GitHubOK                       bool
	GitHubURL, ClaudeCommand                 string
}

var workerAddTemplate = template.Must(template.New("wadd").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
{{if .Refresh}}<meta http-equiv="refresh" content="5">
{{end}}<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">
<script src="/theme.js"></script>
</head>
<body>
<a class="skip" href="#content">Skip to content</a>
<header class="topbar"><div class="wrap bar">
<span class="brand">Cirak</span>
<details class="menu" id="menu" open data-narrow="60rem"><summary>Menu</summary><div class="menu-body"><nav aria-label="Main"><ul>
<li><a href="/">Overview</a></li>
<li><a href="/sessions">Sessions</a></li>
<li><a href="/audit">Audit</a></li>
<li><a href="/health">Health</a></li>
</ul></nav>
<div class="menu-extra">
{{if .Operator}}<span class="label" id="operator">{{.Operator}}</span>
{{end}}{{if .Label}}<span class="label" id="instance">{{.Label}}</span>
{{end}}<button class="btn" type="button" id="theme" title="Switch between the dark and the light theme" hidden>Theme</button>
</div></div></details>
</div></header>
<main id="content" tabindex="-1" class="wrap">
<section aria-labelledby="h-main" class="cards">
<h1 id="h-main">Add a worker</h1>
<div class="card">
{{if .Note}}<div class="state"><h2>Nothing to show</h2><p>{{.Note}}</p></div>
{{else}}
{{if .Job}}<h2>Worker {{.Job.Name}}</h2>
<p id="wk-phase" data-phase="{{.Job.Phase}}">{{.Job.PhaseText}}{{if .Job.ReasonText}} Reason: {{.Job.ReasonText}}.{{end}}</p>
<ul>
<li>Repository <code>{{.Job.Repo}}</code></li>
<li>Claude login: {{if .Job.ClaudeOK}}logged in{{else}}not logged in{{end}}</li>
<li>GitHub login: {{if .Job.GitHubOK}}logged in{{else}}not logged in{{end}}</li>
</ul>
{{if or (not .Job.ClaudeOK) (not .Job.GitHubOK)}}<h3>Open these to finish the logins</h3>
<ul>
{{if not .Job.GitHubOK}}{{if .Job.GitHubURL}}<li>GitHub: <a href="{{.Job.GitHubURL}}" rel="noopener noreferrer">create the fine-grained token</a>. Under Repository access select only <code>{{.Job.Repo}}</code>. Then run <code>gh auth login --with-token</code> for this worker on the host.</li>
{{end}}{{end}}{{if not .Job.ClaudeOK}}{{if .Job.ClaudeCommand}}<li>Claude: run <code>{{.Job.ClaudeCommand}}</code> on the host.</li>
{{end}}{{end}}</ul>
{{end}}{{end}}
{{if .Enabled}}<form id="wk-form" action="/workers/add" method="get">
<p><label>Worker name <input id="wk-name" name="name" maxlength="8" size="10" required pattern="[a-z0-9]{1,8}" autocomplete="off"></label></p>
<p><label>Repository <input id="wk-repo" name="repo" maxlength="140" size="30" required placeholder="owner/repo" autocomplete="off"></label></p>
<p><label>Reuse the GitHub login of worker (optional) <input id="wk-from" name="from" maxlength="8" size="10" pattern="[a-z0-9]{1,8}" autocomplete="off"></label></p>
<p class="label">Reusing a login means both workers share ONE token: its expiry, revocation and repository scope are the source's (D79 says one token per worker and repository).</p>
<p><button class="btn btn--primary" type="button" id="wk-add" hidden>Add the worker</button> <span class="label" id="wk-result" role="status"></span></p>
</form>
<noscript><p class="label">Adding from the console needs the page script. The host command <code>cirak worker add NAME --repo OWNER/REPO</code> does the same.</p></noscript>
<p class="label">The Bridge adds the worker in the background, writes the config, then restarts through the restart path and checks the worker. If the restart or the check fails the config is restored. This page refreshes while it runs.</p>
{{else}}<h2>Adding from the console is off here</h2>
<p class="label">{{.BlockedText}}.</p>
<p>On the host: <code>cirak worker add NAME --repo OWNER/REPO</code> prints the same links and waits for the logins. The GitHub token page, prefilled with the documented parameters: <a href="{{.GenericURL}}" rel="noopener noreferrer">create the fine-grained token</a> (select only the worker's repository; contents and pull requests read-write, metadata read, 30 days). The Claude login is <code>CLAUDE_CONFIG_DIR=&lt;worker dir&gt; claude auth login</code>.</p>
{{end}}{{end}}
</div>
</section>
</main>
<script src="/` + scriptCore + `"></script>
{{if .Enabled}}<script src="/` + scriptExtensions + `"></script>
{{end}}</body>
</html>
`))

// workerAddHandler serves GET /workers/add and GET /workers/add/{name}.
func (d *dash) workerAddHandler(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := workerAddView{Title: "Add a worker - Cirak", Operator: operatorFrom(r.Context()), Label: d.label, GenericURL: genericTokenURL}
		status := http.StatusOK
		if d.workerAdd == nil {
			v.Note = "Adding a worker from the console is not enabled on this Bridge."
		} else if m, err := d.workerAdd.WorkerAdd(r.Context(), name); err != nil {
			v.Note = "The state of this worker could not be read just now. Nothing was changed."
			status = http.StatusServiceUnavailable
		} else {
			v.Enabled = m.Blocked == ""
			if !v.Enabled {
				if v.BlockedText = workerAddBlocked[m.Blocked]; v.BlockedText == "" {
					v.BlockedText = workerAddBlocked["owner_unknown"] // an unknown word fails closed
				}
			}
			if j := m.Job; j != nil && workerNameRe.MatchString(j.Name) && j.Name == name && repoShape.MatchString(j.Repo) {
				if phase, ok := workerAddPhases[j.Phase]; ok {
					jv := &workerAddJobView{Name: j.Name, Repo: j.Repo, Phase: j.Phase, PhaseText: phase, ReasonText: workerAddReasons[j.Reason], ClaudeOK: j.ClaudeOK, GitHubOK: j.GitHubOK}
					if tokenURLRe.MatchString(j.GitHubURL) {
						jv.GitHubURL = j.GitHubURL
					}
					jv.ClaudeCommand = elideClaudeCommand(j.ClaudeCommand)
					v.Job = jv
					v.Refresh = j.Phase == "running" || j.Phase == "restart_pending" || j.Phase == "restarting"
				}
			}
			if name != "" && v.Job == nil {
				v.Note = "No add is recorded for this worker."
			}
		}
		var buf bytes.Buffer
		if workerAddTemplate.Execute(&buf, v) != nil {
			http.Error(w, "page unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
	})
}

// claudeCommandRe is the one shape the Bridge builds (shq quotes a word only when it needs it): CLAUDE_CONFIG_DIR=<dir> <claude> auth login.
var claudeCommandRe = regexp.MustCompile(`^CLAUDE_CONFIG_DIR=(?:'[^'\n\r]{1,400}'|[^\s']{1,400}) (?:'([^'\n\r]{1,400})'|([^\s']{1,400})) auth login$`)

// elideClaudeCommand is the login command without the host paths (C P3-6): the worker's directory becomes a word and the claude binary its base name. A command of any
// other shape is not shown at all.
func elideClaudeCommand(cmd string) string {
	m := claudeCommandRe.FindStringSubmatch(cmd)
	if m == nil {
		return ""
	}
	bin := m[1] + m[2]
	if i := strings.LastIndexByte(bin, '/'); i >= 0 {
		bin = bin[i+1:]
	}
	if bin == "" || !regexp.MustCompile(`^[A-Za-z0-9._-]+$`).MatchString(bin) {
		return ""
	}
	return "CLAUDE_CONFIG_DIR=<worker directory> " + bin + " auth login"
}
