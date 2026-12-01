package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
)

func TestProbeRoutingReadsOnlyTheSafeProjection(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/config":
			_, _ = w.Write([]byte(`{"model":"provider/a","default_agent":"plan"}`))
		case "/config/providers":
			_, _ = w.Write([]byte(`{"providers":[{"id":"provider","name":"P","key":"DECOY-KEY","options":{"apiKey":"DECOY-OPTION"},"models":{"a":{"id":"a"},"b":{"id":"b","cost":{"input":1}}}}],"default":{"provider":"a"}}`))
		case "/agent":
			_, _ = w.Write([]byte(`[{"name":"build","mode":"primary","permission":{"edit":"allow","bash":"allow"}},{"name":"plan","mode":"primary","permission":{"edit":"deny","bash":"deny"}},{"name":"explore","mode":"subagent"}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	inv := probeRouting(context.Background(), ts.URL, "", "")
	if got, want := strings.Join(inv.Models, ","), "provider/a,provider/b"; got != want {
		t.Fatalf("models = %q, want %q", got, want)
	}
	if inv.DefaultModel != "provider/a" || inv.DefaultAgent != "plan" {
		t.Fatalf("defaults = %q/%q", inv.DefaultModel, inv.DefaultAgent)
	}
	if len(inv.Agents) != 3 || inv.Agents[1].Permission["edit"] != "deny" {
		t.Fatalf("agents = %+v", inv.Agents)
	}
	raw, _ := json.Marshal(inv)
	if strings.Contains(string(raw), "DECOY") {
		t.Fatalf("credential decoy reached the inventory: %s", raw)
	}
}

func TestSelectedDefaultOnlyAndExplicitWidening(t *testing.T) {
	w := &wizard{routing: routingInventory{
		Models: []string{"p/b", "p/a"}, DefaultModel: "p/a",
		Agents: []routingAgent{{Name: "plan", Mode: "primary"}, {Name: "build", Mode: "primary"}, {Name: "explore", Mode: "subagent"}}, DefaultAgent: "plan",
	}, o: &initOptions{}}
	models, err := w.selectedModels()
	if err != nil || strings.Join(models, ",") != "p/a" {
		t.Fatalf("default models = %v, %v", models, err)
	}
	agents, err := w.selectedAgents()
	if err != nil || strings.Join(agents, ",") != "plan" {
		t.Fatalf("default agents = %v, %v", agents, err)
	}
	w.o.allowModels = listFlag{"p/b"}
	w.o.allowAgents = listFlag{"build"}
	models, err = w.selectedModels()
	if err != nil || strings.Join(models, ",") != "p/b" {
		t.Fatalf("widened models = %v, %v", models, err)
	}
	agents, err = w.selectedAgents()
	if err != nil || strings.Join(agents, ",") != "build" {
		t.Fatalf("widened agents = %v, %v", agents, err)
	}
	w.o.allDetected = true
	models, err = w.selectedModels()
	if err != nil || len(models) != 2 || models[0] != "p/a" {
		t.Fatalf("all models = %v, %v", models, err)
	}
	agents, err = w.selectedAgents()
	if err != nil || len(agents) != 2 || agents[0] != "plan" {
		t.Fatalf("all agents = %v, %v", agents, err)
	}
	w.o.allDetected = false
	w.o.allowAgents = listFlag{"explore"}
	if _, err := w.selectedAgents(); err == nil {
		t.Fatal("a subagent was accepted as an allowlist entry")
	}
}

func TestRoutingConfigBuildsTheCapabilityView(t *testing.T) {
	env := func(k string) string {
		return map[string]string{
			"CIRAK_OPENCODE_MODELS": "p/a,p/b", "CIRAK_OPENCODE_AGENTS": "plan,build",
			"CIRAK_CLAUDE_MODELS":              "sonnet,opus",
			"CIRAK_OPENCODE_AGENT_PERMISSIONS": `{"build":{"edit":"allow"}}`,
		}[k]
	}
	r := routingConfig(env)
	if r == nil || r.DefaultModel != "p/a" || r.DefaultAgent != "plan" || r.ClaudeDefault != "sonnet" {
		t.Fatalf("routing config = %+v", r)
	}
	if got := r.AgentPermissions["build"]["edit"]; got != "allow" {
		t.Fatalf("permission = %q", got)
	}
}

func TestRenderWritesOnlyTheDefaultRoutingByDefault(t *testing.T) {
	w := &wizard{
		d:     initDeps{now: func() time.Time { return time.Unix(1, 0) }, random: rand.Reader},
		o:     &initOptions{roots: listFlag{"/tmp"}},
		ocURL: "http://127.0.0.1:4096", listen: "127.0.0.1:8080", tokenPath: "/tmp/token", lockDir: "/tmp/lock",
		expires: time.Unix(2, 0),
		routing: routingInventory{
			Models: []string{"provider/b", "provider/a"}, DefaultModel: "provider/a",
			Agents:       []routingAgent{{Name: "build", Mode: "primary", Permission: map[string]string{"edit": "allow", "bash": "allow"}}, {Name: "plan", Mode: "primary", Permission: map[string]string{"edit": "deny", "bash": "deny"}}},
			DefaultAgent: "build",
		},
	}
	cfg, _, err := w.render()
	if err != nil {
		t.Fatal(err)
	}
	f, err := config.Parse(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.Values["harness.opencode.models"].List, ","); got != "provider/a" {
		t.Fatalf("default models = %q", got)
	}
	if got := strings.Join(f.Values["harness.opencode.agents"].List, ","); got != "build" {
		t.Fatalf("default agents = %q", got)
	}
	if f.Has("harness.opencode.agent_permissions") {
		t.Fatal("default-only init wrote an advisory permission map")
	}
	w.o.allDetected = true
	cfg, _, err = w.render()
	if err != nil {
		t.Fatal(err)
	}
	f, err = config.Parse(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.Values["harness.opencode.models"].List, ","); got != "provider/a,provider/b" {
		t.Fatalf("widened models = %q", got)
	}
	raw := f.EnvForm("harness.opencode.agent_permissions")
	if !strings.Contains(raw, "plan") || strings.Contains(raw, "build") {
		t.Fatalf("advisory map = %q, want plan only", raw)
	}
}
