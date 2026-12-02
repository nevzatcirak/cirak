package console

// ADR-031 S2: the identity pair and the one-entry allowlist. (Stub in the RED commit; the
// implementation follows.)
func MatchIdentity(allowed Identity, user, email string) bool { return true }

func ValidateIdentityAllowlist(list []Identity) error { return nil }
