package main

import (
	"fmt"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-033 S1 (D55) production wiring: the project registry and the read-only list_projects tool. It is inert until a projects key is set (no tool, exactly
// the previous tool set); an invalid or partial configuration, an unsafe registry directory or file, is a refusal to start, never "start without it". S1
// opens the registry read-only: nothing here clones, writes the registry, contacts a network or opens the credential file.

// projectsWiring is the validated projects state of one process. A nil *projectsWiring means the feature is not configured.
type projectsWiring struct {
	cfg *projects.Config
	reg *projects.Registry
}

// enabledHarnesses is the set of harnesses this process runs: OpenCode always, Claude Code only when its adapter is wired.
func enabledHarnesses(claudeEnabled bool) map[string]bool {
	return map[string]bool{projects.HarnessOpenCode: true, projects.HarnessClaude: claudeEnabled}
}

// openProjects validates the configuration and opens the registry. `cirak config check` uses projects.FromEnv and the same Open, so the check and
// the start share one validator (ADR-027 section 1.5).
func openProjects(env func(string) string, claudeEnabled bool) (*projectsWiring, error) {
	cfg, err := projects.FromEnv(env)
	if err != nil || cfg == nil {
		return nil, err
	}
	reg, err := projects.Open(cfg, enabledHarnesses(claudeEnabled), false)
	if err != nil {
		return nil, fmt.Errorf("projects: %w", err)
	}
	return &projectsWiring{cfg: cfg, reg: reg}, nil
}

// apply registers list_projects on the server. A nil wiring changes nothing.
func (w *projectsWiring) apply(s *mcp.Server) {
	if w == nil {
		return
	}
	s.Projects = &mcp.ProjectsConfig{Registry: w.reg, Max: w.cfg.MaxProjects}
}

// Close releases the registry. It is safe on a nil wiring.
func (w *projectsWiring) Close() {
	if w != nil && w.reg != nil {
		w.reg.Close()
	}
}

// summary is the startup log line: counts only, no path, no organisation list beyond its size.
func (w *projectsWiring) summary() string {
	if w == nil {
		return "projects are off"
	}
	return fmt.Sprintf("projects: list_projects registered, %d project(s), %d allowlisted organisation(s), cap %d", w.reg.Len(), len(w.cfg.RemoteAllow), w.cfg.MaxProjects)
}

// checkProjects is the `config check` section: the same validators as the start.
func checkProjects(rep *report, env func(string) string) {
	cfg, err := projects.FromEnv(env)
	if err != nil {
		rep.refuse("projects: %v", err)
		return
	}
	if cfg == nil {
		rep.ok("projects are off")
		return
	}
	reg, err := projects.Open(cfg, enabledHarnesses(env("CIRAK_CLAUDE_COMMAND") != ""), false)
	if err != nil {
		rep.refuse("projects: %v", err)
		return
	}
	defer reg.Close()
	for _, w := range reg.Warnings() {
		rep.warn("projects: %s", w)
	}
	rep.ok("projects (%d registered, %d allowlisted organisation(s), cap %d)", reg.Len(), len(cfg.RemoteAllow), cfg.MaxProjects)
}
