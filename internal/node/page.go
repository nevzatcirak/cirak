package node

import "html/template"

type view struct {
	Kind string // setup, login, running, refused, broken
	CSRF string
	Msg  string
	Min  int
}

const styleCSS = `body{margin:0;background:#fff;color:#17262B;font-family:system-ui,sans-serif;line-height:1.4}
header{background:#DDEBEA;padding:18px 24px}main{padding:20px 24px;max-width:560px}h1{margin:0;font-size:30px;font-weight:600}
label{display:block;margin-top:14px}input{font:inherit;padding:6px;width:100%;box-sizing:border-box}button{font:inherit;margin-top:18px;padding:8px 16px}
.hint{color:#3D5357}.msg{color:#8a1c1c;margin-top:14px}`

// The words are the screens' own (E-Password, E-Running): "Choose a password", "It opens this page, on this computer only", "Agents, logins and projects are managed in the main Cirak, not here."
var pageTmpl = template.Must(template.New("p").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><title>cirak on this computer</title><link rel="stylesheet" href="/style.css"></head><body>
<header><span class="hint"><strong>cirak</strong> on this computer</span>
{{if eq .Kind "setup"}}<h1>Choose a password</h1><span class="hint">It opens this page, on this computer only.</span>
{{else if eq .Kind "login"}}<h1>Sign in</h1><span class="hint">It opens this page, on this computer only.</span>
{{else if eq .Kind "running"}}<h1>This computer</h1>
{{else if eq .Kind "refused"}}<h1>That request was refused</h1>
{{else}}<h1>This page cannot open</h1>{{end}}</header>
<main>{{if .Msg}}<p class="msg">{{.Msg}}</p>{{end}}
{{if eq .Kind "setup"}}<form method="post" action="/setup"><input type="hidden" name="csrf" value="{{.CSRF}}">
<label>Setup code<input name="code" autocomplete="off" spellcheck="false"></label><span class="hint">Cirak printed it when it started. It works once.</span>
<label>New password<input type="password" name="password" autocomplete="new-password"></label><span class="hint">At least {{.Min}} characters. Nobody can read it back, you included.</span>
<label>The same password again<input type="password" name="password2" autocomplete="new-password"></label>
<button type="submit">Save the password</button></form>
{{else if eq .Kind "login"}}<form method="post" action="/login"><input type="hidden" name="csrf" value="{{.CSRF}}">
<label>Password<input type="password" name="password" autocomplete="current-password"></label><button type="submit">Sign in</button></form>
{{else if eq .Kind "running"}}<p>Agents, logins and projects are managed in the main Cirak, not here.</p>
<form method="post" action="/logout"><input type="hidden" name="csrf" value="{{.CSRF}}"><button type="submit">Sign out</button></form>
{{else if eq .Kind "refused"}}<p>Open this page again from its own address.</p>{{end}}
</main></body></html>`))
