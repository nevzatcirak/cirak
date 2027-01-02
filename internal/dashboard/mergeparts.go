package dashboard

import "html/template"

// The merge request's parts (LAYOUT-5: the overview body that shared this file is gone with the fold it stood in); one definition, parsed into the templates of the pages that carry it.
const mergeChecksDef = `{{define "mergeChecks"}}<details class="rest need-checks"><summary>{{t .Lang "merge.whatChecks"}}</summary><p class="label">{{.Checks}} {{t .Lang "merge.commit"}} <code>{{.Commit}}</code>{{with .Shown}} {{.}}{{end}}</p></details>{{end}}{{define "mergeQuiet"}}<div class="need-quiet">{{template "mergeChecks" .}}{{template "mergeDecline" .}}</div>{{end}}{{define "mergeDecline"}}<p class="decline"><button class="btn-quiet" type="button" data-merge="decline" data-project="{{.Project}}" data-request="{{.Request}}" hidden>{{t .Lang "merge.decline"}}</button></p>{{end}}`

func init() {
	template.Must(pageTemplate.Parse(mergeChecksDef))
	template.Must(projectsTemplate.Parse(mergeChecksDef)) // the agent's Changes tab shows the same card pieces as Home (FIT-FINAL)
}
