package dashboard

import "html/template"

// siteHeader is the top bar of EVERY page (task #1646): the shell, the profile pages, the extension page and the add-a-worker page all include this one text, so the
// menu, the current item, the token chip, the theme button cannot differ between them. It reads .Active, .Operator, .TopLabel, .TopBadge and
// .Profiles (the shell's page, and topBar embedded in the other views). Nothing in it is inline.
const siteHeader = `<header class="topbar"><div class="wrap bar">
<span class="brand">cirak</span>
<nav aria-label="Main"><ul>
{{range .Places}}<li><a href="{{.Href}}"{{if .Current}} aria-current="page"{{end}}>{{.Label}}</a></li>
{{end}}</ul></nav>
<details class="menu" id="menu" open data-narrow="60rem"><summary>More</summary><div class="menu-body"><div class="menu-extra">
{{if .Operator}}<span class="label" id="operator">{{.Operator}}</span>
{{end}}{{if .TopLabel}}<span class="label" id="instance">{{.TopLabel}}</span>
{{end}}{{with .DiskBadge}}<span class="{{.Class}}" title="{{.Title}}">{{.Text}}</span>
{{end}}{{with .TopBadge}}<span class="{{.Class}}" title="{{.Title}}">{{.Text}}</span>
{{end}}<button class="btn" type="button" id="theme" title="Switch between the dark and the light theme" hidden>Theme</button>
</div></div></details>
{{with .DiskBadge}}<span class="{{.Class}} tok-row" title="{{.Title}}">{{.Text}}</span>
{{end}}{{with .TopBadge}}{{if .Soon}}<span class="{{.Class}} tok-row" title="{{.Title}}">{{.Text}}</span>
{{end}}{{end}}</div>{{with .Section}}<nav class="wrap subnav" aria-label="This place"><ul>
{{range .}}<li><a href="{{.Href}}"{{if .Current}} aria-current="page"{{end}}>{{.Label}}</a></li>
{{end}}</ul></nav>{{end}}</header>
`

// The page shell of ADR-023 Amendment A1 (A1.3, A1.5): a skip link, a top bar with the destinations that
// exist, one main landmark with one h1, and the sessions screen (A1.4 item 1). Every page of the dashboard
// goes through this one template; nothing in it is inline (no style attribute, no event handler, no inline
// script), so the CSP of section 3 needs no hash and no nonce. Everything that comes from a Source is
// escaped by html/template; no value is ever converted to template.HTML, template.JS or template.URL.
//
// The session detail and the audit page keep their S0 content inside the shell until slices S2 and S3
// redesign them; the headings, captions and column scopes already follow A1.5.
var pageTemplate = template.Must(template.New("page").Funcs(template.FuncMap{"chipClass": chipClass, "redactionLine": func() string { return redactionLine }}).Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<meta name="description" content="The sessions, executions and audit trail of this Cirak instance.">
<link rel="stylesheet" href="/dashboard.css">
<script src="/theme.js"></script>
</head>
<body>
<a class="skip" href="#content">Skip to content</a>
` + siteHeader + `<main id="content" tabindex="-1" class="wrap"{{if .Poll}} data-poll="{{.Poll}}"{{if .PollHarness}} data-harness="{{.PollHarness}}" data-session="{{.PollID}}" data-sig="{{.Sig}}"{{end}}{{end}}>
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
{{if .OverviewPage}}<section aria-labelledby="h-main" class="cards home">
<h1 id="h-main">{{with .Home.Heading}}{{.}}{{else}}Overview{{end}}</h1>
{{if .Home.Any}}<div class="home-grid{{if and .Home.Needs (or .Home.Working .Home.Finished)}} home-grid--two{{end}}">
{{if .Home.Needs}}<div class="home-main"><ul class="needs" aria-label="What needs your yes">
{{range .Home.Needs}}<li class="need">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<div class="need-body"><h2 class="need-title">{{.Title}}</h2><p class="need-sub">{{.Sub}}</p>{{if .Merge}}<p class="need-acts"><button class="btn btn--primary" type="button" data-merge="merge" data-project="{{.Merge.Project}}" data-request="{{.Merge.Request}}" hidden>Merge</button> <button class="btn" type="button" data-merge="decline" data-project="{{.Merge.Project}}" data-request="{{.Merge.Request}}" hidden>Decline</button> <a class="btn" href="{{.Merge.SeeHref}}" rel="noopener noreferrer">See {{.Merge.FilesText}}</a> <span class="label">Commit <code>{{.Merge.Commit}}</code></span></p><p class="label" role="status" aria-live="polite" data-merge-result></p>{{else if .Link}}<p class="need-acts"><a class="btn btn--primary" href="{{.Href}}">{{.Link}}</a></p>{{end}}</div></li>
{{end}}</ul>{{with $.Home.More}}<p class="label">{{.}}</p>{{end}}</div>{{end}}
{{if or .Home.Working .Home.Finished}}<div class="home-side">{{if .Home.Working}}<section aria-labelledby="h-working"><h2 id="h-working" class="home-h">Working now</h2><ul class="hrows">
{{range .Home.Working}}<li><a class="hrow" href="{{.Href}}">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<span class="hrow-text"><span class="hrow-name">{{.Name}}</span><span class="hrow-quiet">{{.Quiet}}</span></span></a></li>
{{end}}</ul></section>{{end}}{{if .Home.Finished}}<section aria-labelledby="h-finished"><h2 id="h-finished" class="home-h">Finished today</h2><ul class="hrows">
{{range .Home.Finished}}<li><a class="hrow" href="{{.Href}}">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<span class="hrow-text"><span class="hrow-name">{{.Name}}</span><span class="hrow-quiet">{{.Quiet}}</span></span><time class="hrow-when" datetime="{{.WhenISO}}" data-loc="t">{{.When}}</time></a></li>
{{end}}</ul></section>{{end}}</div>{{end}}
</div>{{end}}
<div class="toolbar"><a class="btn btn--primary" href="/">Refresh</a><span class="label" id="status">{{if .StatusISO}}Updated <time datetime="{{.StatusISO}}" title="{{.StatusAbs}}">{{.StatusRel}}</time>{{end}}</span></div>
{{with .State}}<div class="{{.Class}}"><h2>{{.Heading}}</h2><p>{{.Text}}</p>{{if .LinkHref}}<a class="btn" href="{{.LinkHref}}">{{.LinkText}}</a>{{end}}</div>
{{else}}{{if .Home.Any}}<details class="rest"><summary>Everything since the Bridge started</summary>{{end}}{{with .Overview}}<div class="card overview">
{{if .Hero.Empty}}<p>No executions since the Bridge started.</p>
{{else}}<p class="hero">{{if .Hero.Href}}<a class="hero-link" href="{{.Hero.Href}}" aria-label="{{.Hero.Running}} running now: show the sessions"><span class="hero-num">{{.Hero.Running}}</span></a>{{else}}<span class="hero-num">{{.Hero.Running}}</span>{{end}} <span class="hero-text">running now{{if .Hero.Qualifier}}, <span class="hero-qual">{{.Hero.Qualifier}}</span>{{end}}</span></p>
{{end}}{{if .WindowEmpty}}<p class="label">No executions in the last 24 hours.</p>{{else if .StateBar}}<div class="ob">
<h2 class="ob-title">State of the last 24 h (executions)</h2>
<svg class="ob-bar" viewBox="0 0 1000 16" preserveAspectRatio="none" aria-hidden="true" focusable="false">{{range .StateBar.Segments}}<rect class="{{.Class}}" x="{{.X}}" y="0" width="{{.W}}" height="16"/>{{end}}</svg>
<p class="ob-caption">Bars start at zero; the five counts sum to the whole.</p>
<ul class="ob-legend" aria-label="State of the last 24 hours">{{range .Legend}}<li>{{if .Href}}<a class="ob-link" href="{{.Href}}"><span class="ob-swatch ob-{{.Key}}"></span> <span class="ob-word">{{.Label}}</span> <span class="num">{{.Count}}</span></a>{{else}}<span class="ob-swatch ob-{{.Key}}"></span> <span class="ob-word">{{.Label}}</span> <span class="num">{{.Count}}</span>{{end}}</li>
{{end}}</ul>
</div>{{end}}
</div>{{if .FleetEmpty}}<section class="card" aria-labelledby="h-fleet"><h2 id="h-fleet">Last 24 h by session</h2><p class="label">No executions in the last 24 hours.</p></section>{{else if .Fleet}}<section class="card" aria-labelledby="h-fleet">
<h2 id="h-fleet">Last 24 h by session</h2>
<p class="label">{{.Caption}}</p>
<svg class="tl-defs" width="0" height="0" aria-hidden="true" focusable="false"><defs><pattern id="tl-hatch" width="6" height="6" patternUnits="userSpaceOnUse" patternTransform="rotate(45)"><line class="hatch-line" x1="0" y1="0" x2="0" y2="6"/></pattern></defs></svg>
<figure class="fleet" role="group" aria-label="{{.Fleet.Summary}}">
<ol class="fleet-rows">
{{range .Fleet.Lanes}}<li class="fleet-lane"><span class="fleet-label">{{if .Repo}}<span class="fleet-repo" title="{{.Repo}}">{{.Repo}}</span> {{end}}{{if .Href}}<a href="{{.Href}}">{{.Title}}</a>{{else}}{{.Title}}{{end}} <span class="{{.StateClass}}" title="{{.State}}">{{.StateLabel}}</span></span><svg class="fleet-track" viewBox="0 0 1000 20" preserveAspectRatio="none" focusable="false"><line class="tl-base" x1="0" y1="10" x2="1000" y2="10"/>{{range .Bars}}<rect class="{{.Class}}" x="{{.X}}" y="4" width="{{.W}}" height="12"><title>{{.Title}}</title></rect>{{if .Clipped}}<polygon class="tl-notch" points="0,4 8,10 0,16"/>{{end}}{{end}}</svg></li>
{{end}}</ol>
<div class="tl-axis"><span class="tl-ticks"><span>{{.Fleet.AxisStart}}</span><span>{{.Fleet.AxisMiddle}}</span><span>now</span></span></div>
</figure>
{{if .Fleet.MoreSessions}}<p class="label">{{.Fleet.MoreSessions}}</p>{{end}}
</section>{{end}}{{if .Agents}}<section class="card" aria-labelledby="h-agents">
<h2 id="h-agents">Agents</h2>
<div class="table-wrap" tabindex="0" role="region" aria-labelledby="h-agents"><table class="repos agents">
<caption class="visually-hidden">Agent workspaces: the homes of the agents that work on a project, with the state of each session</caption>
<thead><tr><th scope="col">Agent</th><th scope="col">Project</th><th scope="col">Harness</th><th scope="col">Sessions</th><th scope="col">Last activity</th>{{if .Editor}}<th scope="col">Editor</th>{{end}}</tr></thead>
<tbody>
{{range .Agents}}<tr><td>{{if .Href}}<a href="{{.Href}}" title="{{.Root}}">{{.Label}}</a>{{else}}<span title="{{.Root}}">{{.Label}}</span>{{end}}</td><td>{{if .Project}}{{.Project}}{{else}}-{{end}}</td><td>{{if .Harness}}<span class="badge">{{.Harness}}</span>{{else}}-{{end}}</td><td>{{range .StateChips}}{{if .Href}}<a class="{{.Class}} chip-link" href="{{.Href}}" title="{{.Raw}}">{{.Count}} {{.Label}}</a>{{else}}<span class="{{.Class}}" title="{{.Raw}}">{{.Count}} {{.Label}}</span>{{end}} {{end}}</td><td>{{if .LastISO}}<time datetime="{{.LastISO}}" title="{{.LastAbs}}">{{.LastRel}}</time>{{else}}-{{end}}</td>{{if $.Overview.Editor}}<td>{{if .CodeHref}}<a class="nowrap" href="{{.CodeHref}}" rel="noopener noreferrer">Open in VS Code</a>{{end}}</td>{{end}}</tr>
{{end}}</tbody></table></div>
</section>{{end}}<section class="card" aria-labelledby="h-repos">
<h2 id="h-repos">Repositories</h2>
{{if .Repos}}<div class="table-wrap" tabindex="0" role="region" aria-labelledby="h-repos"><table class="repos">
<caption class="visually-hidden">Repositories of the sessions this Bridge lists, with the state of each session</caption>
<thead><tr><th scope="col">Repository</th><th scope="col">Sessions</th><th scope="col">Last activity</th>{{if .Editor}}<th scope="col">Editor</th>{{end}}</tr></thead>
<tbody>
{{range .Repos}}<tr><td>{{if .Href}}<a href="{{.Href}}"{{if .Root}} title="{{.Root}}"{{end}}>{{.Name}}</a>{{else if .Root}}<span title="{{.Root}}">{{.Name}}</span>{{else}}{{.Name}}{{end}}</td><td>{{range .StateChips}}{{if .Href}}<a class="{{.Class}} chip-link" href="{{.Href}}" title="{{.Raw}}">{{.Count}} {{.Label}}</a>{{else}}<span class="{{.Class}}" title="{{.Raw}}">{{.Count}} {{.Label}}</span>{{end}} {{end}}</td><td>{{if .LastISO}}<time datetime="{{.LastISO}}" title="{{.LastAbs}}">{{.LastRel}}</time>{{else}}-{{end}}</td>{{if $.Overview.Editor}}<td>{{if .CodeHref}}<a class="nowrap" href="{{.CodeHref}}" rel="noopener noreferrer">Open in VS Code</a>{{end}}</td>{{end}}</tr>
{{end}}</tbody></table></div>{{else}}<p>No repositories listed: this Bridge lists no session you may see.</p>{{end}}
</section>{{end}}{{if .Home.Any}}</details>{{end}}{{end}}
</section>{{end}}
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
<h1 id="h-main">About and health</h1>
<div class="card">
<div class="toolbar">
<a class="btn btn--primary" href="{{.RefreshHref}}">Refresh</a>
<span class="label" id="status">{{if .StatusISO}}Updated <time datetime="{{.StatusISO}}" title="{{.StatusAbs}}">{{.StatusRel}}</time>{{end}}</span>
</div>
{{with .State}}<div class="{{.Class}}"><h2>{{.Heading}}</h2><p>{{.Text}}</p>{{if .LinkHref}}<a class="btn" href="{{.LinkHref}}">{{.LinkText}}</a>{{end}}</div>
{{else}}<dl class="kv">
{{range .HealthRows}}<dt>{{.Label}}</dt><dd>{{template "parts" .Parts}}</dd>
{{end}}</dl>
<p class="label">Reachability is the outcome of the last session-list read: this page makes no native probe of its own.</p>{{end}}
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
</main>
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
{{define "perm"}}<span class="{{chipClass .Tone}}">{{.Label}}</span> {{template "parts" .Parts}}{{end}}
{{define "parts"}}{{range .}}{{if eq .Kind "chip"}}<span class="{{chipClass .Tone}}">{{.Text}}</span>{{else if eq .Kind "code"}}<code>{{.Text}}</code>{{else if eq .Kind "time"}}<time datetime="{{.ISO}}" title="{{.Abs}}">{{.Rel}}</time>, {{.Abs}}{{else if eq .Kind "abstime"}}<time datetime="{{.ISO}}" data-abs>{{.Abs}}</time>{{else}}{{.Text}}{{end}}{{end}}{{end}}{{define "livebadges"}}{{range .Badges}}<span class="{{chipClass .Tone}}"{{if .Title}} title="{{.Title}}"{{end}}>{{.Label}}</span> {{end}}{{end}}{{define "live"}}{{template "livebadges" .}}{{if .Text}}<span class="label">{{.Text}}</span>{{end}}{{end}}
`))
