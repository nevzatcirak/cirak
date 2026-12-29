package main

import (
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/waitmsg"
)

// wireMessages is MSG-1 (ADR-043, task #2423): the engine of waiting messages over the projects' registry directory (the 0700 directory that holds each project's published.json), and
// the two tools it enables. Nothing is made without a registry directory, and a read-only Bridge makes none (both tools mutate). The caller runs the returned engine.
func wireMessages(s *mcp.Server, pw *projectsWiring, readOnly bool) *waitmsg.Engine {
	if pw == nil || pw.cfg == nil || pw.cfg.RegistryDir == "" || readOnly {
		return nil
	}
	return s.NewMessages(pw.cfg.RegistryDir, 0)
}
