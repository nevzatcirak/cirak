package runner

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

type refusedWord string

func (w refusedWord) Error() string            { return string(w) }
func (w refusedWord) StartRefusedWord() string { return string(w) }

// START-23 (task #2099): a preflight that refuses with a closed word of the Spawner tells the person that word and its sentence, never "the wrapper failed validation".
func TestThePreflightTellsTheClosedWordAndItsSentenceOfASpawnersRefusal(t *testing.T) {
	got := preflightText(fmt.Errorf("wrapped: %w", refusedWord("workspace_work_old")))
	if !strings.HasPrefix(got, "workspace_work_old: ") || !strings.Contains(got, "another release") {
		t.Errorf("the work_old refusal is told as %q", got)
	}
	if got := preflightText(refusedWord("workspace_work_body")); !strings.HasPrefix(got, "workspace_work_body: ") {
		t.Errorf("the work_body refusal is told as %q", got)
	}
	if got := preflightText(refusedWord("unavailable")); got != "unavailable" {
		t.Errorf("a closed word with no sentence is told as itself: %q", got)
	}
	for _, e := range []error{errors.New("the command file is not private: /home/x/secret"), refusedWord("Not A Word /etc"), refusedWord(""), nil} {
		if got := preflightText(e); got != "the wrapper failed validation" {
			t.Errorf("%v is told as %q, want the generic sentence", e, got)
		}
	}
}
