package dashboard

import "html/template"

// CONSOLE-FIT-4: "Everything since the Bridge started" (the hero figure, the state bar, the fleet, the agents and the repositories) is no longer on Home; the History page holds it, closed, below the day.
// One definition, parsed into the templates of both pages.
const overviewBodyDef = `{{define "overviewBody"}}{{with .}}<div class="card overview">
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
{{range .Agents}}<tr><td>{{if .Href}}<a href="{{.Href}}" title="{{.Root}}">{{.Label}}</a>{{else}}<span title="{{.Root}}">{{.Label}}</span>{{end}}</td><td>{{if .Project}}{{.Project}}{{else}}-{{end}}</td><td>{{if .Harness}}<span class="badge">{{.Harness}}</span>{{else}}-{{end}}</td><td>{{range .StateChips}}{{if .Href}}<a class="{{.Class}} chip-link" href="{{.Href}}" title="{{.Raw}}">{{.Count}} {{.Label}}</a>{{else}}<span class="{{.Class}}" title="{{.Raw}}">{{.Count}} {{.Label}}</span>{{end}} {{end}}</td><td>{{if .LastISO}}<time datetime="{{.LastISO}}" title="{{.LastAbs}}">{{.LastRel}}</time>{{else}}-{{end}}</td>{{if $.Editor}}<td>{{if .CodeHref}}<a class="nowrap" href="{{.CodeHref}}" rel="noopener noreferrer">Open in VS Code</a>{{end}}</td>{{end}}</tr>
{{end}}</tbody></table></div>
</section>{{end}}<section class="card" aria-labelledby="h-repos">
<h2 id="h-repos">Repositories</h2>
{{if .Repos}}<div class="table-wrap" tabindex="0" role="region" aria-labelledby="h-repos"><table class="repos">
<caption class="visually-hidden">Repositories of the sessions this Bridge lists, with the state of each session</caption>
<thead><tr><th scope="col">Repository</th><th scope="col">Sessions</th><th scope="col">Last activity</th>{{if .Editor}}<th scope="col">Editor</th>{{end}}</tr></thead>
<tbody>
{{range .Repos}}<tr><td>{{if .Href}}<a href="{{.Href}}"{{if .Root}} title="{{.Root}}"{{end}}>{{.Name}}</a>{{else if .Root}}<span title="{{.Root}}">{{.Name}}</span>{{else}}{{.Name}}{{end}}</td><td>{{range .StateChips}}{{if .Href}}<a class="{{.Class}} chip-link" href="{{.Href}}" title="{{.Raw}}">{{.Count}} {{.Label}}</a>{{else}}<span class="{{.Class}}" title="{{.Raw}}">{{.Count}} {{.Label}}</span>{{end}} {{end}}</td><td>{{if .LastISO}}<time datetime="{{.LastISO}}" title="{{.LastAbs}}">{{.LastRel}}</time>{{else}}-{{end}}</td>{{if $.Editor}}<td>{{if .CodeHref}}<a class="nowrap" href="{{.CodeHref}}" rel="noopener noreferrer">Open in VS Code</a>{{end}}</td>{{end}}</tr>
{{end}}</tbody></table></div>{{else}}<p>No repositories listed: this Bridge lists no session you may see.</p>{{end}}
</section>{{end}}{{end}}`

func init() {
	template.Must(pageTemplate.Parse(overviewBodyDef))
	template.Must(histTemplate.Parse(overviewBodyDef))
}

// mergeChecks (CONSOLE-FIT-7) is the one closed piece "What Cirak checks" of a request to merge: the long sentence and the commit the press merges. Home uses it; the Changes tab of an agent takes the same piece.
const mergeChecksDef = `{{define "mergeChecks"}}<details class="rest need-checks"><summary>{{t .Lang "merge.whatChecks"}}</summary><p class="label">{{.Checks}} {{t .Lang "merge.commit"}} <code>{{.Commit}}</code>{{with .Shown}} {{.}}{{end}}</p></details>{{end}}{{define "mergeQuiet"}}<div class="need-quiet">{{template "mergeChecks" .}}{{template "mergeDecline" .}}</div>{{end}}{{define "mergeDecline"}}<p class="decline"><button class="btn-quiet" type="button" data-merge="decline" data-project="{{.Project}}" data-request="{{.Request}}" hidden>{{t .Lang "merge.decline"}}</button></p>{{end}}`

func init() {
	template.Must(pageTemplate.Parse(mergeChecksDef))
	template.Must(projectsTemplate.Parse(mergeChecksDef)) // the agent's Changes tab shows the same card pieces as Home (FIT-FINAL)
}
