package mcp

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// SelectionCache is the short-TTL positive cache of the pre-submission live validation (ADR-030
// section 2.1). It is per Server and keyed by the session directory plus the effective pair; the
// ADR's 10 s bound is applied by NewSelectionCache.
type SelectionCache struct {
	mu      sync.Mutex
	ttl     time.Duration
	now     func() time.Time
	entries map[string]time.Time
}

// NewSelectionCache returns a positive cache with the ADR's default bound.
func NewSelectionCache(ttl time.Duration) *SelectionCache {
	if ttl <= 0 {
		ttl = 10 * time.Second
	}
	return &SelectionCache{ttl: ttl, now: time.Now, entries: map[string]time.Time{}}
}

func selectionKey(directory, model, agent string) string {
	return directory + "\x00" + model + "\x00" + agent
}

func (c *SelectionCache) fresh(key string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.entries[key]
	return ok && c.now().Sub(t) < c.ttl
}

func (c *SelectionCache) store(key string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	// Drop expired entries on every store: the key space is bounded by session
	// directories times the small allowlists, but a long-lived process should not
	// grow it without bound (S2 review P3-4).
	now := c.now()
	for k, t := range c.entries {
		if now.Sub(t) >= c.ttl {
			delete(c.entries, k)
		}
	}
	c.entries[key] = now
	c.mu.Unlock()
}

// resolveOpenCodeSelection applies the allowlist/default rules. A request that names a value not in
// the configured list is MODEL_NOT_ALLOWED/AGENT_NOT_ALLOWED; an H6 configuration with no routing
// lists refuses any explicit selection and keeps the legacy body when both are omitted.
func (s *Server) resolveOpenCodeSelection(model, agent string) (string, string, error) {
	if model != "" && config.ValidOpenCodeModel(model) != nil {
		return "", "", execution.Fail("MODEL_NOT_ALLOWED", "model does not match the configured exact provider/model syntax")
	}
	if agent != "" && config.ValidOpenCodeAgent(agent) != nil {
		return "", "", execution.Fail("AGENT_NOT_ALLOWED", "agent does not match the configured exact agent syntax")
	}
	if s.Routing == nil {
		if model != "" || agent != "" {
			// The attempted values passed the syntax checks; return them so the audit
			// line can record the refused attempt (ADR-030 section 6).
			return model, agent, execution.Fail("INVALID_INPUT", "no routing allowlist is configured; model/agent selection is disabled")
		}
		return "", "", nil
	}
	if model != "" && !containsString(s.Routing.AllowedModels, model) {
		return model, agent, execution.Fail("MODEL_NOT_ALLOWED", "model is not in harness.opencode.models")
	}
	if agent != "" && !containsString(s.Routing.AllowedAgents, agent) {
		return model, agent, execution.Fail("AGENT_NOT_ALLOWED", "agent is not in harness.opencode.agents")
	}
	if model == "" {
		model = s.Routing.DefaultModel
	}
	if agent == "" {
		agent = s.Routing.DefaultAgent
	}
	if model != "" && !containsString(s.Routing.AllowedModels, model) {
		return "", "", execution.Fail("MODEL_NOT_ALLOWED", "the configured default model is not in harness.opencode.models")
	}
	if agent != "" && !containsString(s.Routing.AllowedAgents, agent) {
		return "", "", execution.Fail("AGENT_NOT_ALLOWED", "the configured default agent is not in harness.opencode.agents")
	}
	return model, agent, nil
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// validateOpenCodeSelection reads the live /config/providers and /agent through the credential-safe
// S1 projections, confirms the model exists and the agent is a visible primary, and caches success for
// the short TTL. A failed read or a missing value is MODEL_UNAVAILABLE/AGENT_UNAVAILABLE naming the
// failed read; no prompt is submitted and no key is reserved (the manager's Validate hook runs before
// its reservation).
func (s *Server) validateOpenCodeSelection(ctx context.Context, c *opencode.Client, model, agent string) error {
	if model == "" && agent == "" {
		return nil
	}
	key := selectionKey(c.Directory(), model, agent)
	if s.Selection.fresh(key) {
		return nil
	}
	if model != "" {
		providers, err := c.ConfigProviders(ctx)
		if err != nil {
			return execution.Fail("MODEL_UNAVAILABLE", "live /config/providers read failed")
		}
		if !providerHasModel(providers, model) {
			return execution.Fail("MODEL_UNAVAILABLE", "the selected model is not live under its provider")
		}
	}
	if agent != "" {
		agents, err := c.AgentInfos(ctx)
		if err != nil {
			return execution.Fail("AGENT_UNAVAILABLE", "live /agent read failed")
		}
		if !visiblePrimaryAgent(agents, agent) {
			return execution.Fail("AGENT_UNAVAILABLE", "the selected agent is not a live visible primary")
		}
	}
	s.Selection.store(key)
	return nil
}

func providerHasModel(providers opencode.ProvidersInfo, model string) bool {
	i := strings.IndexByte(model, '/')
	if i <= 0 || i == len(model)-1 {
		return false
	}
	providerID, modelID := model[:i], model[i+1:]
	for _, p := range providers.Providers {
		if p.ID != providerID {
			continue
		}
		for id, m := range p.Models {
			if m.ID == modelID || (m.ID == "" && id == modelID) {
				return true
			}
		}
	}
	return false
}

func visiblePrimaryAgent(agents []opencode.AgentInfo, name string) bool {
	for _, a := range agents {
		if a.Name == name && !a.Hidden && (a.Mode == "primary" || a.Mode == "all") {
			return true
		}
	}
	return false
}
