package oauthstore

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
)

// ADR-039 S3: the two grants of /token, as the Authorizer (which holds the authorization codes) and the Store (which holds the grants) can make them. No HTTP here: the parsing and the
// answers are internal/mcp's.

// TokenError is a refusal of /token: the RFC 6749 error code and status the client sees, a fixed description, and a closed reason for the audit line. None of them carries a request value.
type TokenError struct {
	Code   string // invalid_client, invalid_grant, invalid_request, invalid_target
	Status int
	Desc   string
	Reason string
	// GrantID is the grant a refusal concerned, when the store knew it (an id, never a token): the audit line of a revocation names it.
	GrantID string
}

func (e *TokenError) Error() string { return "oauth token: " + e.Code + " (" + e.Reason + ")" }

func tokErr(code string, status int, reason, desc string) error {
	return &TokenError{Code: code, Status: status, Reason: reason, Desc: desc}
}

// ClientCreds are the presented client id and secret (post or basic: the HTTP side has chosen).
type ClientCreds struct{ ID, Secret string }

// CodeExchange is a parsed authorization_code request.
type CodeExchange struct{ Code, Redirect, Verifier, Resource string }

// TokenResult is a token answer and what the audit may say of it (ids and a closed outcome, never a token).
type TokenResult struct {
	Pair     Pair
	GrantID  string
	ClientID string
	Outcome  string // issued, refreshed, replayed
}

func (a *Authorizer) clientOK(c ClientCreds) error {
	if c.ID == "" || c.Secret == "" || !a.st.ClientSecretOK(c.ID, c.Secret) {
		return tokErr("invalid_client", 401, "client", "client authentication failed")
	}
	return nil
}

// verifierOK is RFC 7636 4.1: 43 to 128 characters of the unreserved set.
func verifierOK(v string) bool {
	if len(v) < 43 || len(v) > 128 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~') {
			return false
		}
	}
	return true
}

// ExchangeCode spends an authorization code for the first pair of a new grant. The client is authenticated first (a stolen code is not spent by someone without the secret); then the code is
// spent, once, and must belong to this client, this redirect URI byte for byte, this resource and this PKCE verifier (S256), and carries the owner of the consent. Every failure after the code
// was found leaves it spent.
func (a *Authorizer) ExchangeCode(c ClientCreds, x CodeExchange) (TokenResult, error) {
	if err := a.clientOK(c); err != nil {
		return TokenResult{}, err
	}
	if x.Code == "" || x.Redirect == "" || x.Resource == "" || !verifierOK(x.Verifier) {
		return TokenResult{}, tokErr("invalid_request", 400, "request", "the request is missing a parameter or has a malformed one")
	}
	code, ok := a.TakeCode(x.Code)
	if !ok {
		return TokenResult{}, tokErr("invalid_grant", 400, "code", "the authorization code is not valid")
	}
	sum := sha256.Sum256([]byte(x.Verifier))
	switch {
	case subtle.ConstantTimeCompare([]byte(code.ClientID), []byte(c.ID)) != 1:
		return TokenResult{}, tokErr("invalid_grant", 400, "client_binding", "the authorization code is not valid")
	case code.Redirect != x.Redirect:
		return TokenResult{}, tokErr("invalid_grant", 400, "redirect", "the authorization code is not valid")
	case subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(code.Challenge)) != 1:
		return TokenResult{}, tokErr("invalid_grant", 400, "pkce", "the authorization code is not valid")
	case code.Resource != x.Resource:
		return TokenResult{}, tokErr("invalid_target", 400, "resource", "the resource is not the one the code was issued for")
	}
	gid, p, err := a.st.NewGrant(code.Owner, c.ID, code.Redirect, code.Resource)
	switch {
	case errors.Is(err, ErrTooMany), errors.Is(err, ErrFull):
		return TokenResult{}, tokErr("invalid_grant", 400, "limit", "no more grants can be made; the operator must revoke one")
	case err != nil:
		return TokenResult{}, tokErr("invalid_grant", 400, "store", "the grant could not be made")
	}
	return TokenResult{Pair: p, GrantID: gid, ClientID: c.ID, Outcome: "issued"}, nil
}

// RefreshToken rotates a refresh token (Store.Refresh) for an authenticated client. Every failure is invalid_grant; the reason says which, for the audit only.
func (a *Authorizer) RefreshToken(c ClientCreds, refresh, resource string) (TokenResult, error) {
	if err := a.clientOK(c); err != nil {
		return TokenResult{}, err
	}
	if refresh == "" {
		return TokenResult{}, tokErr("invalid_request", 400, "request", "the request is missing a parameter or has a malformed one")
	}
	gi, p, oc, err := a.st.Refresh(c.ID, refresh, resource)
	if err != nil {
		err = withGrant(refreshRefusal(err), gi.ID)
		return TokenResult{}, err
	}
	out := "refreshed"
	if oc == Replayed {
		out = "replayed"
	}
	return TokenResult{Pair: p, GrantID: gi.ID, ClientID: c.ID, Outcome: out}, nil
}

func withGrant(err error, gid string) error {
	var te *TokenError
	if errors.As(err, &te) {
		te.GrantID = gid
	}
	return err
}

// refreshRefusal maps the store's answer to the one the client sees: always invalid_grant (invalid_target for a resource that is not the grant's), the reason only for the audit.
func refreshRefusal(err error) error {
	switch {
	case errors.Is(err, ErrTarget):
		return tokErr("invalid_target", 400, "resource", "the resource is not the grant's")
	case errors.Is(err, ErrReuse):
		return tokErr("invalid_grant", 400, "reuse_revoked", "the refresh token is not valid")
	case errors.Is(err, ErrPrevious):
		return tokErr("invalid_grant", 400, "previous", "the refresh token is not valid")
	case errors.Is(err, ErrRevoked):
		return tokErr("invalid_grant", 400, "revoked", "the refresh token is not valid")
	case errors.Is(err, ErrExpired):
		return tokErr("invalid_grant", 400, "expired", "the refresh token is not valid")
	case errors.Is(err, ErrUnknown):
		return tokErr("invalid_grant", 400, "unknown", "the refresh token is not valid")
	}
	return tokErr("invalid_grant", 400, "store", "the refresh token is not valid")
}

// Lookup is the store's access-token check for /mcp (S4); see Store.Lookup. It reads, never writes: the grant's last use and idle expiry are not moved by a request.
func (a *Authorizer) Lookup(access string) (GrantInfo, error) { return a.st.Lookup(access) }
