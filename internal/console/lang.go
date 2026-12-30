package console

import (
	"io"
	"net/http"
	"net/url"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/i18n"
)

// langBodyMax bounds the form of the language choice: "lang=auto" is nine bytes.
const langBodyMax = 128

// langCookieAge is a year: the choice is a setting of the person's browser, not a session.
const langCookieAge = 365 * 24 * 60 * 60

// serveLang is LANG-1b's route (D209): POST /account/language with the form field lang = en, tr or auto. It sets the cookie of the person's language (auto removes it, so
// Accept-Language chooses again) and sends the person back to the account page. It stores nothing and calls no upstream. It has the checks of the other writes, without the custom header
// a plain form cannot set: the exact Host and Origin (required on a POST), Sec-Fetch-Site when the browser sends it, the secret and the identity (or a session of the gate's own login),
// no query, one form content type, a body of a few bytes and a value from the closed list.
func (g *Gate) serveLang(w http.ResponseWriter, r *http.Request, peer string) {
	t := target{template: LangPath}
	host, ok := g.checkHost(r)
	if !ok {
		g.refuse(w, peer, http.StatusForbidden, "host", true, t)
		return
	}
	if v := headerValues(r.Header, "Origin"); len(v) != 1 || v[0] != "https://"+host {
		g.refuse(w, peer, http.StatusForbidden, "origin", true, t)
		return
	}
	op, _, reason := g.authenticate(r)
	if reason != "" {
		g.refuse(w, peer, http.StatusForbidden, reason, true, t)
		return
	}
	t.operator = op
	if v := headerValues(r.Header, "Sec-Fetch-Site"); len(v) > 1 || len(v) == 1 && v[0] != "same-origin" {
		g.refuse(w, peer, http.StatusForbidden, "csrf", true, t)
		return
	}
	if r.URL.RawQuery != "" || r.RequestURI != LangPath {
		g.refuse(w, peer, http.StatusBadRequest, "query", false, t)
		return
	}
	if v := headerValues(r.Header, "Content-Type"); len(v) != 1 || v[0] != "application/x-www-form-urlencoded" {
		g.refuse(w, peer, http.StatusUnsupportedMediaType, "content_type", false, t)
		return
	}
	if !access.WriteAllowed(personOf(op), "", LangPath) {
		g.refuse(w, peer, http.StatusNotFound, "path", false, t)
		return
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, langBodyMax+1))
	if err != nil || len(b) > langBodyMax {
		g.refuse(w, peer, http.StatusRequestEntityTooLarge, "body", false, t)
		return
	}
	form, err := url.ParseQuery(string(b))
	vals := form["lang"]
	if err != nil || len(form) != 1 || len(vals) != 1 {
		g.refuse(w, peer, http.StatusBadRequest, "json", false, t)
		return
	}
	switch vals[0] {
	case "auto":
		clearCookie(w, LangCookie)
	case string(i18n.EN), string(i18n.TR):
		http.SetCookie(w, &http.Cookie{Name: LangCookie, Value: vals[0], Path: "/", MaxAge: langCookieAge, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	default:
		g.refuse(w, peer, http.StatusBadRequest, "json", false, t)
		return
	}
	g.journal(Access{Operator: op, Route: LangPath, Outcome: "allowed"})
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}
