package claudecode

import (
	"strings"
	"testing"
)

// MODEL-PER-AGENT (D225): the aliases that may be named when no harness.claude.models is set are exactly four, and each one is a name the argv accepts.
func TestTheModelAliasesAreTheClosedSetOfFourAndEachIsAnArgvName(t *testing.T) {
	if got := strings.Join(ModelAliases(), ","); got != "default,opus,sonnet,haiku" {
		t.Fatalf("aliases %q", got)
	}
	for _, a := range ModelAliases() {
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

// D225 P3-2 of #3016: the closed set cannot be changed from another package; what ModelAliases returns is a copy.
func TestTheAliasSetCannotBeChangedThroughWhatModelAliasesReturns(t *testing.T) {
	a := ModelAliases()
	a[1] = "claude-evil-1"
	_ = append(a, "extra")
	if IsModelAlias("claude-evil-1") || IsModelAlias("extra") || strings.Join(ModelAliases(), ",") != "default,opus,sonnet,haiku" {
		t.Fatalf("the set was changed: %v", ModelAliases())
	}
}
