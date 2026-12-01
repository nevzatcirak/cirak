package main

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/mcp"
)

// routingInventory is the credential-safe result of init's read-only /config, /config/providers and
// /agent reads (ADR-030 section 3.2). No provider key or options value is ever decoded or printed.
type routingInventory struct {
	Models       []string
	Agents       []routingAgent
	DefaultModel string
	DefaultAgent string
}

type routingAgent struct {
	Name       string
	Mode       string
	Hidden     bool
	Permission map[string]string
}

func probeRouting(ctx context.Context, baseURL, username, password string) routingInventory {
	var out routingInventory
	c, err := opencode.New(baseURL, username, password)
	if err != nil {
		return out
	}
	if cfg, e := c.Config(ctx); e == nil {
		out.DefaultModel, out.DefaultAgent = strings.TrimSpace(cfg.Model), strings.TrimSpace(cfg.DefaultAgent)
	}
	if providers, e := c.ConfigProviders(ctx); e == nil {
		for _, p := range providers.Providers {
			for id, m := range p.Models {
				mid := strings.TrimSpace(m.ID)
				if mid == "" {
					mid = id
				}
				if p.ID == "" || mid == "" {
					continue
				}
				out.Models = append(out.Models, p.ID+"/"+mid)
			}
		}
	}
	if agents, e := c.AgentInfos(ctx); e == nil {
		for _, a := range agents {
			out.Agents = append(out.Agents, routingAgent{Name: a.Name, Mode: a.Mode, Hidden: a.Hidden, Permission: a.Permission})
		}
	}
	sort.Strings(out.Models)
	if out.DefaultAgent == "" {
		for _, a := range out.Agents {
			if !a.Hidden && (a.Mode == "primary" || a.Mode == "all") {
				out.DefaultAgent = a.Name
				break
			}
		}
	}
	return out
}

func (w *wizard) detectRouting() {
	if w.d.routing == nil || w.ocURL == "" {
		return
	}
	user, pw := w.ocUser, w.typedPw
	if pw == "" && w.ocPwFile != "" {
		p, err := readSecret(func(k string) string {
			if k == "OPENCODE_SERVER_PASSWORD_FILE" {
				return w.ocPwFile
			}
			return ""
		}, "OPENCODE_SERVER_PASSWORD")
		if err == nil {
			pw = p
		}
	}
	w.routing = w.d.routing(context.Background(), w.ocURL, user, pw)
}

func (w *wizard) visiblePrimary(name string) (routingAgent, bool) {
	for _, a := range w.routing.Agents {
		if a.Name == name && !a.Hidden && (a.Mode == "primary" || a.Mode == "all") {
			return a, true
		}
	}
	return routingAgent{}, false
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (w *wizard) selectedModels() ([]string, error) {
	if len(w.routing.Models) == 0 {
		return nil, nil
	}
	var out []string
	switch {
	case w.o.allDetected:
		out = append(out, w.routing.Models...)
	case len(w.o.allowModels) > 0:
		for _, v := range w.o.allowModels {
			for _, s := range uniqueStrings(strings.Split(v, ",")) {
				out = append(out, s)
			}
		}
	default:
		if w.routing.DefaultModel == "" {
			return nil, nil
		}
		out = append(out, w.routing.DefaultModel)
	}
	out = uniqueStrings(out)
	if len(out) == 0 {
		return nil, nil
	}
	if err := config.ValidateOpenCodeModels(out); err != nil {
		return nil, fmt.Errorf("the selected OpenCode models: %w", err)
	}
	for _, want := range out {
		found := false
		for _, got := range w.routing.Models {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("model %q is not in the detected OpenCode inventory; nothing was written", want)
		}
	}
	// the default must be first (ADR-030 section 3.1)
	if w.routing.DefaultModel != "" && containsString(out, w.routing.DefaultModel) {
		out = moveFirst(out, w.routing.DefaultModel)
	}
	return out, nil
}

func (w *wizard) selectedAgents() ([]string, error) {
	var out []string
	switch {
	case w.o.allDetected:
		for _, a := range w.routing.Agents {
			if !a.Hidden && (a.Mode == "primary" || a.Mode == "all") {
				out = append(out, a.Name)
			}
		}
	case len(w.o.allowAgents) > 0:
		for _, v := range w.o.allowAgents {
			for _, s := range uniqueStrings(strings.Split(v, ",")) {
				if _, ok := w.visiblePrimary(s); !ok {
					return nil, fmt.Errorf("agent %q is not a detected visible primary agent; nothing was written", s)
				}
				out = append(out, s)
			}
		}
	default:
		if w.routing.DefaultAgent == "" {
			return nil, nil
		}
		out = append(out, w.routing.DefaultAgent)
	}
	out = uniqueStrings(out)
	if len(out) == 0 {
		return nil, nil
	}
	if err := config.ValidateOpenCodeAgents(out); err != nil {
		return nil, fmt.Errorf("the selected OpenCode agents: %w", err)
	}
	if w.routing.DefaultAgent != "" && containsString(out, w.routing.DefaultAgent) {
		out = moveFirst(out, w.routing.DefaultAgent)
	}
	return out, nil
}

func (w *wizard) selectedAgentPermissions(agents []string) map[string]config.AgentPermission {
	out := map[string]config.AgentPermission{}
	for _, name := range agents {
		a, ok := w.visiblePrimary(name)
		if !ok {
			continue
		}
		p := config.AgentPermission{Edit: a.Permission["edit"], Bash: a.Permission["bash"]}
		if p.Edit != "" || p.Bash != "" {
			out[name] = p
		}
	}
	return out
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func moveFirst(list []string, first string) []string {
	out := []string{first}
	for _, s := range list {
		if s != first {
			out = append(out, s)
		}
	}
	return out
}

// routingConfig builds the S1 allowlist view for get_harness_capabilities from the effective env.
// An absent list stays nil/empty; S2 is where selection requires one.
func routingConfig(env func(string) string) *mcp.RoutingConfig {
	models := splitList(env("CIRAK_OPENCODE_MODELS"), ",")
	agents := splitList(env("CIRAK_OPENCODE_AGENTS"), ",")
	claudeModels := splitList(env("CIRAK_CLAUDE_MODELS"), ",")
	perms, _ := config.ParseAgentPermissions(env("CIRAK_OPENCODE_AGENT_PERMISSIONS"))
	if len(models) == 0 && len(agents) == 0 && len(claudeModels) == 0 && len(perms) == 0 {
		return nil
	}
	if len(models) > 0 && len(agents) > 0 {
		return &mcp.RoutingConfig{
			AllowedModels: models, AllowedAgents: agents,
			DefaultModel: models[0], DefaultAgent: agents[0],
			AgentPermissions: permissionMap(perms),
			ClaudeModels:     claudeModels, ClaudeDefault: firstOrEmpty(claudeModels),
		}
	}
	return &mcp.RoutingConfig{
		AllowedModels: models, AllowedAgents: agents,
		DefaultModel: firstOrEmpty(models), DefaultAgent: firstOrEmpty(agents),
		AgentPermissions: permissionMap(perms),
		ClaudeModels:     claudeModels, ClaudeDefault: firstOrEmpty(claudeModels),
	}
}

func firstOrEmpty(list []string) string {
	if len(list) == 0 {
		return ""
	}
	return list[0]
}

func permissionMap(in map[string]config.AgentPermission) map[string]map[string]string {
	out := map[string]map[string]string{}
	for name, p := range in {
		out[name] = map[string]string{"edit": p.Edit, "bash": p.Bash}
	}
	return out
}
