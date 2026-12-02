package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// Routing-list validation for ADR-030 section 3.1. The same helpers are used by the strict file parser
// and by `cirak config check`, so an environment value and a file value accept exactly the same strings.

const (
	maxOpenCodeModelLen = 128 // bytes, the same bound the send_prompt schema will use (ADR-030 section 3.1)
	maxOpenCodeAgentLen = 64  // bytes, the existing agent pattern's total
)

var (
	openCodeProviderPart = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@+-]*$`)
	openCodeModelPart    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@+-]*$`)
	openCodeAgentName    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// ValidOpenCodeModel checks one exact provider/model entry. The provider ends at the first '/', the model
// ID may contain further '/'; both parts start with an alphanumeric and allow only the characters the
// ADR lists. '@' and '+' are accepted so Vertex-style IDs are not silently unrepresentable.
func ValidOpenCodeModel(s string) error {
	if len(s) > maxOpenCodeModelLen {
		return fmt.Errorf("an OpenCode model exceeds %d bytes", maxOpenCodeModelLen)
	}
	i := strings.IndexByte(s, '/')
	if i <= 0 || i == len(s)-1 {
		return errors.New("an OpenCode model must be exactly provider/model")
	}
	provider, model := s[:i], s[i+1:]
	if !openCodeProviderPart.MatchString(provider) {
		return errors.New("the OpenCode provider contains a forbidden character")
	}
	for _, part := range strings.Split(model, "/") {
		if part == "" || !openCodeModelPart.MatchString(part) {
			return errors.New("the OpenCode model contains a forbidden character")
		}
	}
	return nil
}

// ValidOpenCodeAgent checks one exact visible primary agent name.
func ValidOpenCodeAgent(s string) error {
	if len(s) > maxOpenCodeAgentLen {
		return fmt.Errorf("an OpenCode agent name exceeds %d bytes", maxOpenCodeAgentLen)
	}
	if !openCodeAgentName.MatchString(s) {
		return errors.New("an OpenCode agent name must start with an alphanumeric and contain only [A-Za-z0-9._-]")
	}
	return nil
}

// ValidClaudeModel checks one exact Claude model/alias accepted by the existing argv pattern.
func ValidClaudeModel(s string) error {
	if !claudecode.ValidModelName(s) {
		return errors.New("a Claude model must match the existing --model pattern")
	}
	return nil
}

func noDuplicates(list []string) error {
	seen := map[string]bool{}
	for _, s := range list {
		if seen[s] {
			return fmt.Errorf("duplicate entry %q", s)
		}
		seen[s] = true
	}
	return nil
}

// ValidateOpenCodeModels validates a configured exact provider/model list.
func ValidateOpenCodeModels(list []string) error {
	if err := noDuplicates(list); err != nil {
		return err
	}
	for _, s := range list {
		if err := ValidOpenCodeModel(s); err != nil {
			return fmt.Errorf("%q: %w", s, err)
		}
	}
	return nil
}

// ValidateOpenCodeAgents validates a configured exact primary-agent name list.
func ValidateOpenCodeAgents(list []string) error {
	if err := noDuplicates(list); err != nil {
		return err
	}
	for _, s := range list {
		if err := ValidOpenCodeAgent(s); err != nil {
			return fmt.Errorf("%q: %w", s, err)
		}
	}
	return nil
}

// ValidateClaudeModels validates a configured exact Claude model list.
func ValidateClaudeModels(list []string) error {
	if err := noDuplicates(list); err != nil {
		return err
	}
	for _, s := range list {
		if err := ValidClaudeModel(s); err != nil {
			return fmt.Errorf("%q: %w", s, err)
		}
	}
	return nil
}

// AgentPermission is the advisory edit/bash summary written by init.
type AgentPermission struct {
	Edit string `json:"edit,omitempty"`
	Bash string `json:"bash,omitempty"`
}

// ParseAgentPermissions parses the optional advisory JSON map. An empty value is an empty map. It never
// turns the map into an authority; config check only warns on the recorded values.
func ParseAgentPermissions(raw string) (map[string]AgentPermission, error) {
	if strings.TrimSpace(raw) == "" {
		return map[string]AgentPermission{}, nil
	}
	var m map[string]AgentPermission
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, errors.New("harness.opencode.agent_permissions must be a JSON object of {edit,bash} strings")
	}
	for name, p := range m {
		if err := ValidOpenCodeAgent(name); err != nil {
			return nil, fmt.Errorf("harness.opencode.agent_permissions: %q is not an agent name", name)
		}
		if p.Edit == "" && p.Bash == "" {
			return nil, fmt.Errorf("harness.opencode.agent_permissions: %q has no edit/bash value", name)
		}
	}
	return m, nil
}

// WarnAgentPermissions returns the agents whose recorded edit/bash is not ask/deny.
func WarnAgentPermissions(m map[string]AgentPermission) []string {
	var out []string
	for name, p := range m {
		if p.Edit != "" && p.Edit != "ask" && p.Edit != "deny" {
			out = append(out, name)
			continue
		}
		if p.Bash != "" && p.Bash != "ask" && p.Bash != "deny" {
			out = append(out, name)
		}
	}
	return out
}
