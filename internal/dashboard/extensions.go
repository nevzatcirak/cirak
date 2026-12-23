package dashboard

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"regexp"
	"strings"
)

// D85 item 4 (ADR-035 D81 amended, ADR-040 "As built"): the worker's extension page. The dashboard stays read-only: this page READS the approved and the
// observed names through a separate read-only interface and carries one inert button whose script POSTs to the console gate (never to this server, which
// refuses every method but GET and HEAD). Names only: never a path, a URL or a value.

// ExtensionsRow is one name as the page shows it. State is one of approved, new, denied, removed.
type ExtensionsRow struct {
	Kind  string // the kind word of the store: plugin or mcp
	Name  string
	State string
}

// ExtensionsModel is what a Source of the page returns for one worker.
type ExtensionsModel struct {
	Worker     string
	Account    bool // harness.claude.worker_account_extensions
	Seen       bool // a refused start has recorded an observed list
	Rows       []ExtensionsRow
	Digest     string // 64 hex: the approval is bound to exactly the names shown
	Approvable bool
	// Blocked is a closed word (same_user, owner_unknown) when the Bridge refuses console approval in this deployment: the page then offers no control.
	Blocked      string
	New, Removed int
}

// ExtensionsSource is the read-only reader of the page. Its method set is pinned by a test and carries no write method; Source is unchanged.
type ExtensionsSource interface {
	Extensions(ctx context.Context, worker string) (ExtensionsModel, error)
}

const (
	workersPrefix = "/workers/"
	// scriptExtensions is the one script of the extension page; no other page loads it.
	scriptExtensions = "dashboard-extensions.js"
	// maxExtensionRows bounds the table (the store holds at most 256 names per list).
	maxExtensionRows = 512
)

var (
	workerNameRe = regexp.MustCompile(`^[a-z0-9]{1,8}$`)
	digestRe     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	extStates    = map[string]string{"approved": "chip chip--ok", "new": "chip chip--warn", "denied": "chip chip--error", "removed": "chip chip--outline", "builtin": "chip chip--outline"}
)

// blockedSentences are the closed reasons the page gives; an unknown word gets the owner_unknown sentence (fail closed).
var blockedSentences = map[string]string{
	"same_user":     "the harness server runs as the same user as the Bridge, so a process of that user could answer the approval itself",
	"owner_unknown": "who runs the harness server could not be determined, so the approval is refused (fail closed)",
}

type extView struct {
	Worker, Title string
	Operator      string
	Label         string
	Note          string // a closed sentence when there is nothing to show
	Rows          []extViewRow
	Account, Seen bool
	Approvable    bool
	Digest        string
	New, Removed  int
	BlockedText   string // why the Bridge refuses console approval here (a closed sentence); empty when it does not
}

type extViewRow struct{ Kind, Name, State, Class string }

var extensionsTemplate = template.Must(template.New("ext").Parse(`<!doctype html>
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
<h1 id="h-main">Worker {{.Worker}}: extensions</h1>
<div class="card">
{{if .Note}}<div class="state"><h2>Nothing to show</h2><p>{{.Note}}</p></div>
{{else}}<p class="label">Account extensions are {{if .Account}}on{{else}}off{{end}} for this worker. {{if .Seen}}The list below is what the last refused start observed.{{else}}No refused start has been recorded.{{end}}</p>
{{if .Rows}}<div class="table-wrap" tabindex="0" role="region" aria-labelledby="h-cap">
<table class="sessions">
<caption class="visually-hidden" id="h-cap">Plugins and MCP servers of worker {{.Worker}}</caption>
<thead><tr><th scope="col">Kind</th><th scope="col">Name</th><th scope="col">State</th></tr></thead>
<tbody>
{{range .Rows}}<tr data-state="{{.State}}"><td>{{.Kind}}</td><td><code>{{.Name}}</code></td><td><span class="{{.Class}}">{{.State}}</span></td></tr>
{{end}}</tbody></table></div>
{{else}}<p>No plugin or MCP server is recorded.</p>{{end}}
<p class="label">A denied connector is listed and can never be approved. An approval writes exactly the names marked approved, builtin or new, and drops those marked removed. A builtin plugin needs no approval.</p>
{{if .BlockedText}}<p class="label">Approval from the console is off in this deployment: {{.BlockedText}}. Approve on the host with <code>cirak claude extensions approve {{.Worker}}</code>.</p>
{{else if .Approvable}}<p><button class="btn btn--primary" type="button" id="ext-approve" data-worker="{{.Worker}}" data-digest="{{.Digest}}" hidden>Approve the observed set ({{.New}} new, {{.Removed}} removed)</button>
<span class="label" id="ext-result" role="status"></span></p>
<noscript><p class="label">Approving from the console needs the page script. The host command <code>cirak claude extensions approve {{.Worker}}</code> does the same.</p></noscript>
{{else}}<p class="label">{{if not .Account}}Nothing to approve: harness.claude.worker_account_extensions is off.{{else if not .Seen}}Nothing to approve: no refused start has been recorded.{{else}}Nothing to approve: the approved set already matches.{{end}}</p>
{{end}}{{end}}
</div>
</section>
</main>
<script src="/` + scriptCore + `"></script>
{{if .Approvable}}<script src="/` + scriptExtensions + `"></script>
{{end}}</body>
</html>
`))

// extensionsHandler serves GET /workers/{name}/extensions.
func (d *dash) extensionsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, workersPrefix)
		if rest == "add" {
			d.workerAddHandler("").ServeHTTP(w, r)
			return
		}
		if job, ok := strings.CutPrefix(rest, "add/"); ok && workerNameRe.MatchString(job) { // a worker named add keeps its /extensions page
			d.workerAddHandler(job).ServeHTTP(w, r)
			return
		}
		name, tail, ok := strings.Cut(rest, "/")
		if !ok || tail != "extensions" || !workerNameRe.MatchString(name) {
			http.NotFound(w, r)
			return
		}
		v := extView{Worker: name, Title: "Worker " + name + " extensions - Cirak", Operator: operatorFrom(r.Context()), Label: d.label}
		status := http.StatusOK
		if d.extensions == nil {
			v.Note = "The worker extension view is not enabled on this Bridge."
		} else if m, err := d.extensions.Extensions(r.Context(), name); err != nil {
			v.Note = "The approved or observed list of this worker could not be read just now. Nothing was changed."
			status = http.StatusServiceUnavailable
		} else {
			v.Account, v.Seen, v.New, v.Removed = m.Account, m.Seen, m.New, m.Removed
			rows := m.Rows
			if len(rows) > maxExtensionRows {
				rows = rows[:maxExtensionRows]
			}
			for _, row := range rows {
				cls, known := extStates[row.State]
				if !known {
					continue
				}
				v.Rows = append(v.Rows, extViewRow{Kind: row.Kind, Name: row.Name, State: row.State, Class: cls})
			}
			// the approve control only exists for a complete, well-formed model: a digest that is not 64 hex, or a list cut short, offers no approve
			v.Approvable = m.Approvable && digestRe.MatchString(m.Digest) && len(m.Rows) <= maxExtensionRows
			v.Digest = m.Digest
			if m.Blocked != "" {
				// ADR-040 3.1: a same-user deployment (or one whose owner cannot be determined) shows the request and the reason, and offers no approve
				v.Approvable, v.Digest, v.BlockedText = false, "", blockedSentences[m.Blocked]
				if v.BlockedText == "" {
					v.BlockedText = blockedSentences["owner_unknown"]
				}
			}
		}
		var buf bytes.Buffer
		if extensionsTemplate.Execute(&buf, v) != nil {
			http.Error(w, "page unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
	})
}
