package dashboard

// v6RowDef is the one list row of the new look (ONE-AGENT D267 point 4, V6-4): Home, History and every list of agents draw it. A row with no address is not a link.
const v6RowDef = `{{define "v6row"}}<li>{{if .Href}}<a class="row{{if .Running}} run{{end}}" href="{{.Href}}">{{else}}<div class="row{{if .Running}} run{{end}}">{{end}}{{if .FaceSrc}}<span class="face"><img src="{{.FaceSrc}}" alt="" width="44" height="44"></span>{{else}}<span class="face" aria-hidden="true">{{.Letter}}</span>{{end}}
<span><b class="one">{{.Name}}</b>
<small class="one">{{.Where}}</small></span>
<span class="w"><span class="one{{if .NoJob}} soft{{end}}">{{.Job}}</span>
<small class="one{{if eq .Tone "act"}} act{{else if eq .Tone "bad"}} badt{{end}}">{{.Now}}</small></span>
<span class="t num">{{if .WhenISO}}<time datetime="{{.WhenISO}}" data-loc="{{.Loc}}">{{.When}}</time>{{else}}{{.When}}{{end}}</span>{{if .Href}}</a>{{else}}</div>{{end}}</li>{{end}}`
