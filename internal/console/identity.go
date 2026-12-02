package console

import (
	"crypto/subtle"
	"errors"
	"strings"
)

// ValidateIdentityAllowlist is the ADR-031 invariant 3 start refusal: v1 allows exactly one
// allowlisted identity; zero or more than one entry (and an invalid entry) refuses to start.
// The array shape is kept for a later ADR.
func ValidateIdentityAllowlist(list []Identity) error {
	if len(list) != 1 {
		return errors.New("console.allowed_identities must list exactly one identity in v1 (zero or several entries refuse to start)")
	}
	return ValidIdentity(list[0])
}

// MatchIdentity compares the forward-auth identity pair with the one allowlisted entry. The
// user is compared byte-exactly after trimming surrounding ASCII space and tab only (R769 P3-1: Unicode white space is part of the value) (GitHub logins are
// case-insensitive on GitHub, but the ADR deliberately does not case-fold: the configured
// login is the exact string); the email is compared byte-exactly. Both comparisons are
// constant-time and both must match. Empty values never match.
func MatchIdentity(allowed Identity, user, email string) bool {
	user = strings.Trim(user, " \t")
	if user == "" || email == "" {
		return false
	}
	okU := subtle.ConstantTimeCompare([]byte(user), []byte(allowed.User))
	okE := subtle.ConstantTimeCompare([]byte(email), []byte(allowed.Email))
	return okU&okE == 1
}
