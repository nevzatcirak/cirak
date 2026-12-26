package main

import (
	"errors"
	"log"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/oauthstore"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-039 S2: the authorization side of the Bridge. It exists only when auth.mode is both or oauth; in bearer mode nothing here runs and no store file is opened.

// openOAuth opens the grant store of auth.oauth_store and builds the authorizer of the Bridge (the consent page, the pending requests, the pairing). A nil result is bearer mode.
func openOAuth(env func(string) string, cfg ingress) (*oauthstore.Authorizer, error) {
	if cfg.remote == nil || cfg.authMode == security.ModeBearer {
		return nil, nil
	}
	path := env("CIRAK_OAUTH_STORE")
	if path == "" {
		return nil, errors.New("CIRAK_OAUTH_STORE (auth.oauth_store) is required when CIRAK_AUTH_MODE is both or oauth")
	}
	owner := cfg.remote.Principal()
	st, err := oauthstore.Open(path, []string{owner})
	if err != nil {
		return nil, err
	}
	return oauthstore.NewAuthorizer(st, oauthstore.AuthorizerConfig{Origin: cfg.remote.Origin(), Resource: cfg.remote.Origin() + security.PathMCP, Owner: owner}), nil
}

// attachOAuth gives the server the authorizer (the /authorize page) and the admin socket the pairing side. A nil authorizer (bearer mode) changes nothing. Without an admin socket the consent
// can never be approved, so the Bridge says so at start.
func attachOAuth(s *mcp.Server, a *admin.Server, az *oauthstore.Authorizer) {
	if az == nil {
		return
	}
	s.OAuth = az
	if a != nil {
		a.OAuth = oauthPairer{az}
		return
	}
	log.Print("oauth: no admin socket is configured, so `cirak oauth pair` cannot reach this Bridge and no authorization request can be approved")
}

// oauthPairer is the admin socket's view of the authorizer: the operator lists the waiting requests and asks for the pairing code of one.
type oauthPairer struct{ az *oauthstore.Authorizer }

func (p oauthPairer) PendingRequests() []admin.PendingRequest {
	var out []admin.PendingRequest
	for _, r := range p.az.Pending() {
		out = append(out, admin.PendingRequest{ID: r.ID, ClientID: r.ClientID, Redirect: r.Redirect, Resource: r.Resource, Fingerprint: r.Fingerprint, ExpiresAt: r.Expires.UTC().Format(time.RFC3339)})
	}
	return out
}

func (p oauthPairer) Pair(id string) (string, error) { return p.az.Pair(id) }

func (p oauthPairer) Drop(id string) error { return p.az.Drop(id) }
