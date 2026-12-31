package dashboard

import (
	"bytes"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// HOME-ACCOUNT (task #2659, D199): the page of the person who is signed in, as the approved F-Account, and the name with its initials at the top right that opens it. What is known is what the gate
// says (X-Cirak-Operator) and what the console's sign-in says of itself; a row appears only for what works.

const accountRoute = "/account"

// initialsOf are up to two capital letters for a name: the first letters of its first two words ("Ada Lovelace" is AL), or its first letter; "" for no name.
func initialsOf(name string) string {
	words := strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	var out []rune
	for _, w := range words {
		r, _ := utf8.DecodeRuneInString(w)
		out = append(out, unicode.ToUpper(r))
		if len(out) == 2 {
			break
		}
	}
	return string(out)
}

type accountRow struct {
	Name, Value, Href string
}

type accountPage struct {
	Title string
	topBar
	Name    string
	Role    string
	Rows    []accountRow
	Links   []accountRow
	SignOut string // the address that ends the console's own sign-in; "" where Cirak cannot do it
	Note    string // who signs a person out when Cirak cannot
}

func (d *dash) accountHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		who := operatorFrom(ctx)
		v := accountPage{Title: "Your account - Cirak", topBar: d.topBarFor(ctx, ""), Name: capText(who, 60), Role: "Owner of this Cirak"}
		if who == "" {
			v.Name = "You"
		}
		through, own := "Your proxy", false
		if d.signin != nil {
			if m, err := d.signin.LoginPage(ctx); err == nil && m.SignIn {
				if m.ReadAs == "oidc" { // everyone comes through the console's own sign-in
					own = true
				}
				if m.Issuer != "" && own {
					through = providerName(m.Issuer)
				}
			}
		}
		if who != "" {
			v.Rows = append(v.Rows, accountRow{Name: "Signed in as", Value: capText(who, 60)})
			v.Rows = append(v.Rows, accountRow{Name: "Through", Value: through})
		}
		if h := capText(gateHost(r), 80); h != "" {
			v.Rows = append(v.Rows, accountRow{Name: "On", Value: h})
		}
		v.Rows = append(v.Rows, accountRow{Name: "You may", Value: "See and change everything"}) // ADR-044's role, today the one fixed owner
		v.Links = append(v.Links, accountRow{Name: "Appearance", Value: "Light, dark or your device", Href: settingsRoute})
		if d.audit != nil {
			v.Links = append(v.Links, accountRow{Name: "What you did", Value: "The record of actions", Href: "/audit"})
		}
		switch {
		case own:
			v.SignOut = "/login/oidc/logout"
		case who != "":
			v.Note = "Your proxy signs you out."
		}
		var buf bytes.Buffer
		if accountTemplate.Execute(&buf, v) != nil {
			http.Error(w, "page unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(buf.Bytes())
	})
}

var accountTemplate = template.Must(template.New("account").Funcs(langFuncs).Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">
<script src="/theme.js"></script>
</head>
<body>
<a class="skip" href="#content">{{t .Lang "frame.skip"}}</a>
` + siteHeader + `<main id="content" tabindex="-1" class="wrap account"{{with .ContentEN}} lang="{{.}}"{{end}}>
<section aria-labelledby="h-main" class="cards">
<div class="agent-top"><p class="back"><a href="/">Back to home</a></p>
<header class="agent-head"><span class="who-sq who-big" aria-hidden="true">{{.Initials}}</span><div><h1 id="h-main" class="agent-big">{{.Name}}</h1><p class="agent-line">{{.Role}}</p></div></header></div>
<ul class="srows facts">{{range .Rows}}<li><div class="srow"><span class="sname">{{.Name}}</span><span class="sval">{{.Value}}</span></div></li>
{{end}}</ul>
<ul class="srows acts">{{range .Links}}<li><a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{.Value}}</span></a></li>
{{end}}</ul>
<section class="account-lang" aria-labelledby="h-lang" lang="{{.Lang}}"><h2 id="h-lang" class="home-h">{{t .Lang "account.lang.h"}}</h2><p class="label">{{t .Lang "account.lang.pick"}}</p>
<form method="post" action="/account/language"><p class="need-acts"><button class="btn{{if eq .Lang "en"}} btn--primary{{end}}" type="submit" name="lang" value="en" lang="en"{{if eq .Lang "en"}} aria-current="true"{{end}}>{{t .Lang "account.lang.en"}}</button> <button class="btn{{if eq .Lang "tr"}} btn--primary{{end}}" type="submit" name="lang" value="tr" lang="tr"{{if eq .Lang "tr"}} aria-current="true"{{end}}>{{t .Lang "account.lang.tr"}}</button> <button class="btn" type="submit" name="lang" value="auto">{{t .Lang "account.lang.auto"}}</button></p></form>
<p class="label">{{t .Lang "account.lang.time"}}</p></section>
{{if .SignOut}}<p><a class="btn" href="{{.SignOut}}">Sign out</a></p>{{else if .Note}}<p class="label">{{.Note}}</p>{{end}}
</section>
</main>
</body>
</html>
`))

// hostHeader is the gate's one word for the address the person typed (RC29-EYES, #2813): the Host it accepted against console.hosts, lower-case. The dashboard is addressed with a stand-in
// authority behind the gate, so its own r.Host says nothing of the person's address; the gate alone writes this header (what a client sends under the name is dropped).
const hostHeader = "X-Cirak-Host"

var hostShape = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

// gateHost is that host, or "" when the request has none or it is not a plain DNS name (then the page has no "On" row: nothing is guessed from the authority of the request).
func gateHost(r *http.Request) string {
	h := strings.ToLower(r.Header.Get(hostHeader))
	if h == "" || len(h) > 253 || !hostShape.MatchString(h) {
		return ""
	}
	return h
}
