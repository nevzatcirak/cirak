package mcp

import "github.com/nevzatcirak/cirak/internal/adapters/opencode"

// RoutingConfig is the S1 allowlist/default view of ADR-030 section 3/4. It is additive: a nil value
// leaves every existing capability field exactly as today.
type RoutingConfig struct {
	AllowedModels    []string
	AllowedAgents    []string
	DefaultModel     string
	DefaultAgent     string
	AgentPermissions map[string]map[string]string
	ClaudeModels     []string
	ClaudeDefault    string
}

// AllowedAgent is one configured primary agent with its live permission summary.
type AllowedAgent struct {
	Name       string            `json:"name"`
	Mode       string            `json:"mode,omitempty"`
	Permission map[string]string `json:"permission,omitempty"`
	// PermissionSource says whether the summary above came from the live /agent read or from the
	// advisory config map, so it can never be mistaken for authority (ADR-030 section 7).
	PermissionSource string `json:"permission_source,omitempty"`
}

// LiveModel is one live OpenCode model; Cost is present only when the server declared it.
type LiveModel struct {
	ID       string              `json:"id"`
	Provider string              `json:"provider"`
	Default  bool                `json:"default,omitempty"`
	Cost     *opencode.ModelCost `json:"cost,omitempty"`
}
