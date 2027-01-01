package dashboard

import "html/template"

// siteHeader is the top bar of EVERY page (task #1646): the shell, the profile pages, the extension page and the add-a-worker page all include this one text, so the
// menu, the current item, the token chip, the theme button cannot differ between them. The word "cirak" is the link to Home (LOGO-HOME, task #3014). It reads .Active, .Operator, .TopLabel, .TopBadge and
// .Profiles (the shell's page, and topBar embedded in the other views). Nothing in it is inline.
const siteHeader = `<header class="topbar"><div class="wrap bar">
<a class="brand" href="/"{{if .HomeCurrent}} aria-current="page"{{end}} aria-label="{{t .Lang "frame.brand"}}">cirak</a>
<nav aria-label="{{t .Lang "frame.main"}}"><ul>
{{range .Places}}<li><a href="{{.Href}}"{{if .Current}} aria-current="page"{{end}}><span class="nav-ico" aria-hidden="true"><svg viewBox="0 0 24 24" width="24" height="24" focusable="false">{{if eq .Key "home"}}<path class="nav-fill" d="M4 11.2 12 4l8 7.2V19a1.5 1.5 0 0 1-1.5 1.5h-13A1.5 1.5 0 0 1 4 19z"/><path class="nav-door" d="M9.7 20.5v-5.6h4.6v5.6"/>{{else if eq .Key "projects"}}<path d="M3.5 6.8A1.8 1.8 0 0 1 5.3 5h3.9l2.2 2.4h7.3a1.8 1.8 0 0 1 1.8 1.8v8a1.8 1.8 0 0 1-1.8 1.8H5.3a1.8 1.8 0 0 1-1.8-1.8z"/>{{else if eq .Key "history"}}<circle cx="12" cy="12" r="8.3"/><path d="M12 7.4V12l3.2 2"/>{{else}}<path d="M4 7.5h7.2M16.8 7.5H20M4 16.5h3.2M12.8 16.5H20"/><circle cx="14" cy="7.5" r="2.7"/><circle cx="10" cy="16.5" r="2.7"/>{{end}}</svg>{{with .Badge}}<span class="nav-count">{{.}}</span>{{end}}</span><span class="nav-name">{{.Label}}</span>{{with .Say}}<span class="visually-hidden">, {{.}}</span>{{end}}</a></li>
{{end}}</ul></nav>
{{if .AllProjects}}<a class="quiet" href="/projects">{{t .Lang "frame.allProjects"}}</a>
{{end}}{{with .DiskBadge}}<span class="{{.Class}} tok-row" title="{{.Title}}">{{.Text}}</span>
{{end}}{{with .TopBadge}}{{if .Soon}}<span class="{{.Class}} tok-row" title="{{.Title}}">{{.Text}}</span>
{{end}}{{end}}{{with .Operator}}<a class="who" href="/account" aria-label="{{t $.Lang "frame.account" .}}"><span class="who-name">{{.}}</span><span class="who-sq" aria-hidden="true">{{$.Initials}}</span></a>
{{end}}</div></header>
`

// The page shell of ADR-023 Amendment A1 (A1.3, A1.5): a skip link, a top bar with the destinations that
// exist, one main landmark with one h1, and the sessions screen (A1.4 item 1). Every page of the dashboard
// goes through this one template; nothing in it is inline (no style attribute, no event handler, no inline
// script), so the CSP of section 3 needs no hash and no nonce. Everything that comes from a Source is
// escaped by html/template; no value is ever converted to template.HTML, template.JS or template.URL.
//
// The session detail and the audit page keep their S0 content inside the shell until slices S2 and S3
// redesign them; the headings, captions and column scopes already follow A1.5.
var pageTemplate = template.Must(template.New("page").Funcs(langFuncs).Funcs(template.FuncMap{"liveWords": liveWordsOf, "chipClass": chipClass, "redactionLine": func() string { return redactionLine }}).Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>{{.Title}}</title>
{{if .OverviewPage}}{{if .Home.LiveOn}}<noscript><meta http-equiv="refresh" content="60"></noscript>
{{else}}<meta http-equiv="refresh" content="60">
{{end}}{{end}}<meta name="description" content="The sessions, executions and audit trail of this Cirak instance.">
<link rel="stylesheet" href="/dashboard.css">
{{if .OverviewPage}}<link rel="stylesheet" href="/dashboard-layout.css">{{if .Home.LiveOn}}
<link rel="stylesheet" href="/dashboard-live.css">
{{end}}{{end}}<script src="/theme.js"></script>{{with .Words}}
<script type="application/json" id="i18n-words">{{.}}</script>{{end}}
</head>
<body>
<a class="skip" href="#content">{{t .Lang "frame.skip"}}</a>
` + siteHeader + sideOpen + `<main id="content" tabindex="-1" class="wrap"{{with .ContentEN}} lang="{{.}}"{{end}}{{if .Poll}} data-poll="{{.Poll}}"{{if .PollHarness}} data-harness="{{.PollHarness}}" data-session="{{.PollID}}" data-sig="{{.Sig}}"{{end}}{{end}}>
<p class="banner" id="stale" role="status" hidden></p>
{{if .ListPage}}<section aria-labelledby="h-main" class="cards">
<h1 id="h-main">Sessions</h1>
<div class="card">
<div class="toolbar">
<div class="filters" id="filters" role="search" aria-label="Filter sessions" hidden>
<label class="visually-hidden" for="f-q">Search sessions</label>
<input class="input" id="f-q" type="search" maxlength="64" autocomplete="off" placeholder="Search title, path or ID">
<label class="visually-hidden" for="f-state">State</label>
<select class="select" id="f-state"><option value="">All states</option><option value="running">Running</option><option value="waiting_for_permission">Waiting for permission</option><option value="waiting_for_input">Waiting for input</option><option value="active">Active</option><option value="idle">Idle</option><option value="unknown">Unknown</option></select>
<label class="visually-hidden" for="f-harness">Harness</label>
<select class="select" id="f-harness"><option value="">All harnesses</option><option value="opencode">OpenCode</option><option value="claudecode">Claude Code</option></select>
</div>
<a class="btn" href="{{.ToggleHref}}">{{.ToggleText}}</a>
<a class="btn btn--primary" href="{{.RefreshHref}}">Refresh</a>
<span class="label" id="status">{{if .CountText}}{{.CountText}}, updated <time datetime="{{.StatusISO}}" title="{{.StatusAbs}}">{{.StatusRel}}</time>{{end}}</span>
</div>
{{with .FilterNote}}<p class="filter-note" id="filter-note">Filtered: {{.Text}}. <a class="btn" href="{{.ClearHref}}">Clear filter</a></p>
{{end}}<div id="live">
{{with .State}}<div class="{{.Class}}"><h2>{{.Heading}}</h2><p>{{.Text}}</p>{{if .LinkHref}}<a class="btn" href="{{.LinkHref}}">{{.LinkText}}</a>{{end}}</div>
{{else}}{{if .AgentRows}}<div class="table-wrap" tabindex="0" role="region" aria-labelledby="h-agents-cap">
<table class="sessions agents">
<caption class="visually-hidden" id="h-agents-cap">Agent workspaces</caption>
<thead><tr><th scope="col">State</th><th scope="col">Agent</th><th scope="col">Last activity</th></tr></thead>
<tbody>
{{range .AgentRows}}<tr data-harness="{{.Harness}}" data-state="{{.State}}">
<td><span class="{{.StateClass}}" title="{{.State}}">{{.StateLabel}}</span></td>
<td><span class="badge">{{.HarnessName}}</span> <span title="{{.Root}}">{{.AgentLabel}}</span>{{if .AgentProject}} <span class="chip chip--outline">{{.AgentProject}}</span>{{end}}<br>{{if .Href}}<a href="{{.Href}}">{{if .Title}}{{.Title}}{{else}}{{.ID}}{{end}}</a>{{else}}<code>{{.ID}}</code>{{end}}{{if .Archived}} <span class="chip chip--outline">Archived</span>{{end}}{{if .AgentCodeHref}} <a class="nowrap" href="{{.AgentCodeHref}}" rel="noopener noreferrer">Open in VS Code</a>{{end}}</td>
<td>{{if .LastISO}}<time datetime="{{.LastISO}}" title="{{.LastActivity}}">{{.LastRel}}</time>{{else}}-{{end}}</td>
</tr>
{{end}}</tbody></table></div>
{{end}}{{if .SessionGroups}}<div class="table-wrap" tabindex="0" role="region" aria-labelledby="{{if .AgentRows}}h-groups-cap{{else}}h-main{{end}}">
<table class="sessions">
<caption class="visually-hidden"{{if .AgentRows}} id="h-groups-cap"{{end}}>Sessions grouped by repository</caption>
<thead><tr><th scope="col">State</th><th scope="col">Session</th><th scope="col">Last activity</th></tr></thead>
<tbody>
{{range .SessionGroups}}{{$g := .}}<tr class="group-row" data-group="{{$g.Anchor}}"><th colspan="3" scope="colgroup" id="{{$g.Anchor}}">{{if $g.Root}}<span title="{{$g.Root}}">{{$g.Label}}</span>{{else}}{{$g.Label}}{{end}} <span class="label">{{$g.CountTxt}}</span></th></tr>
{{range .Rows}}<tr data-harness="{{.Harness}}" data-state="{{.State}}" data-group="{{$g.Anchor}}">
<td><span class="{{.StateClass}}" title="{{.State}}">{{.StateLabel}}</span></td>
<td><span class="badge">{{.HarnessName}}</span> {{if .Title}}{{if .Href}}<a href="{{.Href}}">{{.Title}}</a>{{else}}{{.Title}}{{end}}{{if .Archived}} <span class="chip chip--outline">Archived</span>{{end}}<details class="s-more" data-narrow="48rem" open><summary>Details</summary><code class="s-line">{{.ID}}</code>{{else}}{{if .Href}}<a href="{{.Href}}">{{.ID}}</a>{{else}}<code>{{.ID}}</code>{{end}}{{if .Archived}} <span class="chip chip--outline">Archived</span>{{end}}<details class="s-more" data-narrow="48rem" open><summary>Details</summary>{{end}}{{if .LifecycleRoot}}<span class="label s-line">Lifecycle root <code>{{.LifecycleRoot}}</code></span>{{end}}{{if .Guard.Held}}<span class="label s-line">Guard: {{.GuardText}}</span>{{end}}<span class="label s-line">Tokens {{.TokensText}}, cost {{.CostText}}, branch {{.BranchText}}</span>{{if .Current}}<span class="label s-line">Current execution <code>{{.Current}}</code></span>{{if .Live.Badges}} <span class="live">{{template "live" .Live}}</span>{{end}}{{end}}</details></td>
<td>{{if .LastISO}}<time datetime="{{.LastISO}}" title="{{.LastActivity}}">{{.LastRel}}</time>{{else}}-{{end}}</td>
</tr>
{{end}}{{end}}</tbody></table></div>{{end}}
{{if .Truncate}}<p class="label">{{.Truncate}}</p>{{end}}{{end}}
</div>
</div>
</section>{{end}}
{{if .OverviewPage}}{{if .Home.Quiet}}<section aria-labelledby="h-main" class="cards home home--quiet"><div class="hq"><div class="hq-left">
<h1 id="h-main">{{.Home.Heading}}</h1>
{{with .Home.Status}}<p class="home-status label{{if $.Home.StatusWarn}} home-status--warn{{end}}">{{.}}</p>
{{end}}{{with .Home.Say}}<section class="home-say" aria-labelledby="h-say"><h2 id="h-say" class="home-say-h">{{t $.Lang "home.say.h"}}</h2><p class="home-say-text">“{{.}}”</p><button class="btn" type="button" id="copy" data-copy="{{.}}" hidden>{{t $.Lang "home.say.copy"}}</button></section>
{{end}}{{with .Home.NoAgents}}<p class="label home-none">{{.}}</p>{{end}}</div>
{{if or .Home.Working .Home.Last .Home.Ready}}<div class="hq-right">{{if .Home.Working}}<section aria-labelledby="h-working"><h2 id="h-working" class="home-h">{{t $.Lang "home.working"}}</h2><ul class="hrows">
{{range .Home.Working}}<li><a class="hrow" href="{{.Href}}">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<span class="hrow-text"><span class="hrow-name">{{.Name}}</span>{{with .Kind}}<span class="akind" lang="en">{{.}}</span>{{end}}<span class="hrow-quiet">{{.Quiet}}</span></span>{{if .When}}<span class="hrow-when">{{.When}}</span>{{end}}</a></li>
{{end}}</ul></section>{{end}}{{if .Home.Last}}<section aria-labelledby="h-last"><h2 id="h-last" class="home-h">{{t $.Lang "home.finishedLast"}}</h2><ul class="hrows">
{{range .Home.Last}}<li><a class="hrow" href="{{.Href}}">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<span class="hrow-text"><span class="hrow-name">{{.Name}}</span>{{with .Kind}}<span class="akind" lang="en">{{.}}</span>{{end}}<span class="hrow-quiet">{{.Quiet}}</span></span><time class="hrow-when" datetime="{{.WhenISO}}" data-loc="day">{{.When}}</time></a></li>
{{end}}</ul></section>{{end}}{{if .Home.Ready}}<section aria-labelledby="h-ready"><h2 id="h-ready" class="home-h">{{t $.Lang "home.ready"}}</h2><ul class="hrows">
{{range .Home.Ready}}<li><a class="hrow" href="{{.Href}}">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<span class="hrow-text"><span class="hrow-name">{{.Name}}</span>{{with .Kind}}<span class="akind" lang="en">{{.}}</span>{{end}}<span class="hrow-quiet">{{.Quiet}}</span></span><span class="hrow-when">{{.When}}</span></a></li>
{{end}}</ul>{{with .Home.ReadyMoreText}}<p class="label home-more">{{.}}</p>{{end}}</section>{{end}}</div>{{end}}</div>
{{template "livemap" .}}{{template "hometable" .}}{{with .State}}<div class="{{.Class}}"><h2>{{.Heading}}</h2><p>{{.Text}}</p>{{if .LinkHref}}<a class="btn" href="{{.LinkHref}}">{{.LinkText}}</a>{{end}}</div>
{{end}}</section>{{else}}<section aria-labelledby="h-main" class="cards home{{if and .Home.Needs (or .Home.Working .Home.Finished)}} home--two{{end}}">
<h1 id="h-main">{{with .Home.Heading}}{{.}}{{else}}{{t .Lang "home.overview"}}{{end}}</h1>
{{if .Home.Any}}<div class="home-grid{{if and .Home.Needs (or .Home.Working .Home.Finished)}} home-grid--two{{end}}">
{{if .Home.Needs}}<div class="home-main"><ul class="needs" aria-label="{{t .Lang "home.needs.aria"}}">
{{range .Home.Needs}}<li class="need">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<div class="need-body"><h2 class="need-title">{{.Title}}</h2><p class="need-sub">{{.Sub}}</p>{{if .Cleanup}}{{with .Cleanup}}<p class="label">{{t $.Lang "home.cleanup.by" .By}}{{if .Reason}}. {{t $.Lang "home.cleanup.reason"}} {{.Reason}}{{end}}</p><p class="label">{{t $.Lang "home.cleanup.goes"}} {{range $i, $g := .Goes}}{{if $i}}; {{end}}{{$g}}{{end}}</p><p class="label">{{t $.Lang "home.cleanup.stays"}} {{range $i, $g := .Stays}}{{if $i}}; {{end}}{{$g}}{{end}}</p>{{if .Against}}<p class="label">{{t $.Lang "home.cleanup.against"}} {{range $i, $g := .Against}}{{if $i}}; {{end}}{{$g}}{{end}}</p>{{end}}<p class="label">{{t $.Lang "home.cleanup.ends" .Ends}}</p><p class="need-acts"><button class="btn btn--primary" type="button" data-cleanup="yes" data-kind="{{.Kind}}" data-request="{{.Request}}" hidden>{{t $.Lang "home.cleanup.yes"}}</button> <button class="btn" type="button" data-cleanup="no" data-kind="{{.Kind}}" data-request="{{.Request}}" hidden>{{t $.Lang "home.cleanup.no"}}</button></p><p class="label" role="status" aria-live="polite" data-cleanup-result></p>{{end}}{{else if .Merge}}<p class="need-acts"><button class="btn btn--primary" type="button" data-merge="merge" data-project="{{.Merge.Project}}" data-request="{{.Merge.Request}}" hidden>{{t $.Lang "home.merge"}}</button> <a class="btn" href="{{.Merge.SeeHref}}" rel="noopener noreferrer">{{t $.Lang "home.merge.see" .Merge.FilesText}}</a></p>{{template "mergeQuiet" .Merge}}<p class="label" role="status" aria-live="polite" data-merge-result></p>{{else if .Link}}<p class="need-acts"><a class="btn btn--primary" href="{{.Href}}">{{.Link}}</a></p>{{end}}</div></li>
{{end}}</ul>{{with $.Home.More}}<p class="label">{{.}}</p>{{end}}</div>{{end}}
{{if or .Home.Working .Home.Finished}}<div class="home-side">{{if .Home.Working}}<section aria-labelledby="h-working"><h2 id="h-working" class="home-h">{{t $.Lang "home.working"}}</h2><ul class="hrows">
{{range .Home.Working}}<li><a class="hrow" href="{{.Href}}">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<span class="hrow-text"><span class="hrow-name">{{.Name}}</span>{{with .Kind}}<span class="akind" lang="en">{{.}}</span>{{end}}<span class="hrow-quiet">{{.Quiet}}</span></span>{{if .When}}<span class="hrow-when">{{.When}}</span>{{end}}</a></li>
{{end}}</ul></section>{{end}}{{if and .Home.Finished (not .Home.Quiet)}}<section aria-labelledby="h-finished"><h2 id="h-finished" class="home-h">{{t $.Lang "home.finishedToday"}}</h2><ul class="hrows">
{{range .Home.Finished}}<li><a class="hrow" href="{{.Href}}">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<span class="hrow-text"><span class="hrow-name">{{.Name}}</span>{{with .Kind}}<span class="akind" lang="en">{{.}}</span>{{end}}<span class="hrow-quiet">{{.Quiet}}</span></span><time class="hrow-when" datetime="{{.WhenISO}}" data-loc="t">{{.When}}</time></a></li>
{{end}}</ul></section>{{end}}</div>{{end}}
</div>{{end}}
{{with .State}}<div class="{{.Class}}"><h2>{{.Heading}}</h2><p>{{.Text}}</p>{{if .LinkHref}}<a class="btn" href="{{.LinkHref}}">{{.LinkText}}</a>{{end}}</div>
{{end}}
{{template "livemap" .}}{{template "hometable" .}}</section>{{end}}{{end}}
{{if .ExecPage}}<section aria-labelledby="h-main" class="cards">
<h1 id="h-main">Executions</h1>
<div class="card">
<div class="toolbar">
<a class="btn" href="{{.ToggleHref}}">{{.ToggleText}}</a>
<a class="btn btn--primary" href="{{.RefreshHref}}">Refresh</a>
<span class="label" id="status">{{if .CountText}}{{.CountText}}, updated <time datetime="{{.StatusISO}}" title="{{.StatusAbs}}">{{.StatusRel}}</time>{{end}}</span>
</div>
{{with .State}}<div class="{{.Class}}"><h2>{{.Heading}}</h2><p>{{.Text}}</p>{{if .LinkHref}}<a class="btn" href="{{.LinkHref}}">{{.LinkText}}</a>{{end}}</div>
{{else}}<div class="table-wrap" tabindex="0" role="region" aria-labelledby="h-main">
<table class="executions">
<caption class="visually-hidden">Executions of the sessions this Bridge lists, newest first</caption>
<thead><tr><th scope="col">State</th><th scope="col">Execution</th><th scope="col">Session</th><th scope="col">Started</th><th scope="col">Duration</th><th scope="col">Liveness</th></tr></thead>
<tbody>
{{range .ExecRows}}<tr>
<td><span class="{{.StateClass}}" title="{{.State}}">{{.StateLabel}}</span>{{if .Current}} <span class="label">current</span>{{end}}</td>
<td><code>{{.ID}}</code></td>
<td>{{if .SessionHref}}<a href="{{.SessionHref}}"><code>{{.SessionText}}</code></a>{{else}}<code>{{.SessionText}}</code>{{end}}</td>
<td>{{if .StartedISO}}<time datetime="{{.StartedISO}}" title="{{.Started}}">{{.StartedRel}}</time>{{else}}-{{end}}</td>
<td class="num">{{.Duration}}</td>
<td>{{template "live" .Live}}</td>
</tr>
{{end}}</tbody></table></div>{{end}}
<p class="label">Newest first, at most the newest 200 executions. The list includes sessions beyond the first 200 shown on the Sessions page. A restart of the Bridge empties it (ADR-010). Executions of archived sessions are behind the archived filter.</p>
</div>
</section>{{end}}
{{if .CatalogPage}}<section aria-labelledby="h-main" class="cards">
<h1 id="h-main">Catalog and archived</h1>
<div class="card">
<div class="toolbar">
<a class="btn" href="{{.ToggleHref}}">{{.ToggleText}}</a>
<a class="btn btn--primary" href="{{.RefreshHref}}">Refresh</a>
<span class="label" id="status">{{if .CountText}}{{.CountText}}, updated <time datetime="{{.StatusISO}}" title="{{.StatusAbs}}">{{.StatusRel}}</time>{{end}}</span>
</div>
<p class="label">Sessions grouped by the lifecycle root that contains them. The root is a label only: it widens nothing.</p>
{{with .State}}<div class="{{.Class}}"><h2>{{.Heading}}</h2><p>{{.Text}}</p>{{if .LinkHref}}<a class="btn" href="{{.LinkHref}}">{{.LinkText}}</a>{{end}}</div>{{end}}
{{range .Groups}}<section aria-labelledby="{{.Anchor}}">
<h2 id="{{.Anchor}}">{{if .Root}}<code>{{.Root}}</code>{{else}}No lifecycle root{{end}}</h2>
<p class="label">{{.CountTxt}}</p>
<div class="table-wrap" tabindex="0" role="region" aria-labelledby="{{.Anchor}}">
<table>
<caption class="visually-hidden">Sessions {{if .Root}}under one lifecycle root{{else}}under no lifecycle root{{end}}</caption>
<thead><tr><th scope="col">Harness</th><th scope="col">Session</th><th scope="col">State</th><th scope="col">Last activity</th></tr></thead>
<tbody>
{{range .Rows}}<tr>
<td><span class="badge">{{.HarnessName}}</span></td>
<td>{{if .Title}}{{if .Href}}<a href="{{.Href}}">{{.Title}}</a>{{else}}{{.Title}}{{end}}{{if .Archived}} <span class="chip chip--outline">Archived</span>{{end}}<br><code>{{.ID}}</code>{{else}}{{if .Href}}<a href="{{.Href}}">{{.ID}}</a>{{else}}<code>{{.ID}}</code>{{end}}{{if .Archived}} <span class="chip chip--outline">Archived</span>{{end}}{{end}}</td>
<td><span class="{{.StateClass}}" title="{{.State}}">{{.StateLabel}}</span></td>
<td>{{if .LastISO}}<time datetime="{{.LastISO}}" title="{{.LastActivity}}">{{.LastRel}}</time>{{else}}-{{end}}</td>
</tr>
{{end}}</tbody></table></div>
</section>
{{end}}{{if .Truncate}}<p class="label">{{.Truncate}}</p>{{end}}
</div>
</section>{{end}}
{{if .HealthPage}}<section aria-labelledby="h-main" class="cards">
<h1 id="h-main">{{t .Lang "health.title"}}</h1>
<div class="card">
<div class="toolbar">
<a class="btn btn--primary" href="{{.RefreshHref}}">{{t .Lang "health.refresh"}}</a>
<span class="label" id="status">{{if .StatusISO}}{{t .Lang "health.updated"}} <time datetime="{{.StatusISO}}" title="{{.StatusAbs}}">{{.StatusRel}}</time>{{end}}</span>
</div>
{{with .State}}<div class="{{.Class}}"><h2>{{.Heading}}</h2><p>{{.Text}}</p>{{if .LinkHref}}<a class="btn" href="{{.LinkHref}}">{{.LinkText}}</a>{{end}}</div>
{{else}}<dl class="kv">
{{range .HealthRows}}<dt>{{.Label}}</dt><dd>{{template "parts" .Parts}}</dd>
{{end}}</dl>
<details class="aterms"><summary>{{t .Lang "health.note.sum"}}</summary><p class="label">{{t .Lang "health.note"}}</p></details>{{end}}
</div>
</section>{{end}}
{{with .Detail}}<section class="session cards" aria-labelledby="h-main">
<h1 id="h-main">Session <code>{{.ID}}</code></h1>
<p class="links"><a href="/">Back to the sessions</a>{{if $.TimelineHref}} <a href="{{$.TimelineHref}}">Timeline</a>{{end}}{{if $.TranscriptHref}} <a href="{{$.TranscriptHref}}">Transcript</a>{{end}}</p>
<p class="head-chips"><span class="badge">{{.HarnessName}}</span> <span id="h-state"><span class="{{.StateClass}}" title="{{.State}}">{{.StateLabel}}</span></span>{{if $.HeadModel}} <span class="chip chip--outline">{{$.HeadModel}}</span>{{end}}{{if $.HeadAgent}} <span class="chip chip--outline">{{$.HeadAgent}}</span>{{end}} <span class="chip chip--outline chip--wrap" id="h-tokens" title="Tokens declared by the harness">Tokens {{.TokensText}}</span> <span class="chip chip--outline chip--wrap" id="h-cost" title="Cost declared by the harness">Cost {{.CostText}}</span> <span class="chip chip--outline chip--wrap" id="h-branch" title="Branch and HEAD of the workspace">Branch {{.BranchText}}</span> <span class="chip chip--outline" title="{{.Root}}">{{.PathShort}}</span>{{if $.CodeHref}} <a class="chip chip--outline nowrap" href="{{$.CodeHref}}" rel="noopener noreferrer">Open in VS Code</a>{{end}} <span id="h-last">{{if .LastISO}}<time datetime="{{.LastISO}}" title="{{.LastActivity}}">{{.LastRel}}</time>{{else}}-{{end}}</span>{{if and (eq .Harness "claudecode") (eq .State "unknown")}}{{if .Guard.Held}} <span class="label" id="h-unknown">an unreaped execution holds the guard</span>{{else}} <span class="label" id="h-unknown">state unknown</span>{{end}}{{end}}{{if $.HolderLabel}} <span class="label" id="h-holder">{{$.HolderLabel}}</span>{{end}}</p>
<p class="label" id="note-redaction">{{redactionLine}}</p>
{{if .WaitingQuestion}}<section class="card waiting" aria-labelledby="h-wait"><h2 id="h-wait">Waiting for input</h2><p class="label">The session asked a question and nobody has answered it. Cirak never answers it: answer it in the session's own terminal.</p><pre class="msg-text">{{.WaitingQuestion}}</pre>{{if .WaitingISO}}<p class="label">Asked <time datetime="{{.WaitingISO}}" title="{{.WaitingAt}}">{{.WaitingRel}}</time></p>{{end}}</section>
{{end}}<div class="card">
<details class="details"><summary>Details</summary>
<dl class="kv">
<dt>Harness</dt><dd><span class="badge">{{.HarnessName}}</span></dd>
<dt>Session ID</dt><dd><code class="copyable">{{.ID}}</code> <button class="btn" type="button" id="copy" data-copy="{{.ID}}" hidden>Copy ID</button></dd>
<dt>Title</dt><dd data-f="title">{{.Title}}</dd>
<dt>Path</dt><dd data-f="root"><code>{{.Root}}</code></dd>
<dt>Lifecycle root</dt><dd data-f="lifecycle">{{if .LifecycleRoot}}<code>{{.LifecycleRoot}}</code>{{else}}-{{end}}</dd>
{{if .RightsLabel}}<dt>Rights</dt><dd data-f="rights">{{.RightsLabel}}</dd>
{{end}}<dt>State</dt><dd data-f="state"><span class="{{.StateClass}}" title="{{.State}}">{{.StateLabel}}</span></dd>
<dt>Guard</dt><dd data-f="guard">{{.GuardText}}</dd>
<dt>Current execution</dt><dd data-f="current">{{if .Current}}<code>{{.Current}}</code>{{else}}None{{end}}</dd>
<dt>Last activity</dt><dd data-f="last">{{if .LastISO}}<time datetime="{{.LastISO}}" title="{{.LastActivity}}">{{.LastRel}}</time>, {{.LastActivity}}{{else}}-{{end}}</dd>
</dl>
</details>
{{if $.CodeHref}}<p><a class="btn btn--primary nowrap" href="{{$.CodeHref}}" rel="noopener noreferrer">Open the project folder in VS Code</a> <details class="hint"><summary>About this link</summary><p class="label">A convenience, not a confinement: code-server can open any folder the cirak user can read.</p></details></p>{{end}}
</div>{{if $.Terminal}}
<section class="card terminal" aria-labelledby="h-term"><h2 id="h-term">Terminal commands</h2><p class="label">Copy and run them yourself; nothing on this page executes anything.</p><ul class="term">{{range $.Terminal}}<li><code>{{.Line}}</code>{{if .Note}} <details class="hint"><summary>Note</summary><p class="label">{{.Note}}</p></details>{{end}}</li>{{end}}</ul></section>{{end}}
</section>
{{if not $.BackHref}}<p class="jump"><a href="#h-tl">Timeline</a>{{if $.Diff}} <a href="#h-changes">Changes</a>{{end}}</p>
<div class="session-grid"><section class="card" aria-labelledby="h-tl">
<h2 id="h-tl">Execution timeline</h2>
<details class="hint"><summary>How to read this chart</summary><p class="label">Newest first. The liveness report is advisory: it never changes an execution and the Bridge takes no action. Each bar is one execution, coloured by its state as of this page; there is no state history, and the list starts when the Bridge started because it is kept in memory only.</p></details>
{{with $.Chart}}<figure class="tl-chart" role="group" aria-label="{{.Summary}}">
<svg class="tl-defs" width="0" height="0" aria-hidden="true" focusable="false"><defs><pattern id="tl-hatch" width="6" height="6" patternUnits="userSpaceOnUse" patternTransform="rotate(45)"><line class="hatch-line" x1="0" y1="0" x2="0" y2="6"/></pattern></defs></svg>
<ol class="tl-rows">
{{range .Bars}}<li class="tl-row"><span class="tl-label"><code>{{.ID}}</code></span><svg class="tl-track" viewBox="0 0 1000 20" preserveAspectRatio="none" focusable="false"><line class="tl-base" x1="0" y1="10" x2="1000" y2="10"/><a class="tl-bar" href="#{{.Anchor}}"><title>{{.Title}}</title><rect class="{{.Class}}" x="{{.X}}" y="4" width="{{.W}}" height="12"/>{{if .Clipped}}<polygon class="tl-notch" points="0,4 8,10 0,16"/>{{end}}{{if eq .Mark "stall"}}<polygon class="mk-stall" points="{{.MarkX}},18 {{.MarkMid}},2 {{.MarkRight}},18"/>{{else if eq .Mark "perm"}}<rect class="mk-perm" x="{{.MarkX}}" y="6" width="8" height="8"/>{{end}}</a></svg><span class="tl-state">{{.State}}</span></li>
{{end}}</ol>
<div class="tl-axis"><span class="tl-ticks"><span>{{.AxisStart}}</span><span>{{.AxisMiddle}}</span><span>now</span></span></div>
</figure>
{{end}}{{if $.Executions}}<div class="table-wrap" tabindex="0" role="region" aria-labelledby="h-tl"><table class="timeline">
<caption class="visually-hidden">Executions of this session with the liveness report of the current one</caption>
<thead><tr><th scope="col">State</th><th scope="col">Execution</th><th scope="col">Started</th><th scope="col">Duration</th><th scope="col">Liveness</th></tr></thead>
<tbody>
{{range $.Executions}}<tr id="{{.Anchor}}">
<td><span class="{{.StateClass}}" title="{{.State}}">{{.StateLabel}}</span>{{if .Current}} <span class="label">current</span>{{end}}</td>
<td><code>{{.ID}}</code>{{if .CostText}}<br><span class="label">Cost {{.CostText}}</span>{{end}}{{if .TokensText}}<br><span class="label">Tokens {{.TokensText}}</span>{{end}}{{if .StopText}}<br><span class="label">Stopped by the Bridge: {{.StopText}}</span>{{end}}{{if .TroubleText}}<br><span class="label" data-trouble>{{.TroubleText}}</span>{{end}}</td>
<td>{{if .StartedISO}}<time datetime="{{.StartedISO}}" title="{{.Started}}">{{.StartedRel}}</time>, {{.Started}}{{else}}-{{end}}</td>
<td class="num">{{.Duration}}</td>
<td data-live="{{.ID}}">{{template "live" .Live}}</td>
</tr>
{{with .Report}}<tr class="detail"><td colspan="5"><div id="report">{{template "report" .}}</div></td></tr>
{{end}}{{with .Perm}}<tr class="perm-row"><td colspan="5" id="perm">{{template "perm" .}}</td></tr>
{{end}}{{end}}</tbody></table></div>{{else}}<p>No executions recorded by this Bridge process.{{if eq .Harness "claudecode"}} A Claude Code session that was run in a terminal has none: the Bridge reads only the modification time of its transcript (the last activity), never its content (ADR-021 A1 section 3.3).{{end}}</p>{{end}}
{{if $.Truncate}}<p class="label">{{$.Truncate}}</p>{{end}}
</section>{{if $.ClaudeTranscript}}<section class="card" aria-labelledby="h-transcript">
<h2 id="h-transcript">Transcript</h2>
<p class="label">A short, redacted transcript from the Bridge's history record. Tool calls and their outputs are not listed.</p>
<ol class="tl-items">
{{range $.ClaudeTranscript}}<li class="tl-item tl-native"><p class="tl-head"><span class="chip chip--outline">{{.Role}}</span>{{if .AtISO}} <time datetime="{{.AtISO}}" title="{{.At}}">{{.At}}</time>{{end}}</p><div class="msg-text tr-md">{{.HTML}}</div></li>
{{end}}</ol>
</section>{{end}}{{end}}{{end}}
{{with .Diff}}<section class="changes card" aria-labelledby="h-changes">
<h2 id="h-changes">{{if .Single}}Changes in this turn{{else}}Changes in the working tree{{end}}</h2>
{{with .Working}}{{template "diffview" .}}{{end}}
{{with .Single}}{{template "diffview" .}}{{end}}
{{if .TurnsNote}}<p class="label">{{.TurnsNote}}</p>{{end}}
{{if .Turns}}<h3 id="h-turns">Turns</h3><div class="table-wrap" tabindex="0" role="region" aria-labelledby="h-turns"><table class="turns">
<caption class="visually-hidden">User turns of this session</caption>
<thead><tr><th scope="col">Turn</th><th scope="col">Time</th><th scope="col">Diff</th></tr></thead>
<tbody>
{{range .Turns}}<tr><td>{{if .Href}}<a href="{{.Href}}">{{.ID}}</a>{{else}}{{.ID}}{{end}}</td><td>{{.Time}}</td><td>{{.Label}}</td></tr>
{{end}}</tbody></table></div>{{end}}
</section>{{end}}{{if and .Detail (not .BackHref)}}</div>{{end}}{{with .Timeline}}<section class="timeline-page cards" aria-labelledby="h-main">
<h1 id="h-main">Timeline <code>{{.ID}}</code></h1>
<p>{{if .SessionHref}}<a href="{{.SessionHref}}">Back to the session</a>{{else}}<a href="/">Back to the sessions</a>{{end}}</p>
<div class="card">
<p class="label" id="note-redaction">{{redactionLine}}</p>
<details class="hint"><summary>How to read this page</summary>
<p class="label" id="note-chat">{{.NoteChat}}</p>
<p class="label" id="note-redaction-full">{{.NoteRedaction}}</p>
<p class="label" id="note-order">{{.NoteOrder}}</p>
<h2 id="h-legend" class="visually-hidden">Legend</h2>
<ul class="legend" aria-labelledby="h-legend">
<li><span class="chip chip--outline">MCP call from Chat</span> the audit ring: the event, its outcome and the size of the prompt, never its text</li>
<li><span class="chip chip--outline">User message</span> and <span class="chip chip--outline">Assistant message</span> the native history: texts are redacted and capped, a tool command line is collapsed, a tool output is behind its own link</li>
<li><span class="chip chip--outline">Execution</span> the current state of one run, as of this page: there is no state history</li>
</ul>
</details>
{{range .Unavailable}}<p class="banner" role="status">Source unavailable: {{.}}</p>
{{end}}{{range .Incomplete}}<p class="label">Source incomplete: {{.}}</p>
{{end}}{{if .Skipped}}<p class="label">{{.Skipped}}</p>{{end}}
</div>
{{if .HasWorking}}<section class="card" aria-labelledby="h-work">
<h2 id="h-work">Working tree</h2>
<p class="label">{{.WorkingLabel}}</p>
{{if .Files}}<ul class="files">{{range .Files}}<li>{{.Status}} <code>{{.Path}}</code> <span class="stat-add">+{{.Additions}}</span> <span class="stat-del">-{{.Deletions}}</span></li>
{{end}}</ul>{{else}}<p>No changed files.</p>{{end}}
{{if .FilesMore}}<p class="label">{{.FilesMore}}; the patch is on the session page</p>{{end}}
</section>{{end}}
<section class="card" aria-labelledby="h-items">
<h2 id="h-items">Items, newest first</h2>
{{if .Items}}<ol class="tl-items">
{{range .Items}}<li class="tl-item tl-{{.Source}}" id="item-{{.Source}}-{{.Pos}}">
<p class="tl-head"><span class="chip chip--outline">{{.Label}}</span> {{if .TimeISO}}<time datetime="{{.TimeISO}}" title="{{.Time}}">{{.TimeRel}}</time>, {{.Time}} <span class="label">({{.TimeSource}})</span>{{end}} <code>{{.ID}}</code></p>
{{if .Note}}<p class="label">{{.Note}}</p>{{end}}
{{with .Audit}}<dl class="kv">
<dt>Event</dt><dd><code>{{.Event}}</code></dd>
{{if .Outcome}}<dt>Outcome</dt><dd>{{.Outcome}}</dd>{{end}}
{{if .ErrorCode}}<dt>Error code</dt><dd><code>{{.ErrorCode}}</code></dd>{{end}}
{{if .Principal}}<dt>Principal</dt><dd>{{.Principal}}</dd>{{end}}
{{if .ExecutionID}}<dt>Execution</dt><dd><code>{{.ExecutionID}}</code></dd>{{end}}
{{if .PromptBytes}}<dt>Prompt size</dt><dd>{{.PromptBytes}} (the text is not recorded)</dd>{{end}}
{{if .Idem}}<dt>Idempotency key</dt><dd>present</dd>{{end}}
</dl>{{end}}
{{with .Msg}}{{if .Redacted}}<p class="label">{{.Redacted}}</p>{{end}}
{{range .Parts}}<div class="tl-part">
{{if .IsText}}<div class="msg-text tr-md">{{.HTML}}</div>{{if .Truncated}}<p class="label">{{.Truncated}}</p>{{end}}{{end}}
{{if .IsTool}}<p><span class="badge">{{.Tool}}</span> {{if .Status}}<span class="label">{{.Status}}</span>{{end}}</p>
{{if .Title}}{{if .Collapsed}}<details class="collapse"><summary>command line (collapsed)</summary><code class="cmd">{{.Title}}</code></details>{{else}}<p><code class="cmd">{{.Title}}</code></p>{{end}}{{end}}
{{if .ExpandHref}}<p><a class="btn nowrap" href="{{.ExpandHref}}">Show the collapsed output</a></p>{{end}}{{end}}
{{if and (not .IsText) (not .IsTool)}}<p class="label">{{.Type}} part</p>{{end}}
{{if .Redacted}}<p class="label">{{.Redacted}}</p>{{end}}
</div>
{{end}}{{if .PartsMore}}<p class="label">{{.PartsMore}}</p>{{end}}
{{if .DiffLabel}}<p class="label">{{.DiffLabel}}</p>{{end}}
{{if .Diffs}}<ul class="files">{{range .Diffs}}<li><code>{{.File}}</code> <span class="stat-add">+{{.Additions}}</span> <span class="stat-del">-{{.Deletes}}</span></li>
{{end}}</ul>{{end}}{{if .DiffsMore}}<p class="label">{{.DiffsMore}}</p>{{end}}
{{if .Cut}}<p class="label">{{.Cut}}</p>{{end}}{{end}}
{{with .Exec}}<table class="timeline"><caption class="visually-hidden">The execution of this item</caption>
<thead><tr><th scope="col">State</th><th scope="col">Execution</th><th scope="col">Started</th><th scope="col">Duration</th><th scope="col">Liveness</th></tr></thead>
<tbody><tr>
<td><span class="{{.StateClass}}" title="{{.State}}">{{.StateLabel}}</span></td>
<td><code>{{.ID}}</code></td>
<td>{{if .StartedISO}}<time datetime="{{.StartedISO}}" title="{{.Started}}">{{.StartedRel}}</time>{{else}}-{{end}}</td>
<td class="num">{{.Duration}}</td>
<td>{{template "live" .Live}}</td>
</tr>
{{with .Report}}<tr class="detail"><td colspan="5">{{template "report" .}}</td></tr>
{{end}}{{with .Perm}}<tr class="perm-row"><td colspan="5">{{template "perm" .}}</td></tr>
{{end}}</tbody></table>
{{end}}{{if .ExecNote}}<p class="label">{{.ExecNote}}, last updated <time datetime="{{.AsOfISO}}" title="{{.AsOf}}">{{.AsOf}}</time></p>{{end}}
</li>
{{end}}</ol>{{else}}<p>No items on this page.</p>{{end}}
{{if .OlderHref}}<p><a class="btn btn--primary" href="{{.OlderHref}}">Older items</a></p>{{end}}
</section>
</section>{{end}}{{with .TimelineItem}}<section class="timeline-item cards" aria-labelledby="h-main">
<h1 id="h-main">Timeline item <code>{{.ItemID}}</code></h1>
<p><a href="{{.BackHref}}">Back to the timeline</a></p>
<div class="card">
<p class="label">{{.NoteRedaction}}</p>
{{range .Parts}}<section class="tl-part" aria-label="Part {{.ID}}">
<p><span class="badge">{{.Tool}}</span> {{if .Status}}<span class="label">{{.Status}}</span>{{end}} <code>{{.ID}}</code></p>
{{if .Title}}<p><code class="cmd">{{.Title}}</code></p>{{end}}
<h2 class="label">{{.KindLabel}}</h2>
<pre class="msg-text">{{.Text}}</pre>
{{if .Truncated}}<p class="label">{{.Truncated}}</p>{{end}}{{if .Redacted}}<p class="label">{{.Redacted}}</p>{{end}}
</section>
{{else}}<p>This item has no collapsed detail.</p>{{end}}
{{if .More}}<p class="label">{{.More}}</p>{{end}}
</div>
</section>{{end}}{{with .Transcript}}<section class="transcript cards" aria-labelledby="h-main">
{{with .Head}}<nav class="breadcrumb" aria-label="Breadcrumb"><a href="/sessions">Sessions</a> <span aria-hidden="true">/</span> <span>{{.Repo}}</span></nav>
<header class="tr-head"><h1 id="h-main">{{.Title}}</h1>
<p class="tr-head-chips"><span class="{{.StateClass}}" title="{{.Open}}">{{.StateLabel}}</span> <span class="badge">{{.HarnessName}}</span>{{range .Known}} <span class="chip chip--outline">{{.}}</span>{{end}} <code class="chip chip--outline">{{.ShortID}}</code></p>
{{if .Unknown}}<p class="label tr-head-evidence">Start evidence: not recorded for {{range $i, $u := .Unknown}}{{if $i}}, {{end}}{{$u}}{{end}}.</p>{{end}}
<p class="tr-head-actions">{{if $.Transcript.Follow}}<a class="btn btn--primary" href="#tr-live">Follow live</a> {{end}}<a class="btn" href="{{.TimelineHref}}">Open timeline</a> <a class="btn" href="{{.DetailsHref}}">Session details</a>{{if $.Transcript.AllHref}} <a class="btn" href="{{$.Transcript.AllHref}}">All runs</a>{{end}}</p></header>
{{else}}<h1 id="h-main">Transcript <code>{{.ID}}</code></h1>
<p class="links"><a href="{{.BackHref}}">Back to the session</a> <a href="{{.TimelineHref}}">Timeline</a>{{if .AllHref}} <a href="{{.AllHref}}">All runs</a>{{end}}</p>
{{end}}{{.Strip}}
<div class="tr-layout"><div class="tr-main">
{{if .NotReadable}}<div class="card"><h2>Not readable</h2><p>{{.ReasonText}}</p></div>
{{else if .Empty}}<div class="card"><h2>Empty</h2><p>Cirak has recorded no run of this session yet.</p></div>
{{else if .TerminalTail}}<div class="card tr-tail"><h2>Terminal tail</h2><p class="label">{{.Note}}</p>{{if .TailNote}}<p class="label">{{.TailNote}}</p>{{end}}{{if .TailEmpty}}<p>{{.TailEmpty}}</p>{{end}}
<ol class="tr-items">{{range .Tail}}{{if .Tool}}<li class="tr-tool"><span class="label">{{.Who}}</span> <span class="badge">{{.Tool}}</span>{{if .Time}} <time datetime="{{.TimeI}}">{{.Time}}</time>{{end}}</li>
{{else if .Result}}<li class="tr-note label">{{.Who}}: tool result (not shown){{if .Time}} <time datetime="{{.TimeI}}">{{.Time}}</time>{{end}}</li>
{{else}}<li class="tr-prose"><p class="label">{{.Who}}{{if .Time}} <time datetime="{{.TimeI}}">{{.Time}}</time>{{end}}</p><div class="msg-text tr-md">{{.HTML}}</div></li>
{{end}}{{end}}</ol></div>
{{else}}<div class="tr-controls"><nav class="tr-filters tr-seg" aria-label="Transcript filter">{{range .Filters}}<a class="tr-filter" href="{{.Href}}"{{if .Current}} aria-current="page"{{end}}>{{.Label}}</a>{{end}}</nav>
<form class="tr-search tr-pill" method="get" action="{{.Base}}" role="search"><label class="visually-hidden" for="tr-q">Search the shown text</label><input id="tr-q" type="search" name="q" value="{{.Q}}" maxlength="64" pattern="[A-Za-z0-9 ._:/\-]{1,64}" placeholder="Search the shown text">{{if ne .View "all"}}<input type="hidden" name="view" value="{{.View}}">{{end}}{{if .RunValue}}<input type="hidden" name="run" value="{{.RunValue}}">{{end}} <button type="submit">Search</button></form></div>
{{if .ProblemsNote}}<p class="label">{{.ProblemsNote}}</p>{{end}}{{if .NoProblems}}<p>{{.NoProblems}}</p>{{end}}{{if .NoMatch}}<p>{{.NoMatch}}</p>{{end}}
<div class="tr-notes label"><span>{{.NoteShort}}</span> <details class="tr-hint"><summary aria-label="More about this page">?</summary><p>{{.Note}}</p><p>Search accepts letters, digits and . _ : / - up to 64 characters; it looks only at the masked text this page shows, never inside a masked value.</p></details></div>{{if .Partial}}<p class="label">{{.Partial}}</p>{{end}}{{if .Trimmed}}<p class="label">{{.Trimmed}}</p>{{end}}{{with .OlderGroup}}<details class="tr-older"><summary>{{.Summary}}</summary><ul class="tr-older-list">{{range .Runs}}<li class="tr-run-line" id="{{.Anchor}}">Run {{.N}}: <span class="{{.StateClass}}">{{.StateText}}</span>{{if .Denials}} <span class="{{.DenialClass}}">{{.Denials}}</span>{{end}} <time datetime="{{.StartedI}}">{{.Started}}</time>, {{.Duration}}{{if .OnlyHref}} <a href="{{.OnlyHref}}">Open run {{.N}}</a>{{end}}</li>{{end}}</ul></details>
{{end}}{{range .Runs}}<section class="card tr-run" id="{{.Anchor}}" aria-labelledby="{{.Anchor}}-h">
<header class="tr-run-head"><h2 id="{{.Anchor}}-h">Run {{.N}}</h2> <span class="{{.StateClass}}">{{.StateText}}</span>{{if .Denials}} <span class="{{.DenialClass}}">{{.Denials}}</span>{{end}} <span class="tr-run-meta">started <time datetime="{{.StartedI}}">{{.Started}}</time>, duration {{.Duration}}, cost {{.Cost}}</span></header>
{{if .Denials}}<p class="tr-denied">{{.Denials}}: the run ended on a permission denial; a denied call shown on this page carries the denied chip, and the reason of a denial is not recorded.</p>{{end}}
<div class="tr-prompt"><p class="label">Prompt, {{.Source}}</p><div class="msg-text tr-md">{{.PromptHTML}}</div></div>
<ol class="tr-items"{{if .Live}} id="tr-live-items"{{end}}>{{range .Items}}{{if .Prose}}<li class="tr-prose"><div class="msg-text tr-md">{{.HTML}}</div></li>
{{else if .Tool}}<li class="tr-tool"><span class="badge">{{.Name}}</span>{{if .PathText}} <code>{{.PathText}}</code>{{end}} <span class="tr-outcome{{if .OutcomeClass}} {{.OutcomeClass}}{{else}} label{{end}}">{{.Outcome}}</span>{{if .InputHref}} <a href="{{.InputHref}}">show input</a> <a href="{{.OutputHref}}">show output</a>{{end}}</li>
{{else if .Label}}<li class="tr-note label">{{.Note}}</li>
{{end}}{{end}}</ol>
{{if .More}}<p class="label">{{.More}}</p>{{end}}
</section>
{{end}}{{if .Follow}}<div id="tr-live-runs"></div>
<div id="tr-live" hidden data-tail="{{.TailHref}}" data-after="{{.After}}"><p class="label">Following live: new entries are added below while you are at the end of the page.</p><p id="tr-live-say" class="label" aria-live="polite"></p></div>
{{end}}{{end}}</div>
{{with .Rail}}<aside class="tr-rail" aria-labelledby="rail-h">
<div class="card">
<h2 id="rail-h">Session at a glance</h2>
<p>Tokens: not recorded</p>
{{if .PartialNote}}<p class="label">{{.PartialNote}}</p>
{{end}}
<h3>Tool calls</h3>
{{if .Tools}}<ul class="tr-rail-tools">{{range .Tools}}<li>{{.Name}} ×{{.Count}}</li>
{{end}}</ul>{{if .MoreTools}}<p class="label">{{.MoreTools}}</p>{{end}}{{else}}<p class="label">No main-thread tool call is recorded.</p>{{end}}
{{if .Subagent}}<p class="label">{{.Subagent}}</p>{{end}}{{if .Unknown}}<p class="label">{{.Unknown}}</p>{{end}}
<h3>Changes in the session</h3>
<p class="label">Counts from the main thread's edit tool calls, not a diff of the disk; the edits of subagent threads are not listed; no text of a change is shown.</p>
{{if .Files}}<ul class="tr-rail-files">{{range .Files}}<li><code>{{.Path}}</code>{{if .Add}} +{{.Add}}{{end}}{{if .Rem}} −{{.Rem}}{{end}}{{if .Bar}} <span aria-hidden="true">{{.Bar}}</span>{{end}}{{if .What}} ({{.What}}){{end}}</li>
{{end}}</ul>{{end}}{{if .MoreFiles}}<p class="label">{{.MoreFiles}}</p>{{end}}{{if .Unattributed}}<p class="label">{{.Unattributed}}</p>{{end}}{{if .NoChanges}}<p class="label">No edit or write is recorded.</p>{{end}}
<h3>Start evidence, run {{.EvRun}}</h3>
{{if .EvNone}}<p class="label">Start evidence is not recorded for this run.</p>{{else}}<ul class="tr-rail-evidence">{{range .EvLines}}<li>{{.Text}}</li>
{{end}}</ul>{{end}}
</div>
</aside>{{end}}</div>
</section>{{end}}{{with .TranscriptPart}}<section class="transcript-part cards" aria-labelledby="h-main">
<h1 id="h-main">{{.Heading}}</h1>
<p class="links"><a href="{{.BackHref}}">Back to the transcript</a> <span class="label">item <code>{{.Item}}</code> of session <code>{{.ID}}</code></span></p>
<div class="card">
<p class="label">{{.Note}}</p>
{{if .Recorded}}<pre class="msg-text" id="tr-part-text">{{.Text}}</pre>
{{if .Cut}}<p class="label">{{.PartLabel}} cut at 4 KiB.{{if not .Text}} It has no space or line break to cut at, so none of it is shown.{{end}}</p>{{end}}{{else}}<p>{{.PartLabel}} not recorded: the Bridge's history store holds none for this tool call.</p>{{end}}
</div>
</section>{{end}}
{{if .BackHref}}<p><a href="{{.BackHref}}">Back to the session</a></p>{{end}}
{{if .AuditPage}}<section class="audit cards" aria-labelledby="h-main">
<h1 id="h-main">Audit</h1>
<div class="card">
{{if .AuditMsg}}<p class="label">{{.AuditMsg}}</p>{{end}}
{{if .AuditOn}}<div class="filters" id="filters" hidden><label for="audit-filter">Filter</label> <input class="input" type="search" id="audit-filter" maxlength="64" autocomplete="off"></div>
{{if .Audit}}<div class="table-wrap" tabindex="0" role="region" aria-labelledby="h-main"><table class="audit-feed">
<caption class="visually-hidden">The audit ring of this Bridge process, newest first</caption>
<thead><tr><th scope="col">Time</th><th scope="col">Event</th><th scope="col">Outcome</th><th scope="col">Error</th><th scope="col">Session</th><th scope="col">Execution</th><th scope="col">Principal</th><th scope="col">Other</th></tr></thead>
<tbody id="audit-rows">
{{range .Audit}}<tr><td>{{.Time}}</td><td><span class="{{.EventClass}}" title="{{.Event}}">{{.EventLabel}}</span></td><td>{{if .OutcomeLabel}}<span class="{{.OutcomeClass}}" title="{{.Outcome}}">{{.OutcomeLabel}}</span>{{end}}</td><td>{{.Error}}</td><td>{{.Session}}</td><td>{{.Execution}}</td><td>{{.Principal}}</td><td>{{.Other}}</td></tr>
{{end}}</tbody></table></div>
{{if .AuditPager.Show}}<nav aria-label="Audit pages"><p class="label">{{.AuditPager.Range}}</p>
{{if .AuditPager.NewerHref}}<a class="btn" href="{{.AuditPager.NewerHref}}">Newer entries</a> {{end}}{{if .AuditPager.OlderHref}}<a class="btn" href="{{.AuditPager.OlderHref}}">Older entries</a>{{end}}</nav>{{end}}
{{end}}{{end}}
</div>
</section>{{end}}
{{if .SessionsFoot}}<p class="foot label" id="sessions-foot"><a href="/sessions">All sessions</a> <a href="/executions">Executions</a> <a href="/audit">Audit</a></p>
{{end}}</main>` + sideClose + `
{{range .Scripts}}<script src="{{.}}"></script>
{{end}}</body>
</html>
{{define "diffview"}}<div class="diff-block"><p class="label"><span class="badge label-{{.LabelClass}}">{{.Label}}</span> {{.Scope}}{{if .Reason}} ({{.Reason}}){{end}}{{if .Totals}}. {{.Totals}}{{end}}</p>
{{if .Redaction}}<p class="label">{{.Redaction}}</p>{{end}}
{{if .Files}}<ul class="files">{{range .Files}}<li>{{.StatusWord}} <code>{{.Path}}</code> <span class="stat-add">+{{.Additions}}</span> <span class="stat-del">-{{.Deletions}}</span>{{if .ShowBar}} <svg class="statbar" viewBox="0 0 100 6" preserveAspectRatio="none" aria-hidden="true" focusable="false"><rect class="bar-add" x="0" width="{{.BarAdd}}" y="0" height="6"/><rect class="bar-del" x="{{.BarAdd}}" width="{{.BarDel}}" y="0" height="6"/></svg>{{end}}</li>
{{end}}</ul>{{end}}
{{range $i, $f := .Files}}<details class="file"{{if eq $i 0}} open{{end}}><summary>{{$f.Path}}</summary>
{{if $f.Note}}<p class="label">{{$f.Note}}</p>{{end}}{{if $f.ShowPatch}}<pre class="diff">{{range $f.Lines}}<span class="{{.Class}}">{{.Text}}</span>{{end}}</pre>{{end}}</details>
{{end}}{{if .More}}<p class="label">{{.More}}</p>{{end}}</div>{{end}}
{{define "report"}}{{range .Sentences}}<p class="report">{{.}}</p>
{{end}}<dl class="kv">
{{range .Rows}}<dt>{{.Label}}</dt><dd>{{template "parts" .Parts}}</dd>
{{end}}</dl>
<p class="label">{{.Note}}</p>{{end}}
{{define "livemap"}}{{if .Home.LiveOn}}<section id="live" class="live" aria-labelledby="h-live" hidden><div class="live-bar"><h2 id="h-live" class="home-h">{{t .Lang "live.h"}}</h2><div role="group" aria-label="{{t .Lang "live.view"}}"><button class="btn" type="button" id="live-vm" aria-pressed="true">{{t .Lang "live.vm"}}</button> <button class="btn" type="button" id="live-vl" aria-pressed="false">{{t .Lang "live.vl"}}</button></div></div>
<p id="live-age" class="label" role="status" hidden></p><div class="live-cols"><div id="live-map"><p id="live-more" class="label" role="status" hidden></p><svg id="live-svg" viewBox="-30 -36 420 418" role="group" aria-label="{{t .Lang "live.map.aria"}}"></svg></div><div><h3 id="live-nowh" class="home-h">{{t .Lang "live.list.now"}}</h3><ul id="live-now" class="hrows"></ul><div id="live-latest"><h3 class="home-h">{{t .Lang "live.latest"}}</h3><ul id="live-feed" class="live-feed"></ul></div></div></div>
<script type="application/json" id="live-words">{{liveWords .Lang}}</script></section>{{end}}{{end}}
{{define "hometable"}}{{if .Home.Rows}}<section class="home-table" aria-labelledby="h-table"><h2 id="h-table" class="visually-hidden">{{t .Lang "home.table.aria"}}</h2>
{{if .Home.Filters}}<nav class="ht-filter" aria-label="{{t .Lang "home.table.filter"}}">{{range .Home.Filters}}<a href="{{.Href}}"{{if .Current}} aria-current="page"{{end}}>{{.Text}}</a>{{end}}</nav>
{{end}}<table class="ht"><thead><tr><th scope="col">{{t .Lang "home.table.agent"}}</th><th scope="col">{{t .Lang "home.table.project"}}</th><th scope="col">{{t .Lang "home.table.job"}}</th><th scope="col">{{t .Lang "home.table.state"}}</th><th scope="col">{{t .Lang "home.table.work"}}</th><th scope="col">{{t .Lang "home.table.when"}}</th></tr></thead><tbody>
{{range .Home.Rows}}<tr><th scope="row" class="ht-agent">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<span class="ht-name"><a href="{{.Href}}">{{.Name}}</a>{{if .Kind}}<span class="ht-kind">{{.Kind}}</span>{{end}}</span></th><td class="ht-proj" title="{{.Project}}"><span class="ht-proj-n">{{.Project}}</span></td><td{{if .NoJob}} class="ht-nojob"{{end}}>{{.Job}}</td><td{{if .Working}} class="ht-working"{{end}}>{{.State}}</td><td>{{.Work}}</td><td>{{if .WhenISO}}<time datetime="{{.WhenISO}}" data-loc="day">{{.When}}</time>{{end}}</td></tr>
{{end}}</tbody></table>{{with .Home.ShowAll}}<p class="ht-more"><a href="{{.}}">{{$.Home.ShowAllText}}</a></p>{{end}}</section>{{end}}{{end}}
{{define "perm"}}<span class="{{chipClass .Tone}}">{{.Label}}</span> {{template "parts" .Parts}}{{end}}
{{define "parts"}}{{range .}}{{if eq .Kind "chip"}}<span class="{{chipClass .Tone}}">{{.Text}}</span>{{else if eq .Kind "code"}}<code>{{.Text}}</code>{{else if eq .Kind "time"}}<time datetime="{{.ISO}}" title="{{.Abs}}">{{.Rel}}</time>, {{.Abs}}{{else if eq .Kind "abstime"}}<time datetime="{{.ISO}}" data-abs>{{.Abs}}</time>{{else}}{{.Text}}{{end}}{{end}}{{end}}{{define "livebadges"}}{{range .Badges}}<span class="{{chipClass .Tone}}"{{if .Title}} title="{{.Title}}"{{end}}>{{.Label}}</span> {{end}}{{end}}{{define "live"}}{{template "livebadges" .}}{{if .Text}}<span class="label">{{.Text}}</span>{{end}}{{end}}
`))
