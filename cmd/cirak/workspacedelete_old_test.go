package main

import (
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// FIX-OLD-REMOVE (#2760): the three steps of a removal that can fail have a sentence on the command line that says nothing was removed.
func TestTheDeleteCommandSaysWhichStepFailedAndThatNothingWasRemoved(t *testing.T) {
	for _, w := range []string{workspace.ReasonExportFailed, workspace.ReasonArchiveFailed, workspace.ReasonRecordFailed} {
		s, ok := deleteSentences[w]
		if !ok || !strings.Contains(s, "nothing was removed") && !strings.Contains(s, "Nothing was removed") {
			t.Errorf("%s: %q", w, s)
		}
	}
}
