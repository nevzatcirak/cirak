package console

import (
	"net/http"
	"testing"
)

// ADR-031 S2: the pair match, the trim, the no-case-folding and the one-entry start rule.
func TestMatchIdentityMatrix(t *testing.T) {
	allowed := Identity{User: testUser, Email: testEmail}
	cases := []struct {
		name, user, email string
		want              bool
	}{
		{"exact pair", testUser, testEmail, true},
		{"user trimmed", "  " + testUser + "\t", testEmail, true},
		{"wrong user", "someone-else", testEmail, false},
		{"wrong email", testUser, "other@example.test", false},
		{"user only", testUser, "", false},
		{"email only", "", testEmail, false},
		{"case-variant user", "Maintainer-Decoy", testEmail, false},
		{"case-variant email", testUser, "Maintainer@Example.Test", false},
		{"unicode look-alike user", "m\u0430intainer-decoy", testEmail, false},
		{"email whitespace", testUser, " " + testEmail, false},
		// R769 P3-1: only ASCII space and tab are trimmed; Unicode white space is part of the value
		{"user with a leading no-break space", "\u00a0" + testUser, testEmail, false},
		{"user with a trailing next-line", testUser + "\u0085", testEmail, false},
		{"user with a vertical tab", testUser + "\v", testEmail, false},
		{"user with ideographic space", "\u3000" + testUser, testEmail, false},
	}
	for _, tc := range cases {
		if got := MatchIdentity(allowed, tc.user, tc.email); got != tc.want {
			t.Errorf("%s: MatchIdentity(%q, %q) = %v, want %v", tc.name, tc.user, tc.email, got, tc.want)
		}
	}
}

func TestValidateIdentityAllowlist(t *testing.T) {
	one := Identity{User: testUser, Email: testEmail}
	if err := ValidateIdentityAllowlist([]Identity{one}); err != nil {
		t.Fatalf("one valid entry: %v", err)
	}
	for name, list := range map[string][]Identity{
		"empty":         nil,
		"two entries":   {one, {User: "second", Email: "second@example.test"}},
		"invalid user":  {{User: "", Email: testEmail}},
		"invalid email": {{User: testUser, Email: "not-an-email"}},
	} {
		if err := ValidateIdentityAllowlist(list); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The gate trims the user header before the byte-exact comparison; the S1 test that expected
// a padded user to be refused is superseded by the S2 rule.
func TestIdentityUserIsTrimmed(t *testing.T) {
	g, up, _ := newGate(t)
	w := serve(g, req("GET", "/health", with(HeaderUser, "  "+testUser+"\t")))
	if w.Code != http.StatusOK || up.count() != 1 {
		t.Fatalf("padded user: status %d upstream %d", w.Code, up.count())
	}
}
