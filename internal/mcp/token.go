package mcp

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/oauthstore"
)

// ADR-039 S3: POST /token. The code exchange (authorization_code, PKCE S256, the exact redirect and resource) and the refresh rotation (refresh_token, the grace window, the revocation of a
// spent token). Called server to server (no Origin), by a confidential client that authenticates with a secret in the body or in a Basic header. Nothing is answered unless the Bridge opened a
// store; the boundary has already refused the path otherwise. No secret, code or token is written to a log, an audit line or an error.

const maxTokenBody = 4096

// the parameter names of each grant, each admitted once; any other name is invalid_request, as on /authorize.
var (
	tokenCommon  = map[string]bool{"grant_type": true, "client_id": true, "client_secret": true, "resource": true}
	tokenCodeP   = map[string]bool{"code": true, "redirect_uri": true, "code_verifier": true}
	tokenRefresh = map[string]bool{"refresh_token": true, "scope": true}
)

type tokenReply struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
}

type tokenFailure struct {
	Error       string `json:"error"`
	Description string `json:"error_description,omitempty"`
}

func tokenHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
	h.Set("X-Content-Type-Options", "nosniff")
}

func tokenJSON(w http.ResponseWriter, status int, v any) {
	tokenHeaders(w)
	w.WriteHeader(status)
	b, _ := json.Marshal(v)
	_, _ = w.Write(append(b, '\n'))
}

func (s *Server) tokenFail(w http.ResponseWriter, status int, code, desc, reason string, basic bool, fields ...any) {
	slog.Info("oauth", append([]any{"event", "oauth_token", "outcome", "refused", "reason", reason}, fields...)...)
	if status == http.StatusUnauthorized && basic {
		w.Header().Set("WWW-Authenticate", `Basic realm="cirak", charset="UTF-8"`)
	}
	tokenJSON(w, status, tokenFailure{Error: code, Description: desc})
}

// tokenForm reads the body, each name once, and says whether it is well formed.
func tokenForm(r *http.Request) (map[string]string, bool) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/x-www-form-urlencoded" {
		return nil, false
	}
	b, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, maxTokenBody))
	if err != nil || len(b) == 0 {
		return nil, false
	}
	out := map[string]string{}
	for _, pair := range strings.Split(string(b), "&") {
		k, v, _ := strings.Cut(pair, "=")
		name, err1 := url.QueryUnescape(k)
		val, err2 := url.QueryUnescape(v)
		if err1 != nil || err2 != nil || name == "" {
			return nil, false
		}
		if _, dup := out[name]; dup {
			return nil, false
		}
		out[name] = val
	}
	return out, true
}

// basicCreds reads an Authorization: Basic header (RFC 6749 2.3.1: the id and the secret are form-encoded before the base64). present says a header was sent at all.
func basicCreds(r *http.Request) (c oauthstore.ClientCreds, present, ok bool) {
	hs := r.Header.Values("Authorization")
	if len(hs) == 0 {
		return c, false, true
	}
	if len(hs) > 1 {
		return c, true, false
	}
	scheme, rest, found := strings.Cut(hs[0], " ")
	if !found || !strings.EqualFold(scheme, "Basic") {
		return c, true, false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rest))
	if err != nil {
		return c, true, false
	}
	id, secret, found := strings.Cut(string(raw), ":")
	if !found {
		return c, true, false
	}
	idv, err1 := url.QueryUnescape(id)
	sv, err2 := url.QueryUnescape(secret)
	if err1 != nil || err2 != nil {
		return c, true, false
	}
	return oauthstore.ClientCreds{ID: idv, Secret: sv}, true, true
}

// serveToken answers /token after the boundary admitted it.
func (s *Server) serveToken(w http.ResponseWriter, r *http.Request) {
	if s.OAuth == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		s.tokenFail(w, http.StatusMethodNotAllowed, "invalid_request", "POST only", "method", false)
		return
	}
	form, ok := tokenForm(r)
	if !ok {
		s.tokenFail(w, http.StatusBadRequest, "invalid_request", "the body must be one application/x-www-form-urlencoded form, each name once", "form", false)
		return
	}
	creds, hasBasic, ok := basicCreds(r)
	if !ok {
		s.tokenFail(w, http.StatusUnauthorized, "invalid_client", "client authentication failed", "client", true)
		return
	}
	if hasBasic {
		if _, has := form["client_secret"]; has {
			s.tokenFail(w, http.StatusBadRequest, "invalid_request", "one client authentication method only", "two_methods", false)
			return
		}
		if id, has := form["client_id"]; has && id != creds.ID {
			s.tokenFail(w, http.StatusBadRequest, "invalid_request", "the client_id is not the authenticated client", "client_mismatch", false)
			return
		}
	} else {
		creds = oauthstore.ClientCreds{ID: form["client_id"], Secret: form["client_secret"]}
	}
	gt := form["grant_type"]
	var allowed map[string]bool
	switch gt {
	case "authorization_code":
		allowed = tokenCodeP
	case "refresh_token":
		allowed = tokenRefresh
	default:
		s.tokenFail(w, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token", "grant_type", hasBasic)
		return
	}
	for name := range form {
		if !tokenCommon[name] && !allowed[name] {
			s.tokenFail(w, http.StatusBadRequest, "invalid_request", "the request has a parameter this grant does not take", "parameter", false, "grant_type", gt)
			return
		}
	}
	var res oauthstore.TokenResult
	var err error
	if gt == "authorization_code" {
		res, err = s.OAuth.ExchangeCode(creds, oauthstore.CodeExchange{Code: form["code"], Redirect: form["redirect_uri"], Verifier: form["code_verifier"], Resource: form["resource"]})
	} else {
		if sc := form["scope"]; sc != "" && sc != "offline_access" {
			s.tokenFail(w, http.StatusBadRequest, "invalid_scope", "the scope is not one this server grants", "scope", false, "grant_type", gt)
			return
		}
		res, err = s.OAuth.RefreshToken(creds, form["refresh_token"], form["resource"])
	}
	if err != nil {
		var te *oauthstore.TokenError
		if !errors.As(err, &te) {
			s.tokenFail(w, http.StatusServiceUnavailable, "temporarily_unavailable", "", "internal", false, "grant_type", gt)
			return
		}
		fields := []any{"grant_type", gt}
		if te.Reason != "client" {
			fields = append(fields, "client_id", creds.ID)
		}
		if te.GrantID != "" {
			fields = append(fields, "grant_id", te.GrantID)
		}
		if te.Reason == "reuse_revoked" {
			slog.Warn("oauth", "event", "oauth_token", "outcome", "reuse_revoked", "grant_type", gt, "client_id", creds.ID, "grant_id", te.GrantID)
		}
		s.tokenFail(w, te.Status, te.Code, te.Desc, te.Reason, hasBasic, fields...)
		return
	}
	slog.Info("oauth", "event", "oauth_token", "outcome", res.Outcome, "grant_type", gt, "client_id", res.ClientID, "grant_id", res.GrantID)
	exp := int(time.Until(res.Pair.AccessExpires) / time.Second)
	if exp < 1 {
		exp = 1
	}
	tokenJSON(w, http.StatusOK, tokenReply{AccessToken: res.Pair.Access, TokenType: "Bearer", ExpiresIn: exp, RefreshToken: res.Pair.Refresh})
}
