package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
	"github.com/nevzatcirak/cirak/internal/security"
)

// TOOLS-LIST-CHECK: the schema a connector reads from `tools/list`. The desk's connector showed the pre-ADR-030 `send_prompt`
// schema (no `model`/`agent`) after a refresh; this drives the production server builder (newMCPServer, the one main() uses, with
// the routing configuration applied the way main() applies it) and pins what `tools/list` advertises, so a stale schema in a
// client is provably a client cache and a regression in the registration fails here.

// sendPromptSchema is the part of the advertised `send_prompt` input schema this test pins.
type sendPromptSchema struct {
	Type                 string `json:"type"`
	AdditionalProperties *bool  `json:"additionalProperties"`
	Required             []string
	Properties           map[string]struct {
		Type        string `json:"type"`
		Description string `json:"description"`
		MaxLength   *int   `json:"maxLength"`
		MinLength   *int   `json:"minLength"`
		Pattern     string `json:"pattern"`
		AnyOf       []struct {
			Pattern string `json:"pattern"`
		} `json:"anyOf"`
	} `json:"properties"`
}

// advertisedSendPrompt builds the production server (routing applied or not), lists its tools over a real MCP session and
// returns the decoded `send_prompt` input schema.
func advertisedSendPrompt(t *testing.T, env func(string) string) sendPromptSchema {
	t.Helper()
	root := t.TempDir()
	up := httptest.NewServer(http.NotFoundHandler()) // tools/list makes no native call
	t.Cleanup(up.Close)
	client, err := opencode.New(up.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	runs := execution.NewWithTiming(client, 5*time.Second, 5*time.Millisecond)
	t.Cleanup(runs.Close)
	policy, err := security.New([]string{root}, []string{"ses_a"})
	if err != nil {
		t.Fatal(err)
	}
	srv := newMCPServer(client, runs, strings.Repeat("t", 32), policy, nil, false, nil)
	if env != nil {
		routing, err := routingConfig(env)
		if err != nil {
			t.Fatal(err)
		}
		srv.Routing = routing
	}
	front := httptest.NewServer(srv)
	t.Cleanup(front.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := mcpclient.Connect(ctx, front.URL, srv.Token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	tools, err := c.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		if tl.Name != "send_prompt" {
			continue
		}
		raw, err := json.Marshal(tl.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		var s sendPromptSchema
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	t.Fatal("tools/list does not advertise send_prompt")
	return sendPromptSchema{}
}

func assertSendPromptModelAgent(t *testing.T, s sendPromptSchema) {
	t.Helper()
	if s.Type != "object" || s.AdditionalProperties == nil || *s.AdditionalProperties {
		t.Fatalf("send_prompt input is not a closed object: type=%q additionalProperties=%v", s.Type, s.AdditionalProperties)
	}
	req := append([]string(nil), s.Required...)
	sort.Strings(req)
	if strings.Join(req, ",") != "idempotency_key,prompt,session_id" {
		t.Fatalf("required = %v: model and agent must stay optional", s.Required)
	}
	model, ok := s.Properties["model"]
	if !ok {
		t.Fatalf("send_prompt does not advertise model (properties %v)", keys(s.Properties))
	}
	if model.Type != "string" || model.MaxLength == nil || *model.MaxLength != 128 || len(model.AnyOf) != 2 ||
		model.AnyOf[0].Pattern != `^[A-Za-z0-9][A-Za-z0-9._:@+-]*/[A-Za-z0-9][A-Za-z0-9._:@+/-]*$` ||
		model.AnyOf[1].Pattern != `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$` {
		t.Fatalf("model schema = %+v", model)
	}
	// SCHEMA-DESC: the guidance text must reach the connector; jsonschema-go reads only the `jsonschema` struct tag, so a
	// `description` tag is silently dropped (the advertised property then has no description).
	if strings.TrimSpace(model.Description) == "" {
		t.Fatalf("send_prompt model advertises no description: %+v", model)
	}
	agent, ok := s.Properties["agent"]
	if !ok {
		t.Fatalf("send_prompt does not advertise agent (properties %v)", keys(s.Properties))
	}
	if agent.Type != "string" || agent.MaxLength == nil || *agent.MaxLength != 64 || agent.Pattern != `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$` {
		t.Fatalf("agent schema = %+v", agent)
	}
	// the advertised patterns behave as ADR-030 says: provider/model or an alias for model, a visible agent name for agent
	anyMatch := func(value string) bool {
		for _, a := range model.AnyOf {
			if regexp.MustCompile(a.Pattern).MatchString(value) {
				return true
			}
		}
		return false
	}
	for _, ok := range []string{"anthropic/claude-sonnet-4", "openrouter/vendor/model:free", "sonnet", "claude-opus-4"} {
		if !anyMatch(ok) {
			t.Errorf("model %q is refused by the advertised schema", ok)
		}
	}
	for _, bad := range []string{"", "../x", "a b", "-x", "provider/", "/model", "x\ny"} {
		if anyMatch(bad) {
			t.Errorf("model %q is accepted by the advertised schema", bad)
		}
	}
	if strings.TrimSpace(agent.Description) == "" {
		t.Fatalf("send_prompt agent advertises no description: %+v", agent)
	}
	agentRe := regexp.MustCompile(agent.Pattern)
	for _, ok := range []string{"build", "plan", "my-agent.v2"} {
		if !agentRe.MatchString(ok) {
			t.Errorf("agent %q is refused by the advertised schema", ok)
		}
	}
	for _, bad := range []string{"", "-x", "a b", "a/b", "x\ny"} {
		if agentRe.MatchString(bad) {
			t.Errorf("agent %q is accepted by the advertised schema", bad)
		}
	}
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestToolsListAdvertisesSendPromptModelAndAgentByDefault(t *testing.T) {
	assertSendPromptModelAgent(t, advertisedSendPrompt(t, nil))
}

// main() assigns routingConfig(env) to the server. The routing allowlists are enforced server-side and do not change the advertised
// schema, so this case asserts nothing routing-dependent: it only guards against a future schema change coupled to routing (it does not
// prove that main() applies the routing; the default case above already pins the shape).
func TestToolsListAdvertisesSendPromptModelAndAgentWithRoutingConfigured(t *testing.T) {
	env := map[string]string{
		"CIRAK_OPENCODE_MODELS": "anthropic/claude-sonnet-4,openai/gpt-5",
		"CIRAK_OPENCODE_AGENTS": "build,plan",
		"CIRAK_CLAUDE_MODELS":   "sonnet,opus",
	}
	assertSendPromptModelAgent(t, advertisedSendPrompt(t, func(k string) string { return env[k] }))
}
