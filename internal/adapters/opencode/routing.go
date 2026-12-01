package opencode

import (
	"context"
	"encoding/json"
)

// ConfigInfo is the credential-safe projection of GET /config needed by ADR-030 S1. It deliberately
// has no provider options, keys or env fields: only the global model and the default agent name.
type ConfigInfo struct {
	Model        string `json:"model"`
	DefaultAgent string `json:"default_agent"`
}

// ModelInfo is one model declaration. Cost is kept as raw JSON (displayed only when declared) and
// nothing else is decoded: no provider key or options reach the Bridge.
type ModelInfo struct {
	ID   string          `json:"id"`
	Cost json.RawMessage `json:"cost,omitempty"`
}

// ProviderInfo is the credential-safe projection of one provider.
type ProviderInfo struct {
	ID     string               `json:"id"`
	Name   string               `json:"name"`
	Models map[string]ModelInfo `json:"models"`
}

// ProvidersInfo is GET /config/providers: providers and the per-provider default map.
type ProvidersInfo struct {
	Providers []ProviderInfo    `json:"providers"`
	Default   map[string]string `json:"default"`
}

// AgentInfo is the projection of GET /agent used for the allowlist and the permission summary.
type AgentInfo struct {
	Name       string            `json:"name"`
	Mode       string            `json:"mode"`
	Hidden     bool              `json:"hidden,omitempty"`
	Permission map[string]string `json:"permission,omitempty"`
}

// Config reads GET /config into the credential-safe projection.
func (c *Client) Config(ctx context.Context) (ConfigInfo, error) {
	var v ConfigInfo
	e := c.do(ctx, "GET", "/config", nil, &v)
	return v, e
}

// ConfigProviders reads GET /config/providers into the credential-safe projection.
func (c *Client) ConfigProviders(ctx context.Context) (ProvidersInfo, error) {
	var v ProvidersInfo
	e := c.do(ctx, "GET", "/config/providers", nil, &v)
	return v, e
}

// AgentInfos reads GET /agent with the permission summary. It is separate from Agents so the existing
// discovery callers keep their exact decoded shape.
func (c *Client) AgentInfos(ctx context.Context) ([]AgentInfo, error) {
	var v []AgentInfo
	e := c.do(ctx, "GET", "/agent", nil, &v)
	return v, e
}
