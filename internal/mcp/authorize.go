package mcp

import (
	"errors"
	"html/template"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/nevzatcirak/cirak/internal/oauthstore"
)

// ADR-039 S2: GET /authorize (the consent page and the pending request) and POST /authorize (the pairing code typed into it). Only the pairing-code path is built; the console approval
// is not (DESIGN-QUESTION on #2013). Nothing here answers unless auth.mode is both or oauth and the Bridge opened a store: the boundary has already refused the path otherwise.

const maxConsentBody = 1024

var consentPage = template.Must(template.New("consent").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Authorize a connection</title>
<meta name="viewport" content="width=device-width, initial-scale=1"><meta name="referrer" content="no-referrer">
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:34rem;margin:3rem auto;padding:0 1rem}dt{font-weight:600;margin-top:.8rem}dd{margin:0;word-break:break-all}code{font-size:1.1em}.n{color:#a00}input[name=code]{font:1.2em monospace;letter-spacing:.1em;width:12em}</style></head>
<body><h1>Authorize a connection</h1>
<p>A client asks to use this Bridge. Nothing is approved until the operator pairs it.</p>
<dl><dt>Client</dt><dd>{{.ClientID}}</dd><dt>Redirect</dt><dd>{{.Redirect}}</dd><dt>Resource</dt><dd>{{.Resource}}</dd><dt>Fingerprint</dt><dd><code>{{.Fingerprint}}</code></dd></dl>
<p>On the host, run <code>cirak oauth pair</code>, choose the request whose fingerprint is the one above, and type the code it prints:</p>
{{if .Refused}}<p class="n" role="alert">The code was refused.</p>{{end}}
<form method="post" action="/authorize" autocomplete="off"><input type="hidden" name="rid" value="{{.ID}}"><input type="hidden" name="ft" value="{{.Token}}">
<p><input name="code" type="text" maxlength="16" autocomplete="off" autocapitalize="characters" spellcheck="false" required autofocus> <button type="submit">Approve</button></p></form>
<p>This request ends after ten minutes.</p></body></html>
`))

type consentView struct {
	oauthstore.PendingInfo
	Token   string
	Refused bool
}

func (s *Server) consentHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	// No form-action: a browser applies it to the redirect that follows the POST, which goes to the client's callback.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
}

func (s *Server) plain(w http.ResponseWriter, code int, msg string) {
	s.consentHeaders(w)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	http.Error(w, msg, code)
}

// serveAuthorize answers /authorize after the boundary admitted it. It never echoes a request value into a response other than through the template's escaping, and a request that cannot be
// told to its client (an unknown client or redirect) is answered here, never redirected.
func (s *Server) serveAuthorize(w http.ResponseWriter, r *http.Request) {
	if s.OAuth == nil {
		http.NotFound(w, r)
		return
	}
	if locked, err := s.OAuth.Locked(); err != nil {
		s.plain(w, http.StatusServiceUnavailable, "unavailable")
		return
	} else if locked {
		slog.Warn("oauth", "event", "oauth_authorize", "outcome", "locked")
		s.plain(w, http.StatusTooManyRequests, "authorization is locked; the operator must run cirak oauth unlock")
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.authorizeGet(w, r)
	case http.MethodPost:
		s.authorizePost(w, r)
	default:
		w.Header().Set("Allow", "GET, POST")
		s.plain(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// parseAuthorizeQuery reads the query the boundary already vetted (known names, each once). Every value is decoded except state, which is kept as it came.
func parseAuthorizeQuery(raw string) oauthstore.AuthRequest {
	var q oauthstore.AuthRequest
	for _, pair := range strings.Split(raw, "&") {
		k, v, _ := strings.Cut(pair, "=")
		name, _ := url.QueryUnescape(k)
		if name == "state" {
			q.RawState = v
			continue
		}
		val, _ := url.QueryUnescape(v)
		switch name {
		case "response_type":
			q.ResponseType = val
		case "client_id":
			q.ClientID = val
		case "redirect_uri":
			q.Redirect = val
		case "code_challenge":
			q.Challenge = val
		case "code_challenge_method":
			q.Method = val
		case "resource":
			q.Resource = val
		case "scope":
			q.Scope = val
		}
	}
	return q
}

func (s *Server) authorizeGet(w http.ResponseWriter, r *http.Request) {
	info, token, err := s.OAuth.Begin(parseAuthorizeQuery(r.URL.RawQuery))
	switch {
	case errors.Is(err, oauthstore.ErrBadRequest):
		slog.Info("oauth", "event", "oauth_authorize", "outcome", "refused")
		s.plain(w, http.StatusBadRequest, "this authorization request is not valid")
		return
	case errors.Is(err, oauthstore.ErrTooManyPending):
		slog.Info("oauth", "event", "oauth_authorize", "outcome", "too_many_pending")
		w.Header().Set("Retry-After", "60")
		s.plain(w, http.StatusServiceUnavailable, "too many authorization requests are waiting; try again in a minute")
		return
	case errors.Is(err, oauthstore.ErrLocked):
		s.plain(w, http.StatusTooManyRequests, "authorization is locked; the operator must run cirak oauth unlock")
		return
	case err != nil:
		s.plain(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	slog.Info("oauth", "event", "oauth_authorize", "outcome", "pending", "request_id", info.ID, "client_id", info.ClientID)
	s.renderConsent(w, http.StatusOK, consentView{PendingInfo: info, Token: token})
}

func (s *Server) renderConsent(w http.ResponseWriter, status int, v consentView) {
	s.consentHeaders(w)
	w.WriteHeader(status)
	_ = consentPage.Execute(w, v)
}

// consentForm reads the three fields of the consent POST, each exactly once, and nothing else.
func consentForm(r *http.Request) (rid, ft, code string, ok bool) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/x-www-form-urlencoded" {
		return "", "", "", false
	}
	b, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, maxConsentBody))
	if err != nil {
		return "", "", "", false
	}
	seen := map[string]bool{}
	for _, pair := range strings.Split(string(b), "&") {
		k, v, _ := strings.Cut(pair, "=")
		name, err1 := url.QueryUnescape(k)
		val, err2 := url.QueryUnescape(v)
		if err1 != nil || err2 != nil || seen[name] {
			return "", "", "", false
		}
		seen[name] = true
		switch name {
		case "rid":
			rid = val
		case "ft":
			ft = val
		case "code":
			code = val
		default:
			return "", "", "", false
		}
	}
	return rid, ft, strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(code)), seen["rid"] && seen["ft"] && seen["code"]
}

func (s *Server) authorizePost(w http.ResponseWriter, r *http.Request) {
	rid, ft, code, ok := consentForm(r)
	if !ok {
		s.plain(w, http.StatusBadRequest, "this form is not valid")
		return
	}
	ap, err := s.OAuth.Approve(rid, ft, code)
	if err != nil {
		slog.Info("oauth", "event", "oauth_authorize", "outcome", "code_refused", "request_id", ridForLog(rid))
		if info, token, live := s.OAuth.Show(rid); live {
			s.renderConsent(w, http.StatusForbidden, consentView{PendingInfo: info, Token: token, Refused: true})
			return
		}
		s.plain(w, http.StatusForbidden, "refused; this request is closed, start again from the client")
		return
	}
	slog.Info("oauth", "event", "oauth_authorize", "outcome", "approved", "request_id", ap.Request, "client_id", ap.ClientID, "approved_by", "pairing_code")
	w.Header().Set("Location", ap.Location)
	w.WriteHeader(http.StatusSeeOther)
}

// ridForLog keeps a request id in the log only when it has the shape of one (a typed value is never logged as it came).
func ridForLog(id string) string {
	if len(id) != 16 {
		return ""
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= '2' && c <= '7') {
			return ""
		}
	}
	return id
}
