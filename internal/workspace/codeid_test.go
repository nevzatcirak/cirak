package workspace

import (
	"strings"
	"testing"
)

// The console's gate mirrors ValidID (it may not import this package); the same table is in internal/console/codegate_test.go against its copy.
var idShapeCases = map[string]bool{
	"ws_" + strings.Repeat("a", 26): true, "ws_" + strings.Repeat("z", 26): true, "ws_" + strings.Repeat("2", 26): true, "ws_" + strings.Repeat("7", 26): true,
	"ws_" + strings.Repeat("a", 25): false, "ws_" + strings.Repeat("a", 27): false, "ws_" + strings.Repeat("1", 26): false, "ws_" + strings.Repeat("8", 26): false,
	"ws_" + strings.Repeat("A", 26): false, "WS_" + strings.Repeat("a", 26): false, "xs_" + strings.Repeat("a", 26): false, "": false, "ws_": false,
	"ws_" + strings.Repeat("a", 25) + "/": false, "ws_" + strings.Repeat("a", 25) + "\x00": false, "ws_" + strings.Repeat("a", 25) + " ": false, "../ws_" + strings.Repeat("a", 26): false,
	"ws_" + strings.Repeat("a", 25) + "é": false,
}

func TestTheGatesWorkspaceIDShapeIsThisShape(t *testing.T) {
	for id, want := range idShapeCases {
		if got := ValidID(id); got != want {
			t.Errorf("ValidID(%q) = %v, want %v", id, got, want)
		}
	}
}
