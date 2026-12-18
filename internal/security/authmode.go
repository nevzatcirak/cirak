package security

import "errors"

// AuthMode is how the Bridge authenticates /mcp (ADR-039, D75): bearer is the one static token of ADR-019 (the default, today's behaviour byte for byte); both accepts
// that token or an OAuth access token; oauth accepts access tokens only.
type AuthMode string

const (
	ModeBearer AuthMode = "bearer"
	ModeBoth   AuthMode = "both"
	ModeOAuth  AuthMode = "oauth"
)

// The paths of the remote boundary in both and oauth modes (ADR-039 section 5.1).
const (
	PathMCP                 = "/mcp"
	PathProtectedResource   = "/.well-known/oauth-protected-resource"
	PathAuthorizationServer = "/.well-known/oauth-authorization-server"
	PathAuthorize           = "/authorize"
	PathToken               = "/token"
)

// ParseAuthMode reads auth.mode: empty is bearer; anything but the three names is refused, so a typo never silently picks a mode.
func ParseAuthMode(v string) (AuthMode, error) {
	switch AuthMode(v) {
	case "":
		return ModeBearer, nil
	case ModeBearer, ModeBoth, ModeOAuth:
		return AuthMode(v), nil
	}
	return "", errors.New("auth mode must be bearer, both or oauth")
}
