package opencode

import (
	"context"
	"encoding/json"
	"strings"
)

// ConfigInfo is the credential-safe projection of GET /config needed by ADR-030 S1. It deliberately
// has no provider options, keys or env fields: only the global model and the default agent name.
type ConfigInfo struct {
	Model        string `json:"model"`
	DefaultAgent string `json:"default_agent"`
}

// MaxModels bounds the live model list relayed by init and get_harness_capabilities. The client's 8 MiB
// response cap bounds each read; this bounds the (potentially much larger) catalogue written to Chat.
const MaxModels = 500

// ModelInfo is one model declaration. Cost is kept as raw JSON until ProjectCost has accepted its
// documented numeric shape; nothing else is decoded, so no provider key or options reach the Bridge.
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

// AgentInfo is the projection of GET /agent used for the allowlist and the permission summary. The
// permission field is raw on purpose: OpenCode 1.19.4 documents an object whose bash value is a record
// (SDK) and an array of PermissionV1 rules (source), and a typed map made the whole agent list fail.
type AgentInfo struct {
	Name       string          `json:"name"`
	Mode       string          `json:"mode"`
	Hidden     bool            `json:"hidden,omitempty"`
	Permission json.RawMessage `json:"permission,omitempty"`
}

// PermissionSummary reduces the raw permission value to the advisory edit/bash summary. It accepts
// the flat string object, the SDK object with record values, the PermissionV1 rule array and any
// nested combination; an unknown shape yields an empty summary and never an error. For a record, the
// least restrictive action wins (allow > ask > deny), because the summary must show the privilege
// delta, not the most restrictive pattern.
func (a AgentInfo) PermissionSummary() map[string]string { return ProjectPermission(a.Permission) }

type permissionRule struct {
	Permission string `json:"permission"`
	Pattern    string `json:"pattern"`
	Action     string `json:"action"`
}

const (
	// maxPermissionBytes and maxPermissionDepth bound the reducer: the documented permission shapes are
	// tiny; a huge or deeply nested value is a non-conforming server and becomes "unavailable", never
	// unbounded CPU in get_harness_capabilities or init.
	maxPermissionBytes = 64 << 10
	maxPermissionDepth = 4
)

var permissionRank = map[string]int{"deny": 0, "ask": 1, "allow": 2}

func normalizePermissionAction(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if _, ok := permissionRank[s]; ok {
		return s
	}
	return ""
}

func leastRestrictive(actions []string) string {
	best := ""
	for _, a := range actions {
		a = normalizePermissionAction(a)
		if a == "" {
			continue
		}
		if best == "" || permissionRank[a] > permissionRank[best] {
			best = a
		}
	}
	return best
}

// wildcardPermission mirrors OpenCode's Wildcard.match for permission names: `*` matches any
// sequence (anywhere in the pattern), `?` matches one character, and the whole string is anchored.
// Lower-casing keeps the summary's conservative direction.
func wildcardPermission(pattern, tool string) bool {
	p := []byte(strings.ToLower(strings.TrimSpace(pattern)))
	t := []byte(strings.ToLower(tool))
	i, j, star, match := 0, 0, -1, 0
	for i < len(t) {
		if j < len(p) && (p[j] == '?' || p[j] == t[i]) {
			i++
			j++
			continue
		}
		if j < len(p) && p[j] == '*' {
			star, match = j, i
			j++
			continue
		}
		if star >= 0 {
			j = star + 1
			match++
			i = match
			continue
		}
		return false
	}
	for j < len(p) && p[j] == '*' {
		j++
	}
	return j == len(p)
}

// ProjectPermission is the tolerant reducer behind PermissionSummary. It accepts the flat string object
// (including a `"*"` key), the SDK object whose values are records, the PermissionV1 rule array and nested
// combinations. For edit and bash it takes the least restrictive action over every rule whose permission
// name wildcard-matches the tool, across all rule patterns: a conservative privilege ceiling, never an
// understatement (see ADR-030 section 3.2). An unknown or over-large/deep shape yields an empty summary and
// never an error.
func ProjectPermission(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(raw) == 0 || len(raw) > maxPermissionBytes {
		return out
	}
	var rules []permissionRule
	if err := json.Unmarshal(raw, &rules); err == nil && rules != nil {
		return summarizeRules(rules)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err == nil && obj != nil {
		for _, tool := range []string{"edit", "bash"} {
			var actions []string
			for name, v := range obj {
				if !wildcardPermission(name, tool) {
					continue
				}
				if a := summarizePermissionValue(v, tool, 1); a != "" {
					actions = append(actions, a)
				}
			}
			if a := leastRestrictive(actions); a != "" {
				out[tool] = a
			}
		}
	}
	return out
}

func summarizeRules(rules []permissionRule) map[string]string {
	out := map[string]string{}
	for _, tool := range []string{"edit", "bash"} {
		var actions []string
		for _, r := range rules {
			if !wildcardPermission(r.Permission, tool) {
				continue
			}
			if a := normalizePermissionAction(r.Action); a != "" {
				actions = append(actions, a)
			}
		}
		if a := leastRestrictive(actions); a != "" {
			out[tool] = a
		}
	}
	return out
}

func summarizePermissionValue(raw json.RawMessage, tool string, depth int) string {
	if depth > maxPermissionDepth || len(raw) == 0 || len(raw) > maxPermissionBytes {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return normalizePermissionAction(s)
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) == nil {
		var actions []string
		for _, v := range m {
			if a := summarizePermissionValue(v, tool, depth+1); a != "" {
				actions = append(actions, a)
			}
		}
		return leastRestrictive(actions)
	}
	var rules []permissionRule
	if json.Unmarshal(raw, &rules) == nil {
		var actions []string
		matched := false
		for _, r := range rules {
			if r.Permission != "" && !wildcardPermission(r.Permission, tool) {
				continue
			}
			matched = true
			if a := normalizePermissionAction(r.Action); a != "" {
				actions = append(actions, a)
			}
		}
		if matched {
			return leastRestrictive(actions)
		}
	}
	return ""
}

// ModelCacheCost is the documented cache part of Model.cost. Values are pointers so "not declared"
// stays distinct from a declared zero.
type ModelCacheCost struct {
	Read  *float64 `json:"read,omitempty"`
	Write *float64 `json:"write,omitempty"`
}

// ModelCost is the documented numeric part of Model.cost. The unit is not stated by the server and is
// never converted or compared; only these fields are relayed.
type ModelCost struct {
	Input  *float64        `json:"input,omitempty"`
	Output *float64        `json:"output,omitempty"`
	Cache  *ModelCacheCost `json:"cache,omitempty"`
}

// ProjectCost accepts a documented numeric cost object and drops anything else. A malformed value is
// "not declared", never an error that would fail the provider list.
func ProjectCost(raw json.RawMessage) *ModelCost {
	if len(raw) == 0 {
		return nil
	}
	var c ModelCost
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil
	}
	if c.Cache != nil && c.Cache.Read == nil && c.Cache.Write == nil {
		c.Cache = nil
	}
	if c.Input == nil && c.Output == nil && c.Cache == nil {
		return nil
	}
	return &c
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

// AgentInfos reads GET /agent with the permission field kept raw for the tolerant summary. It is
// separate from Agents so the existing discovery callers keep their exact decoded shape.
func (c *Client) AgentInfos(ctx context.Context) ([]AgentInfo, error) {
	var v []AgentInfo
	e := c.do(ctx, "GET", "/agent", nil, &v)
	return v, e
}
