package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
)

func anyStrings(v any) []string {
	var out []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// MODEL-PER-AGENT (D225): without harness.claude.models a prompt may name one of the four aliases; `default` is the configured model; anything else is refused before a child starts, and a list that is set stays the rule.
func TestAPromptMayNameAClaudeAliasWhenNoListIsSet(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	f.anyModel = true // only the MCP layer decides here
	for i, c := range []struct{ asked, ran string }{{"opus", "opus"}, {"sonnet", "sonnet"}, {"haiku", "haiku"}, {"default", "claude-sonnet-5-5"}} {
		claudeIdle(f)
		key := "alias-key-0000" + string(rune('a'+i))
		x, err := mcpclient.Call[execution.Execution](context.Background(), client, "send_prompt", PromptInput{SessionID: claudeGlobal, Prompt: "x", IdempotencyKey: key, Model: c.asked})
		if err != nil || x.Model != c.ran {
			t.Errorf("%s: %+v %v (want to run %s)", c.asked, x, err, c.ran)
		}
	}
	for _, bad := range []string{"best", "opusplan", "claude-opus-4-1", "Opus"} {
		claudeIdle(f)
		f.spawned = 0
		code := s2Code(t, client, PromptInput{SessionID: claudeGlobal, Prompt: "x", IdempotencyKey: "alias-bad-" + strings.ReplaceAll(strings.ToLower(bad), "[", "-"), Model: bad})
		if code != "MODEL_NOT_ALLOWED" || f.spawned != 0 {
			t.Errorf("%q: %q, spawned %d", bad, code, f.spawned)
		}
	}
}

func TestAListThatIsSetStaysTheRuleForTheMcpLayerToo(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	claudeS3Routing(bridge)
	f.anyModel = true                                    // only the MCP layer decides here
	for _, alias := range []string{"haiku", "default"} { // an alias that the list does not hold
		if code := s2Code(t, client, PromptInput{SessionID: claudeGlobal, Prompt: "x", IdempotencyKey: "list-rule-" + alias, Model: alias}); code != "MODEL_NOT_ALLOWED" {
			t.Errorf("%s with a list: %q", alias, code)
		}
	}
}

// the long-context forms are not names the argv accepts, so they are refused at the first check, with or without a list.
func TestALongContextFormIsRefusedByTheModelCheckWhetherOrNotAListIsSet(t *testing.T) {
	for _, s := range []*Server{{}, {Routing: &RoutingConfig{ClaudeModels: []string{"sonnet"}}}} {
		if _, err := s.resolveClaudeModel("sonnet[1m]"); err == nil || !strings.Contains(err.Error(), "MODEL_NOT_ALLOWED") && !strings.Contains(err.Error(), "--model pattern") {
			t.Errorf("sonnet[1m]: %v", err)
		}
	}
}
