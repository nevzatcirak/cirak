package docker

import (
	"encoding/json"
	"sort"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// OC-C1 (ADR-038 A19 part 3, D266 point 3): the hosts a model's account opens in a workspace's egress proxy. A static table, one row for each provider of the closed list of the console's "Add a provider"
// (and the three D266 names), **only the provider's exact model-API host, as the vendor's own page states it** (read 2027-01-02; the page is named in each row). Never a general cloud API host, never a
// shared domain, never a wildcard, never a name typed by a person: a custom provider has no row here and opens nothing. A row opens only for a profile that HOLDS the key its body refers to.
var modelHosts = map[string]struct{ Host, Page string }{
	"anthropic":   {"api.anthropic.com", "https://platform.claude.com/docs/en/api/overview"},
	"openai":      {"api.openai.com", "https://developers.openai.com/api/reference/overview"},
	"openrouter":  {"openrouter.ai", "https://openrouter.ai/docs/quickstart"}, // the page also names eu.openrouter.ai for Business and Enterprise plans: not in the table (no plan is known)
	"google":      {"generativelanguage.googleapis.com", "https://aistudio.google.com/docs"},
	"deepseek":    {"api.deepseek.com", "https://api-docs.deepseek.com/"},
	"opencode":    {"opencode.ai", "https://opencode.ai/docs/zen"}, // OpenCode Zen: its base is under https://opencode.ai/inference/ (the host also serves the product's site: the vendor's own page states this one)
	"opencode-go": {"opencode.ai", "https://opencode.ai/docs/go"},  // OpenCode Go: https://opencode.ai/inference/go
}

// ModelHostProviders are the provider ids of the table, sorted (the console's list and the tests read them).
func ModelHostProviders() []string {
	out := make([]string, 0, len(modelHosts))
	for id := range modelHosts {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// AccountHosts are the model hosts a profile's accounts open: for each provider of the profile's OpenCode body that has a row in the table and whose `apiKey` refers to a secret the profile holds,
// the row's host. Sorted, each once. A body that cannot be read, a provider with no row (a custom one), a reference to a secret the profile does not hold, and a reserved secret (a harness login) open nothing.
func AccountHosts(d workspace.ProfileData) []string {
	if d.OpenCode == "" {
		return nil
	}
	var b struct {
		Provider map[string]struct {
			Options struct {
				APIKey json.RawMessage `json:"apiKey"`
			} `json:"options"`
		} `json:"provider"`
	}
	if json.Unmarshal([]byte(d.OpenCode), &b) != nil {
		return nil
	}
	held := map[string]bool{}
	for _, s := range d.Secrets {
		held[s.Name] = true
	}
	seen := map[string]bool{}
	var out []string
	for id, pv := range b.Provider {
		row, ok := modelHosts[id]
		if !ok {
			continue
		}
		var ref struct {
			Secret string `json:"secret"`
		}
		if len(pv.Options.APIKey) == 0 || json.Unmarshal(pv.Options.APIKey, &ref) != nil || ref.Secret == "" || !held[ref.Secret] || ref.Secret == claudeTokenName || ref.Secret == claudeCredsName {
			continue
		}
		if !seen[row.Host] {
			seen[row.Host] = true
			out = append(out, row.Host)
		}
	}
	sort.Strings(out)
	return out
}
