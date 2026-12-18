package main

import (
	"os"
	"strings"
	"testing"
)

// Task #1237: the live window of a terminal-run Claude session is the operator's liveness.no_progress_s, handed to the one mcp.Server main builds. A textual guard (the way
// the other wiring is pinned): main must set it from the parsed liveness, or the window silently falls back to the default and the key stops meaning what the docs say.
func TestMainHandsTheLivenessWindowToTheServer(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if !strings.Contains(src, "mcpServer.ClaudeActiveWindow = time.Duration(liveness.NoProgressS) * time.Second") {
		t.Fatal("main.go does not set ClaudeActiveWindow from liveness.NoProgressS")
	}
	if strings.Index(src, "mcpServer := newMCPServer(") > strings.Index(src, "mcpServer.ClaudeActiveWindow") {
		t.Error("the window is set before the server exists")
	}
}
