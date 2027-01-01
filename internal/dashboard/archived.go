package dashboard

import (
	"bytes"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ARCHIVE-DOWNLOAD (task #2723, D213, D214): the archived agents, as G-Archived and G-Archived-One draw them, and the download of one agent's work. Read-only: the list, the page of one and one GET
// that sends a tar. The source is the Bridge's own record of the archives (internal/archives); the page and the download name an archive by its id (12 hex digits) and by nothing else, so no
// path, stamp or name of a request ever reaches a file system. Without the source the routes answer 404.

const (
	archivedRoute  = "/archived"
	archivedPrefix = "/archived/"
	// archivedWrite is how long one download may take to be written: an export is bounded by artifact_max_bytes and the connection's own write deadline is 30 seconds.
	archivedWrite = 15 * time.Minute
)

var archivedIDRe = regexp.MustCompile(`^[0-9a-f]{12}$`)

// ArchivedRow is one archived agent. Every string is a short cleaned name or text the page re-checks; no path.
type ArchivedRow struct {
	ID        string
	Project   string
	Workspace string // the workspace's name in its project
	Agent     string
	At        time.Time
	Bytes     int64
	Files     int
	LastJob   string
	Branch    string
	OnGitHub  bool // the commit that was published for the agent was the agent's HEAD at the archive
	// Kind is "agent" (or ""), "workspace" (removed with its export), "project" (removed with its copy) or "unreadable" (a folder whose manifest cannot be read: named, never sent or deleted).
	Kind        string
	WorkspaceID string // of a workspace archive and of an unreadable folder of one
}

// ArchivedSend is a verified archive ready to be sent, with the one download slot held until Close.
type ArchivedSend interface {
	Name() string
	Size() int64
	Send(w io.Writer) error
	Close()
}

// The closed refusals of a download.
var (
	ErrArchivedBusy       = errors.New("dashboard: a download is running")
	ErrArchivedUnverified = errors.New("dashboard: the archive does not verify")
	ErrArchivedTooBig     = errors.New("dashboard: the archive is over the bound")
	ErrArchivedBroken     = errors.New("dashboard: a file of the archive changed while it was read")
)

// ArchivesSource is the read-only reader of the archived agents. It has no method that changes or removes anything. Nil: the routes answer 404.
type ArchivesSource interface {
	// Archived lists the archives, newest first; unreadable counts the records that could not be read (their archives are not listed).
	Archived() (rows []ArchivedRow, unreadable int, err error)
	// ArchivedOne is the archive of an id; false for an unknown id.
	ArchivedOne(id string) (ArchivedRow, bool)
	// ArchivedDownload verifies the archive and takes the download slot; the errors are the Err* values above.
	ArchivedDownload(id string) (ArchivedSend, error)
	// ArchivedPolicy is the days an archive is kept before the Bridge deletes it by itself (0, 90 or 365; 0 is never).
	ArchivedPolicy() (int, error)
	// ArchivedAlso is which kinds besides agents "Delete by itself" covers (1 workspaces, 2 projects, 3 both): the person chose them once.
	ArchivedAlso() (int, error)
}

type archivedView struct {
	Title string
	topBar
	Rows       []archivedRowView
	Note       string
	Summary    string
	Unreadable string
	One        *archivedRowView
	Policy     bool // the page shows the "Delete by itself" choice
	Keep       int
	AlsoWs     bool // "Delete by itself" also covers workspaces removed with their export
	AlsoPr     bool // ... and projects removed with their copy
}

type archivedRowView struct {
	ID, Href, Name, Project, When, WhenISO, Job, Branch, Size, Where string
	Kind, KindWord                                                   string // the closed kind and what a person reads for it
	Agent                                                            bool   // an agent's archive: it has a project, a last job and a branch to show
	Sendable                                                         bool   // false for a folder that cannot be read: no download, no delete
}

func archivedViewOf(r ArchivedRow) archivedRowView {
	v := archivedRowView{ID: r.ID, Href: archivedPrefix + r.ID, Name: displayName(r.Agent), Project: capText(r.Project, 64), Where: capText(r.Workspace, 64), Size: archivedSize(r.Bytes), Job: capText(r.LastJob, 80)}
	v.Kind, v.KindWord, v.Agent, v.Sendable = "agent", "Agent", true, true
	switch r.Kind {
	case "workspace":
		v.Kind, v.KindWord, v.Agent = "workspace", "Workspace removed with its export", false
		v.Name, v.Project, v.Where = "A removed workspace", "", capText(r.WorkspaceID, 40)
	case "project":
		v.Kind, v.KindWord, v.Agent = "project", "Project removed with its copy", false
		v.Name, v.Where = capText(r.Project, 64), ""
	case "unreadable":
		v.Kind, v.KindWord, v.Agent, v.Sendable = "unreadable", "Folder that cannot be read", false, false
		v.Name = "A folder that cannot be read"
		if r.WorkspaceID != "" {
			v.Where = capText(r.WorkspaceID, 40)
		} else {
			v.Where, v.Project = "", ""
			v.Where = "projects/" + capText(r.Project, 64)
		}
	}
	if !r.At.IsZero() {
		v.When, v.WhenISO = r.At.UTC().Format("2 Jan 2006, 15:04 UTC"), r.At.UTC().Format(time.RFC3339)
	}
	switch {
	case r.Branch == "":
	case r.OnGitHub:
		v.Branch = capText(r.Branch, 80) + ", on GitHub"
	default:
		v.Branch = capText(r.Branch, 80) + ", not on GitHub"
	}
	return v
}

// archivedSize says a size the way a person does: "2 MB", at least "1 KB".
func archivedSize(n int64) string {
	switch {
	case n >= 1<<20:
		return strconv.FormatInt((n+(1<<20)/2)>>20, 10) + " MB"
	case n >= 1<<10:
		return strconv.FormatInt((n+(1<<10)/2)>>10, 10) + " KB"
	}
	return "1 KB"
}

func (d *dash) archivedListHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.archives == nil || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		v := archivedView{Title: "Archives - Cirak", topBar: d.topBarIn(r.Context(), "", archivedRoute)}
		status := http.StatusOK
		rows, bad, err := d.archives.Archived()
		switch {
		case err != nil:
			v.Note, status = "The archived agents could not be read just now. Nothing was changed.", http.StatusServiceUnavailable
		default:
			var total int64
			for _, a := range rows {
				v.Rows = append(v.Rows, archivedViewOf(a))
				total += a.Bytes
			}
			switch len(rows) {
			case 0:
				v.Note = "Nothing is archived."
			case 1:
				v.Summary = "1 archive, " + archivedSize(total) + " on this server."
			default:
				v.Summary = strconv.Itoa(len(rows)) + " archives, " + archivedSize(total) + " on this server."
			}
			if days, perr := d.archives.ArchivedPolicy(); perr == nil {
				v.Policy, v.Keep = true, days
				if also, aerr := d.archives.ArchivedAlso(); aerr == nil {
					v.AlsoWs, v.AlsoPr = also&1 != 0, also&2 != 0
				}
			}
			if bad > 0 {
				v.Unreadable = "A record of archives could not be read, so some archives are not listed."
			}
		}
		archivedWritePage(w, status, archivedListTemplate, v)
	})
}

func archivedWritePage(w http.ResponseWriter, status int, t *template.Template, v archivedView) {
	var buf bytes.Buffer
	if t.Execute(&buf, v) != nil {
		http.Error(w, "page unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// archivedHandler serves /archived/<id> (the page) and /archived/<id>/download (the tar).
func (d *dash) archivedHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.archives == nil || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, archivedPrefix)
		id, tail, _ := strings.Cut(rest, "/")
		if !archivedIDRe.MatchString(id) || (tail != "" && tail != "download") {
			http.NotFound(w, r)
			return
		}
		row, ok := d.archives.ArchivedOne(id)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if tail == "download" {
			d.archivedDownload(w, r, row)
			return
		}
		v := archivedView{Title: archivedViewOf(row).Name + " archived - Cirak", topBar: d.topBarFor(r.Context(), "")}
		one := archivedViewOf(row)
		v.One = &one
		archivedWritePage(w, http.StatusOK, archivedOneTemplate, v)
	})
}

func (d *dash) archivedDownload(w http.ResponseWriter, r *http.Request, row ArchivedRow) {
	line := func(outcome string) {
		slog.Info("archive download", "event", "archive_download", "archive", row.ID, "agent", row.Agent, "bytes", row.Bytes, "outcome", outcome)
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	s, err := d.archives.ArchivedDownload(row.ID)
	switch {
	case errors.Is(err, ErrArchivedBusy):
		line("refused:busy")
		h.Set("Retry-After", "5")
		http.Error(w, "A download is running. Try again in a moment.", http.StatusTooManyRequests)
		return
	case errors.Is(err, ErrArchivedTooBig):
		line("refused:too_big")
		http.Error(w, "This archive is over the size the Bridge sends.", http.StatusRequestEntityTooLarge)
		return
	case err != nil:
		line("refused:unverified")
		http.Error(w, "This archive does not verify, so it is not sent.", http.StatusConflict)
		return
	}
	defer s.Close()
	h.Set("Content-Type", "application/x-tar")
	h.Set("Content-Disposition", `attachment; filename="`+s.Name()+`"`)
	h.Set("Content-Length", strconv.FormatInt(s.Size(), 10))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(archivedWrite)) // an export may take longer than the connection's own 30 seconds
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		line("head")
		return
	}
	if err := s.Send(w); err != nil {
		line("broken")
		panic(http.ErrAbortHandler) // the length was promised: the connection ends short, the client never takes the stream for a whole file
	}
	line("sent")
}

var archivedListTemplate = template.Must(template.New("archived").Funcs(langFuncs).Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">
<script src="/theme.js"></script>
<link rel="stylesheet" href="/look.css">
</head>
<body>
<a class="skip" href="#content">{{t .Lang "frame.skip"}}</a>
` + siteHeader + sideOpen + `<main id="content" tabindex="-1" class="wrap"{{with .ContentEN}} lang="{{.}}"{{end}}>
<section aria-labelledby="h-main" class="cards">
<h1 id="h-main">Archives</h1>
{{if .Note}}<p class="label">{{.Note}}</p>{{end}}{{if .Summary}}<p class="label">{{.Summary}}</p>{{end}}{{if .Unreadable}}<p class="label">{{.Unreadable}}</p>{{end}}
{{if .Policy}}<h2>Delete by itself</h2>
<p class="label">The Bridge can delete an archive for you once it is old. You are told on Home a week before. It covers archived agents; the two kinds below only when you tick them.</p>
<p><select id="arc-keep" aria-label="Delete by itself"><option value="0"{{if eq .Keep 0}} selected{{end}}>Never</option><option value="90"{{if eq .Keep 90}} selected{{end}}>After 90 days</option><option value="365"{{if eq .Keep 365}} selected{{end}}>After a year</option></select> <button class="btn" type="button" id="arc-keep-save">Save</button></p>
<p><label><input type="checkbox" id="arc-also-ws"{{if .AlsoWs}} checked{{end}}> Also workspaces removed with their export</label><br><label><input type="checkbox" id="arc-also-pr"{{if .AlsoPr}} checked{{end}}> Also projects removed with their copy</label></p>
<p class="label" id="arc-keep-out" role="status"></p>
{{end}}<ul class="srows">{{range .Rows}}<li><a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}<span class="sub">{{.KindWord}}{{if .Project}}. {{.Project}}{{end}}{{if .Where}}{{if not .Agent}}. {{.Where}}{{end}}{{end}}{{if .Job}}. {{.Job}}{{end}}</span></span><span class="sval"><time datetime="{{.WhenISO}}">{{.When}}</time></span></a></li>
{{end}}</ul>
</section>
</main>` + sideClose + `
{{if .Policy}}<script src="/` + scriptArchived + `"></script>
{{end}}</body>
</html>
`))

var archivedOneTemplate = template.Must(template.New("archivedone").Funcs(langFuncs).Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">
<script src="/theme.js"></script>
<link rel="stylesheet" href="/look.css">
</head>
<body>
<a class="skip" href="#content">{{t .Lang "frame.skip"}}</a>
` + siteHeader + `<main id="content" tabindex="-1" class="wrap"{{with .ContentEN}} lang="{{.}}"{{end}}>
<section aria-labelledby="h-main" class="cards">
<p class="back"><a href="/archived">Archives</a></p>
{{with .One}}<h1 id="h-main">{{.Name}}</h1>
<ul class="srows facts">
<li><div class="srow"><span class="sname">What</span><span class="sval">{{.KindWord}}</span></div></li>
<li><div class="srow"><span class="sname">Archived</span><span class="sval"><time datetime="{{.WhenISO}}">{{.When}}</time></span></div></li>
{{if .Agent}}<li><div class="srow"><span class="sname">Project</span><span class="sval">{{.Project}}</span></div></li>
<li><div class="srow"><span class="sname">Last job</span><span class="sval">{{if .Job}}{{.Job}}{{else}}Not known{{end}}</span></div></li>
<li><div class="srow"><span class="sname">Branch</span><span class="sval">{{if .Branch}}{{.Branch}}{{else}}Not known{{end}}</span></div></li>
{{else}}{{if .Where}}<li><div class="srow"><span class="sname">Where</span><span class="sval">{{.Where}}</span></div></li>
{{end}}{{end}}{{if .Sendable}}<li><div class="srow"><span class="sname">Size</span><span class="sval">{{.Size}}</span></div></li>
<li><div class="srow"><span class="sname">Deleted</span><span class="sval">Only by you</span></div></li>
{{end}}</ul>
{{if .Sendable}}<p class="label">Its commits, its changes and what it said lie on this server. New files it wrote are in it too, and may hold secrets.</p>
<p><a class="btn btn--primary" href="{{.Href}}/download">Download its work</a></p>
<h2>Delete this archive</h2>
<p class="label">This removes the downloadable copy from this server for good. It cannot be undone. To delete it type its ID, <code>{{.ID}}</code>:</p>
<p><input type="text" id="arc-delete-id" autocomplete="off" spellcheck="false" maxlength="20" aria-label="The archive ID"></p>
<p><button class="btn btn--danger" type="button" id="arc-delete" data-arc="{{.ID}}" disabled>Delete archive</button></p>
<p class="label" id="arc-delete-out" role="status"></p>
{{else}}<p class="label">The manifest of this folder cannot be read, so it is named here and nothing more: it cannot be downloaded or deleted from the console. The folder is on this server, under the archive directory.</p>
{{end}}{{end}}</section>
</main>
{{if .One}}{{if .One.Sendable}}<script src="/` + scriptArchived + `"></script>
{{end}}{{end}}</body>
</html>
`))
