package audit

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// ADR-042 M0 (task #2192): every line of this writer names its owner (owner=), the fixed one from OwnerOf; it is not a field a caller sets, so no caller can name another.
func TestEveryLineOfTheWriterNamesTheFixedOwner(t *testing.T) {
	var buf bytes.Buffer
	capture(t, &buf)
	w := newWriter()
	for _, f := range []Fields{good(), goodDelete(), goodWS()} {
		if err := w.WritePhase(context.Background(), PhaseAttempt, f); err != nil {
			t.Fatal(err)
		}
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("%d lines:\n%s", len(lines), buf.String())
	}
	for _, l := range lines {
		if strings.Count(l, " owner=default") != 1 {
			t.Errorf("no owner: %s", l)
		}
	}
	f := goodWS()
	f["owner"] = "alice"
	if _, err := CheckForTesting(PhaseAttempt, f); err == nil {
		t.Error("a caller named an owner")
	}
}
