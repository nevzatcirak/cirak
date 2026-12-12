package main

import (
	"errors"
	"fmt"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 W1: the workspace settings are validated before any listener opens, and by `cirak config check`, by this one function. The host provider is the
// default and changes nothing; the Docker provider does not exist until W2, so a complete docker configuration is refused after its keys, its templates
// file and its roots' templates were checked (the refusal is the only reason it is not accepted).
func workspaceStartup(env func(string) string, uid int) (workspace.Settings, error) {
	s, err := workspace.SettingsFromEnv(env)
	if err != nil {
		return workspace.Settings{}, err
	}
	var ts *workspace.Templates
	if s.TemplatesFile != "" {
		ts, err = workspace.LoadTemplates(s.TemplatesFile, uint32(uid))
		if err != nil {
			return workspace.Settings{}, fmt.Errorf("workspace.templates_file: %w", err)
		}
	}
	// The lifecycle file's own refusals are reported by the lifecycle check; here only a readable one is cross-checked.
	if cfg, _, lerr := lifecycleConfig(env, uid); lerr == nil && cfg != nil {
		roots := make([]workspace.RootTemplate, 0, len(cfg.Roots))
		for _, r := range cfg.Roots {
			roots = append(roots, workspace.RootTemplate{Path: r.Path, Template: r.Template})
		}
		if err := workspace.CheckRootTemplates(s, ts, roots); err != nil {
			return workspace.Settings{}, err
		}
	}
	if s.Provider != workspace.DefaultKind {
		return workspace.Settings{}, errors.New("workspace.provider " + s.Provider + " is not built in this release (ADR-038 W2): only host is available")
	}
	return s, nil
}

func checkWorkspace(rep *report, env func(string) string, uid int) {
	s, err := workspaceStartup(env, uid)
	if err != nil {
		rep.refuse("workspace: %v", err)
		return
	}
	if s.TemplatesFile != "" {
		rep.ok("workspace provider host (templates file valid)")
		return
	}
	rep.ok("workspace provider host")
}
