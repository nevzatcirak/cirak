package main

import (
	"fmt"
	"path/filepath"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// envAgentWorkspaces is console.agent_workspaces (D78): the directories that are the home of an agent, shown apart from the repositories.
const envAgentWorkspaces = "CIRAK_CONSOLE_AGENT_WORKSPACES"

// agentWorkspacesFromEnv parses console.agent_workspaces strictly and checks every path against the lifecycle roots. Unset or empty is the empty list.
// A listed workspace outside every lifecycle root, or any list while no lifecycle root is configured, is an error: the Bridge could never list a session there.
func agentWorkspacesFromEnv(env func(string) string, uid int) ([]config.AgentWorkspace, error) {
	raw := env(envAgentWorkspaces)
	ws, err := config.ParseAgentWorkspaces(raw)
	if err != nil || len(ws) == 0 {
		return nil, err
	}
	cfg, _, err := lifecycleConfig(env, uid)
	if err != nil {
		return nil, fmt.Errorf("console.agent_workspaces needs a valid lifecycle configuration: %w", err)
	}
	var roots []string
	if cfg != nil {
		for _, r := range cfg.Roots {
			roots = append(roots, r.Path)
		}
	}
	if err := config.ValidateAgentWorkspacesUnder(ws, roots); err != nil {
		return nil, err
	}
	return ws, nil
}

// dashboardAgentWorkspaces converts the validated list into the dashboard's own type.
func dashboardAgentWorkspaces(ws []config.AgentWorkspace) []dashboard.AgentWorkspace {
	out := make([]dashboard.AgentWorkspace, 0, len(ws))
	for _, w := range ws {
		out = append(out, dashboard.AgentWorkspace{Path: w.Path, Label: w.Label, Project: w.Project, Harness: w.Harness})
	}
	return out
}

// checkAgentWorkspaces is the `cirak config check` row of the key (the same validation as the start).
func checkAgentWorkspaces(rep *report, env func(string) string, uid int) {
	ws, err := agentWorkspacesFromEnv(env, uid)
	switch {
	case err != nil:
		rep.refuse("%v", err)
	case len(ws) > 0:
		rep.ok("console.agent_workspaces (%d agent workspace(s), shown apart from the repositories)", len(ws))
		warnAgentWorkspacePaths(rep, ws)
	}
}

// warnAgentWorkspacePaths warns, never refuses, about a workspace whose directory does not exist here or is not its own real path: sessions are matched
// to a workspace by the exact root string the harness reports, which is a resolved path, so a symlinked entry would silently match nothing. The check
// reads only the path itself (EvalSymlinks); the start accepts both.
func warnAgentWorkspacePaths(rep *report, ws []config.AgentWorkspace) {
	for i, w := range ws {
		real, err := filepath.EvalSymlinks(w.Path)
		switch {
		case err != nil:
			rep.warn("console.agent_workspaces entry %d: the directory does not exist or cannot be read here; no session can match it until it does", i+1)
		case real != w.Path:
			rep.warn("console.agent_workspaces entry %d: the path is not its own real path (a symlink or a symlinked parent); sessions are matched by the real path the harness reports, so list the real path", i+1)
		}
	}
}
