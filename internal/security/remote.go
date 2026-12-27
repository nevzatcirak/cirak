package security

import (
	"errors"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/owner"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Remote supports one named operator, never a shared multi-user identity.
// Forwarded headers are ignored: a proxy must use verified TLS to the backend
// and preserve the configured public Host. No proxy can assert an identity.
type Remote struct {
	origin, host, principal string
	expires                 time.Time
	maxLifetime             time.Duration
	mode                    AuthMode // ADR-039 S0: how /mcp is authenticated; bearer is the zero-risk default and today's behaviour
}

// ADR-019 option (2), accepted 2026-11-06: the connector token's maximum
// lifetime is operator-configurable up to a compiled-in ceiling.
const (
	// DefaultTokenMaxLifetime applies when CIRAK_TOKEN_MAX_LIFETIME is unset.
	DefaultTokenMaxLifetime = 24 * time.Hour
	// TokenMaxLifetimeCeiling is the hard upper bound for any configuration.
	TokenMaxLifetimeCeiling = 720 * time.Hour
	// MinTokenLength applies at or below DefaultTokenMaxLifetime.
	MinTokenLength = 32
	// MinLongLivedTokenLength (about 256 bits as base64url) applies above it.
	MinLongLivedTokenLength = 43
)

// ParseTokenMaxLifetime reads CIRAK_TOKEN_MAX_LIFETIME. An empty value is the
// default. Anything that is not a Go duration in (0, ceiling] is rejected, so a
// typo never silently changes the bound.
func ParseTokenMaxLifetime(v string) (time.Duration, error) {
	if v == "" {
		return DefaultTokenMaxLifetime, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, errors.New("CIRAK_TOKEN_MAX_LIFETIME must be a Go duration such as 168h")
	}
	if err := validMaxLifetime(d); err != nil {
		return 0, err
	}
	return d, nil
}

func validMaxLifetime(d time.Duration) error {
	if d <= 0 || d > TokenMaxLifetimeCeiling {
		return errors.New("CIRAK_TOKEN_MAX_LIFETIME must be greater than 0 and at most 720h")
	}
	return nil
}

// TokenMinLength is the minimum bearer token length for a maximum lifetime.
func TokenMinLength(maxLifetime time.Duration) int {
	if maxLifetime > DefaultTokenMaxLifetime {
		return MinLongLivedTokenLength
	}
	return MinTokenLength
}

// NewRemote applies the default 24 h maximum token lifetime.
func NewRemote(origin, principal string, expires time.Time) (*Remote, error) {
	return NewRemoteWithMaxLifetime(origin, principal, expires, DefaultTokenMaxLifetime)
}

// NewRemoteWithMaxLifetime rejects an expiry that is not in the future or that
// is more than maxLifetime from now. This is a startup check; Check still
// refuses every request once the expiry has passed.
func NewRemoteWithMaxLifetime(origin, principal string, expires time.Time, maxLifetime time.Duration) (*Remote, error) {
	return newRemoteAt(origin, principal, expires, maxLifetime, time.Now())
}

// newRemoteAt is NewRemoteWithMaxLifetime at a given instant, read once, so
// the boundary is deterministic: an expiry exactly maxLifetime after now is
// accepted, one nanosecond later is not, and an expiry equal to now is not.
func newRemoteAt(origin, principal string, expires time.Time, maxLifetime time.Duration, now time.Time) (*Remote, error) {
	return newRemoteAtMode(origin, principal, expires, maxLifetime, now, ModeBearer)
}

// NewRemoteWithMode is NewRemoteWithMaxLifetime for an auth mode (ADR-039 S0). In bearer and both the static token's expiry is required and bounded as before; in oauth
// there is no static token, so no expiry is required (a given one is not used).
func NewRemoteWithMode(origin, principal string, expires time.Time, maxLifetime time.Duration, mode AuthMode) (*Remote, error) {
	return newRemoteAtMode(origin, principal, expires, maxLifetime, time.Now(), mode)
}

func newRemoteAtMode(origin, principal string, expires time.Time, maxLifetime time.Duration, now time.Time, mode AuthMode) (*Remote, error) {
	if _, err := ParseAuthMode(string(mode)); err != nil || mode == "" {
		return nil, errors.New("unknown auth mode")
	}
	if err := validMaxLifetime(maxLifetime); err != nil {
		return nil, err
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || u.ForceQuery || strings.ContainsAny(u.Host, "\\\r\n") {
		return nil, errors.New("public origin must be an HTTPS origin without path or credentials")
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`).MatchString(principal) {
		return nil, errors.New("named principal required")
	}
	if mode != ModeOAuth && (!expires.After(now) || expires.After(now.Add(maxLifetime))) {
		if maxLifetime == DefaultTokenMaxLifetime {
			return nil, errors.New("named principal and future token expiry within 24 hours required")
		}
		return nil, fmt.Errorf("named principal and future token expiry within CIRAK_TOKEN_MAX_LIFETIME (%s) required", maxLifetime)
	}
	return &Remote{origin: origin, host: u.Host, principal: principal, expires: expires, maxLifetime: maxLifetime, mode: mode}, nil
}

// Expires is the configured connector-token expiry: a read-only getter for the dashboard's About and health page and
// its top-bar badge (ADR-023 A1.8). It returns a timestamp only: never the token, the origin or the principal.
func (r *Remote) Expires() time.Time {
	if r == nil {
		return time.Time{}
	}
	return r.expires
}

// LogConfig records the configured expiry and maximum lifetime once at
// startup. Remote holds no token, so none can be logged here.
func (p *Remote) LogConfig() {
	if p.mode != ModeBearer {
		slog.Info("remote auth mode", "principal", p.principal, owner.Key, owner.OwnerOf(p.principal), "auth_mode", string(p.mode))
	}
	if p.mode == ModeOAuth {
		return // no static token, so no expiry to report (a zero time would read as "expired in year 1")
	}
	slog.Info("remote token lifetime", "principal", p.principal, owner.Key, owner.OwnerOf(p.principal), "token_expires", p.expires.UTC().Format(time.RFC3339), "token_max_lifetime", p.maxLifetime.String())
}

// Check is the remote boundary. In bearer mode it is exactly the boundary of ADR-019 (checkBearer); in both and oauth the rules of ADR-039 section 5.1 apply (checkOAuth).
func (p *Remote) Check(w http.ResponseWriter, r *http.Request) bool {
	if p.mode == ModeBearer {
		return p.checkBearer(w, r)
	}
	return p.checkOAuth(w, r)
}

func (p *Remote) checkBearer(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	status := 0
	switch {
	case r.TLS == nil:
		status = http.StatusForbidden
	case r.Host != p.host:
		status = http.StatusForbidden
	case len(r.Header.Values("Origin")) > 1 || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != p.origin):
		status = http.StatusForbidden
	case r.URL.Path != "/mcp" || r.URL.RawQuery != "":
		status = http.StatusBadRequest
	case !time.Now().Before(p.expires):
		w.Header().Set("WWW-Authenticate", `Bearer realm="cirak", error="invalid_token"`)
		status = http.StatusUnauthorized
	}
	// Only configured identity and outcome; never log headers, URL or payload.
	slog.Info("remote boundary", "principal", p.principal, owner.Key, owner.OwnerOf(p.principal), "boundary_allowed", status == 0)
	if status != 0 {
		http.Error(w, "remote request denied", status)
		return false
	}
	return true
}

// AuditAuth records only configured identity and authentication outcome.
func (p *Remote) AuditAuth(accepted bool) {
	slog.Info("remote authentication", "principal", p.principal, owner.Key, owner.OwnerOf(p.principal), "accepted", accepted)
}

// AuditOAuth records the outcome of an access token at /mcp (ADR-039 S4): the configured principal, the grant's id (never a token, a hash or a client secret) and a closed reason when it was refused.
func (p *Remote) AuditOAuth(accepted bool, grant, reason string) {
	slog.Info("remote authentication", "principal", p.principal, "accepted", accepted, "grant", grant, "reason", reason)
}

// Principal returns the configured operator name. It is an audit label, not a
// credential, and is already logged by the boundary and authentication lines.
func (p *Remote) Principal() string { return p.principal }

// Mode is how /mcp is authenticated: bearer (today), both or oauth (ADR-039).
func (p *Remote) Mode() AuthMode {
	if p == nil {
		return ModeBearer
	}
	return p.mode
}

// Origin is the configured public origin (the issuer of ADR-039's metadata documents).
func (p *Remote) Origin() string { return p.origin }

// MetadataURL is the protected-resource metadata document the 401 challenge of /mcp names (RFC 9728).
func (p *Remote) MetadataURL() string { return p.origin + PathProtectedResource }

// StaticExpired reports whether the static token's expiry has passed. It only means something where a static token exists (bearer and both); oauth has none.
func (p *Remote) StaticExpired() bool {
	return p.mode != ModeOAuth && !time.Now().Before(p.expires)
}

// SetStaticExpiryForTesting moves the static token's expiry. For tests only.
func (p *Remote) SetStaticExpiryForTesting(t time.Time) { p.expires = t }

// checkOAuth is the boundary of the both and oauth modes (ADR-039 section 5.1): TLS, the exact Host and the Origin rule are the same as in bearer mode for every path; the
// admitted paths are /mcp, the two metadata documents, /authorize and /token; a query string is admitted only on GET /authorize, with the known parameters, each once and
// bounded; the static token's expiry does not stop any request here (it stops the static token, where that is checked).
func (p *Remote) checkOAuth(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	status := 0
	switch {
	case r.TLS == nil:
		status = http.StatusForbidden
	case r.Host != p.host:
		status = http.StatusForbidden
	case len(r.Header.Values("Origin")) > 1 || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != p.origin):
		status = http.StatusForbidden
	case !oauthRequestShapeOK(r):
		status = http.StatusBadRequest
	}
	slog.Info("remote boundary", "principal", p.principal, owner.Key, owner.OwnerOf(p.principal), "boundary_allowed", status == 0)
	if status != 0 {
		http.Error(w, "remote request denied", status)
		return false
	}
	return true
}

const (
	maxAuthorizeQuery = 4096 // the whole raw query of GET /authorize
	maxAuthorizeValue = 2048 // one decoded value
)

var authorizeParams = map[string]bool{"response_type": true, "client_id": true, "redirect_uri": true, "code_challenge": true, "code_challenge_method": true, "resource": true, "state": true, "scope": true}

// oauthRequestShapeOK is the path and query rule of section 5.1 for both and oauth.
func oauthRequestShapeOK(r *http.Request) bool {
	if r.URL.RawPath != "" && r.URL.RawPath != r.URL.Path {
		return false // an unusual escape of the path: the exact path is the rule
	}
	switch r.URL.Path {
	case PathMCP, PathProtectedResource, PathAuthorizationServer, PathToken, PathAuthorize:
	default:
		return false
	}
	if r.URL.Path == PathAuthorize && r.Method == http.MethodGet {
		return r.URL.RawQuery == "" || authorizeQueryOK(r.URL.RawQuery)
	}
	return r.URL.RawQuery == ""
}

// authorizeQueryOK admits a query of known parameter names, each once, with decodable names and values of bounded size. No semicolon separator, no empty name or pair.
func authorizeQueryOK(raw string) bool {
	if len(raw) > maxAuthorizeQuery || strings.Contains(raw, ";") {
		return false
	}
	seen := map[string]bool{}
	for _, pair := range strings.Split(raw, "&") {
		k, v, _ := strings.Cut(pair, "=")
		name, err := url.QueryUnescape(k)
		if err != nil || !authorizeParams[name] || seen[name] {
			return false
		}
		val, err := url.QueryUnescape(v)
		if err != nil || len(val) > maxAuthorizeValue {
			return false
		}
		seen[name] = true
	}
	return true
}
