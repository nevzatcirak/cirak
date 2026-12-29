package main

import (
	"testing"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// MSG-1 (task #2423): the engine exists only with a registry directory and a Bridge that may write.
func TestMessagesAreWiredOnlyWithARegistryDirectoryAndAWritableBridge(t *testing.T) {
	with := &projectsWiring{cfg: &projects.Config{RegistryDir: t.TempDir()}}
	without := &projectsWiring{cfg: &projects.Config{}}
	for name, c := range map[string]struct {
		pw       *projectsWiring
		readOnly bool
		want     bool
	}{"no projects": {nil, false, false}, "no directory": {without, false, false}, "read only": {with, true, false}, "writable": {with, false, true}} {
		s := &mcp.Server{}
		if got := wireMessages(s, c.pw, c.readOnly) != nil; got != c.want || (s.Messages != nil) != c.want {
			t.Errorf("%s: engine %v, server field %v, want %v", name, got, s.Messages != nil, c.want)
		}
	}
}
