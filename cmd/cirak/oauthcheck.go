package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/nevzatcirak/cirak/internal/oauthstore"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-039 S5 (task #2225): what `cirak config check` and `cirak doctor` say in auth.mode both and oauth. They used to assume a static token (section 10, open item (b)). In `bearer`, the default,
// nothing here prints a byte: authModeOf says bearer and every function returns first.

// authModeOf is auth.mode as the check sees it: bearer when it is unset or unreadable (the ingress check names an unreadable one).
func authModeOf(env func(string) string) security.AuthMode {
	mode, err := security.ParseAuthMode(env("CIRAK_AUTH_MODE"))
	if err != nil || mode == "" {
		return security.ModeBearer
	}
	return mode
}

// checkOAuthAuth is the oauth side of the configuration: the mode, the leftover static token of the migration, and the grant store (its place, its privacy, its lockout, its counts). It reads
// the store only as the service user, and never shows an id, a token, a hash or a secret: the counts are numbers.
func checkOAuthAuth(rep *report, env func(string) string, uid int) {
	mode := authModeOf(env)
	if mode == security.ModeBearer {
		return
	}
	switch mode {
	case security.ModeOAuth:
		rep.ok("auth.mode=oauth: /mcp takes OAuth access tokens only; the static token is refused")
		if what := leftoverToken(env); what != "" {
			rep.warn("auth.mode=oauth: %s is still set; /mcp refuses the static token in this mode, so it opens nothing: remove it after the change-over (docs/deploy/OAUTH.md, step 5)", what)
		}
	default:
		rep.ok("auth.mode=both: /mcp takes the static token or an OAuth access token")
	}
	path := env("CIRAK_OAUTH_STORE")
	if path == "" || !filepath.IsAbs(path) {
		rep.refuse("auth.oauth_store is not set to an absolute path: auth.mode=%s needs the grant store (cirak oauth client --store <path> --owner <principal> makes it)", mode)
		return
	}
	if !storeIsPrivate(rep, path, uid) {
		return
	}
	if os.Geteuid() != uid {
		rep.unverified("oauth store: its contents are not read here: run this check as the service user to see the clients, the grants and the lockout")
		return
	}
	principal := env("CIRAK_PRINCIPAL")
	st, err := oauthstore.Open(path, []string{principal})
	if err == nil {
		var sum oauthstore.Summary
		if sum, err = st.Summary(); err == nil {
			reportStore(rep, mode, path, principal, sum)
			return
		}
	}
	switch {
	case errors.Is(err, oauthstore.ErrNoOwner):
		rep.refuse("oauth store: a grant belongs to an owner that server.principal does not name: the Bridge does not start (and a running one answers 503) until they agree; --owner of the file commands must be server.principal")
	case errors.Is(err, oauthstore.ErrNotPrivate):
		rep.refuse("oauth store is not private: %s must be a regular file of the service user with mode 0600, in a directory only that user can write: the Bridge does not start (and a running one answers 503)", path)
	case errors.Is(err, oauthstore.ErrCorrupt):
		rep.refuse("oauth store: %s is not a valid store file: the Bridge does not start (and a running one answers 503)", path)
	default:
		rep.refuse("oauth store: %s cannot be read: %v; the Bridge does not start (and a running one answers 503)", path, err)
	}
}

// leftoverToken names the static token the configuration still carries, without reading it.
func leftoverToken(env func(string) string) string {
	switch {
	case env("CIRAK_TOKEN_FILE") != "":
		return "token.file"
	case env("CIRAK_TOKEN_CREDENTIAL") != "":
		return "token.credential"
	case env("CIRAK_TOKEN") != "":
		return "CIRAK_TOKEN"
	}
	return ""
}

// storeIsPrivate looks at the store's directory and file without opening them (the check may run as another user than the service's), and says what is wrong; it returns false when it said it.
func storeIsPrivate(rep *report, path string, uid int) bool {
	dir := filepath.Dir(path)
	di, err := os.Lstat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		rep.refuse("oauth store: its directory %s does not exist: the Bridge does not start (and a running one answers 503); create it, owned by the service user with mode 0700, before `cirak oauth client`", dir)
		return false
	case err != nil:
		rep.refuse("oauth store: its directory %s cannot be looked at: %v; the Bridge does not start (and a running one answers 503)", dir, err)
		return false
	}
	if owner, ok := fileOwner(di); !di.IsDir() || di.Mode()&os.ModeSymlink != 0 || di.Mode().Perm()&0o022 != 0 || !ok || owner != uint32(uid) {
		rep.refuse("oauth store is not private: its directory %s must be a real directory of the service user that group and others cannot write (chmod go-w); the Bridge does not start (and a running one answers 503)", dir)
		return false
	}
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		rep.warn("oauth store: no store file yet (%s); `cirak oauth client` creates it with the first client", path)
		return false
	case err != nil:
		rep.refuse("oauth store: %s cannot be looked at: %v; the Bridge does not start (and a running one answers 503)", path, err)
		return false
	}
	if owner, ok := fileOwner(fi); !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 || !ok || owner != uint32(uid) {
		rep.refuse("oauth store is not private: %s must be a regular file of the service user with mode 0600 (chmod 600); the Bridge does not start (and a running one answers 503)", path)
		return false
	}
	return true
}

func reportStore(rep *report, mode security.AuthMode, path, principal string, sum oauthstore.Summary) {
	line := "oauth store: " + plural(sum.Clients, "client(s)") + ", " + plural(sum.Live, "live grant(s)")
	if sum.Expired > 0 || sum.Revoked > 0 {
		line += ", " + plural(sum.Expired, "expired") + ", " + plural(sum.Revoked, "revoked")
	}
	if !sum.NextEnd.IsZero() {
		line += ", the next ends on " + sum.NextEnd.UTC().Format(time.DateOnly)
	}
	rep.ok("%s", line)
	if sum.Locked {
		rep.warn("oauth store: /authorize is locked (three pairing codes were invalidated within an hour): find out why, then `cirak oauth unlock --store %s --owner %s`", path, principal)
	}
	if mode == security.ModeOAuth {
		if sum.Clients == 0 {
			rep.warn("oauth store: no client is registered: `cirak oauth client --redirect <uri> --store %s --owner %s` makes the one the connector needs", path, principal)
		}
		if sum.Live == 0 {
			rep.warn("oauth store: no live grant: nothing can reach /mcp until a connector is paired (auth.mode=oauth refuses the static token)")
		}
	}
}

func plural(n int, what string) string { return strconv.Itoa(n) + " " + what }
