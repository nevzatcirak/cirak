package main

import (
	"os"
	"strings"

	"github.com/nevzatcirak/cirak/internal/security"
)

// newPolicy builds the ACL policy from the effective configuration (ADR-029 A1, D39).
//
//   - CIRAK_ALLOWED_SESSIONS unset or empty: acl.sessions is ABSENT, so a session is admitted by its live
//     directory under an allowed root (security.NewRootAdmitting). An absent key and an empty environment value
//     are the same thing here (an empty value counts as unset, ADR-027 section 1.2).
//   - a non-empty value: the operator's list, today's conjunction (security.New). A value that is set but names no
//     session (for example ",") is an ERROR, never root admission: an emptied list must not widen access.
//
// A present-but-empty `acl.sessions: []` of the config file never reaches this point: the parser refuses it.
func newPolicy(env func(string) string) (*security.Policy, error) {
	roots := strings.Split(env("CIRAK_ALLOWED_ROOTS"), string(os.PathListSeparator))
	raw := env("CIRAK_ALLOWED_SESSIONS")
	if raw == "" {
		return security.NewRootAdmitting(roots)
	}
	return security.New(roots, strings.Split(raw, ","))
}
