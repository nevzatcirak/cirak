//go:build unix

package main

import (
	"context"
	"strings"
	"testing"
)

// The two slices that met in the merge of main (ADR-030 S1, #723) into ADR-021 A1 S1 (#724) must keep both
// behaviours: init writes the single-user Claude section and the default OpenCode routing in one run, and the
// Claude model list is checked in single_user mode too.

func TestInitWritesTheSingleUserSectionAndTheDefaultRoutingTogether(t *testing.T) {
	c := newClaudeIH(t, goodSpec())
	c.extra = func(d *initDeps) {
		d.routing = func(context.Context, string, string, string, func() error) (routingInventory, error) {
			return routingInventory{
				Models: []string{"provider/a", "provider/b"}, DefaultModel: "provider/a",
				Agents:       []routingAgent{{Name: "build", Mode: "primary", Permission: map[string]string{"edit": "allow", "bash": "allow"}}},
				DefaultAgent: "build",
			}, nil
		}
	}
	if code := c.init(c.yesArgs("--claude")...); code != 0 {
		t.Fatalf("exit %d:\n%s", code, c.all())
	}
	f := c.claudeKeys(t)
	for k, want := range map[string]string{
		"harness.claude.mode": "single_user", "harness.claude.versions": "2.1.325",
		"harness.opencode.models": "provider/a", "harness.opencode.agents": "build",
	} {
		if got := f.EnvForm(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if !strings.Contains(c.out.String(), "result: clean") {
		t.Fatalf("the merged config must check clean:\n%s", c.out.String())
	}
}

func TestSingleUserModeStillChecksTheClaudeModelList(t *testing.T) {
	c := newCSCheck(t)
	env := func(k string) string { return c.env[k] }
	c.env["CIRAK_CLAUDE_MODELS"] = "sonnet,opus"
	c.env["CIRAK_CLAUDE_MODEL"] = "haiku"
	var out strings.Builder
	rep := &report{out: &out}
	checkClaude(rep, env, nil, c.roots, nil, false, fakeUID, func() (string, error) { return c.f.home, nil }, c.cfg)
	if rep.refused == 0 || !strings.Contains(out.String(), "harness.claude.model must be one of harness.claude.models") {
		t.Fatalf("a model outside harness.claude.models must be refused in single_user (independent of the adapter):\n%s", out.String())
	}
	c.env["CIRAK_CLAUDE_MODEL"] = ""
	c.env["CIRAK_CLAUDE_MODELS"] = "sonnet,bad model"
	out.Reset()
	rep = &report{out: &out}
	checkClaude(rep, env, nil, c.roots, nil, false, fakeUID, func() (string, error) { return c.f.home, nil }, c.cfg)
	if rep.refused == 0 || !strings.Contains(out.String(), "harness.claude.models") {
		t.Fatalf("an invalid list must be refused in single_user:\n%s", out.String())
	}
}
