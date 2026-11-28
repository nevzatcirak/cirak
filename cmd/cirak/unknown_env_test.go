package main

import (
	"strings"
	"testing"
)

// #550 P3-2: a legacy BRIDGE_ name of a variable that never had a legacy twin (the liveness thresholds, the dashboard
// label) is listed as unknown, not silently ignored.
func TestUnknownEnvNamesListsALegacyNameOfANewVariable(t *testing.T) {
	got := unknownEnvNames([]string{"BRIDGE_LIVENESS_NO_PROGRESS_S=30", "BRIDGE_LIVENESS_TOOL_LONG_S=30", "CIRAK_LIVENESS_NO_PROGRESS_S=30", "BRIDGE_READ_ONLY=1", "PATH=/usr/bin"})
	if strings.Join(got, ",") != "BRIDGE_LIVENESS_NO_PROGRESS_S,BRIDGE_LIVENESS_TOOL_LONG_S" {
		t.Fatalf("unknown names = %v", got)
	}
}
