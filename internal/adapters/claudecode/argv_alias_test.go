package claudecode

import (
	"strings"
	"testing"
)

// MODEL-PER-AGENT (D225): the aliases that may be named when no harness.claude.models is set are exactly four, and each one is a name the argv accepts.
func TestTheModelAliasesAreTheClosedSetOfFourAndEachIsAnArgvName(t *testing.T) {
	if got := strings.Join(ModelAliases, ","); got != "default,opus,sonnet,haiku" {
		t.Fatalf("aliases %q", got)
	}
	for _, a := range ModelAliases {
		if !IsModelAlias(a) || !ValidModelName(a) {
			t.Errorf("%q: alias %v, argv name %v", a, IsModelAlias(a), ValidModelName(a))
		}
	}
	for _, not := range []string{"", "best", "opusplan", "fable", "sonnet[1m]", "Opus", "opus ", "claude-opus-4-1", "opus,sonnet"} {
		if IsModelAlias(not) {
			t.Errorf("%q is taken for an alias", not)
		}
	}
}
