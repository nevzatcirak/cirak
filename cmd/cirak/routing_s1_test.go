package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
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
			_, _ = w.Write([]byte(`[{"name":"build","mode":"primary","permission":{"edit":"allow","bash":{"*":"allow","git *":"deny"}}},{"name":"plan","mode":"primary","permission":[{"permission":"edit","pattern":"*","action":"deny"},{"permission":"bash","pattern":"*","action":"ask"}]},{"name":"explore","mode":"subagent"}]`))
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
	if len(inv.Agents) != 3 || inv.Agents[0].Permission["bash"] != "allow" || inv.Agents[1].Permission["edit"] != "deny" || inv.Agents[1].Permission["bash"] != "ask" {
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
	r, err := routingConfig(env)
	if err != nil {
		t.Fatal(err)
	}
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

func TestProbeRoutingRechecksOwnerBeforeCredentialRequests(t *testing.T) {
	var paths []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/config":
			_, _ = w.Write([]byte(`{"model":"p/a"}`))
		case "/config/providers":
			_, _ = w.Write([]byte(`{"providers":[]}`))
		case "/agent":
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer ts.Close()
	calls := 0
	_, err := probeRoutingWith(context.Background(), ts.URL, "user", "pw", func() error {
		calls++
		if calls == 2 {
			return errors.New("owner changed")
		}
		return nil
	})
	if err == nil {
		t.Fatal("a failed owner recheck must stop the reads")
	}
	if len(paths) != 1 || paths[0] != "/config" {
		t.Fatalf("no credential-bearing request may follow the failed recheck; requests: %v", paths)
	}
	// Without a credential there is nothing to recheck and all three reads run.
	paths = nil
	calls = 0
	if _, err := probeRoutingWith(context.Background(), ts.URL, "", "", func() error { calls++; return nil }); err != nil {
		t.Fatal(err)
	}
	if calls != 0 || len(paths) != 3 {
		t.Fatalf("no-credential probe: calls=%d paths=%v", calls, paths)
	}
}

func TestSelectedDefaultMissingDegradesAndExplicitStillFails(t *testing.T) {
	w := &wizard{
		o: &initOptions{},
		routing: routingInventory{
			Models: []string{"p/a"}, DefaultModel: "p/missing",
			Agents: []routingAgent{{Name: "sub", Mode: "subagent"}, {Name: "plan", Mode: "primary"}}, DefaultAgent: "sub",
		},
	}
	if models, err := w.selectedModels(); err != nil || models != nil {
		t.Fatalf("a missing default model must degrade, got %v %v", models, err)
	}
	if agents, err := w.selectedAgents(); err != nil || agents != nil {
		t.Fatalf("a non-visible default agent must degrade, got %v %v", agents, err)
	}
	w.o.allowModels = listFlag{"p/missing"}
	if _, err := w.selectedModels(); err == nil {
		t.Fatal("an explicit --allow-model absent from the inventory must still refuse")
	}
	w.o.allowModels = nil
	w.o.allDetected = true
	models, err := w.selectedModels()
	if err != nil || strings.Join(models, ",") != "p/a" {
		t.Fatalf("--all-detected writes the live inventory: %v %v", models, err)
	}
}

func TestDetectRoutingFiltersInvalidIDsAndNotes(t *testing.T) {
	w := &wizard{
		o:     &initOptions{},
		ocURL: "http://127.0.0.1:4096",
		d: initDeps{routing: func(context.Context, string, string, string, func() error) (routingInventory, error) {
			return routingInventory{
				Models:       []string{"p/a", "bad model", "p/" + strings.Repeat("a", 130)},
				DefaultModel: "p/missing",
				Agents:       []routingAgent{{Name: "hidden", Mode: "primary", Hidden: true}, {Name: "sub", Mode: "subagent"}, {Name: "build", Mode: "primary"}, {Name: "\x1b[31mred", Mode: "primary"}},
				DefaultAgent: "sub",
			}, nil
		}},
	}
	w.detectRouting()
	if !w.routingDetected {
		t.Fatal("detection must be recorded")
	}
	if got := strings.Join(w.routing.Models, ","); got != "p/a" {
		t.Fatalf("models after filtering = %q", got)
	}
	if w.routingDroppedModels != 2 || w.routingDroppedAgents != 1 || !w.routingDefaultModelMissing || !w.routingDefaultAgentMissing {
		t.Fatalf("notes state dropped=%d/%d modelMissing=%v agentMissing=%v", w.routingDroppedModels, w.routingDroppedAgents, w.routingDefaultModelMissing, w.routingDefaultAgentMissing)
	}
	if !strings.Contains(w.routingNote, "outside the allowlist charset") || !strings.Contains(w.routingNote, "not in the live inventory") || !strings.Contains(w.routingNote, "not a visible primary") || !strings.Contains(w.routingNote, "agent name") {
		t.Fatalf("note = %q", w.routingNote)
	}
}

func TestRoutingSummaryShowsInventoryAndPermissions(t *testing.T) {
	w := &wizard{
		o:               &initOptions{},
		routingDetected: true,
		routing: routingInventory{
			Models: []string{"p/a", "p/b"}, DefaultModel: "p/a",
			Agents: []routingAgent{
				{Name: "build", Mode: "primary", Permission: map[string]string{"edit": "allow", "bash": "allow"}},
				{Name: "plan", Mode: "primary", Permission: map[string]string{"edit": "deny", "bash": "deny"}},
				{Name: "internal", Mode: "primary", Hidden: true},
			},
			DefaultAgent: "build",
		},
	}
	got := strings.Join(w.routingSummaryLines(), "\n")
	for _, want := range []string{"default p/a (global model)", "detected 2 model(s)", "default build", "detected 2 visible primary agent(s)", "build edit=allow bash=allow", "plan edit=deny bash=deny"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "internal") {
		t.Errorf("a hidden agent must not be in the summary:\n%s", got)
	}
}

func TestAllDetectedWithYesIsRefused(t *testing.T) {
	if _, err := parseInitFlags([]string{"--all-detected", "--yes"}, io.Discard); err == nil || !strings.Contains(err.Error(), "cannot be combined with --yes") {
		t.Fatalf("--all-detected --yes must be refused, got %v", err)
	}
}

func TestRoutingConfigValidatesTheListsAtStart(t *testing.T) {
	cases := []map[string]string{
		{"CIRAK_OPENCODE_MODELS": "bad model"},
		{"CIRAK_OPENCODE_AGENTS": "bad agent"},
		{"CIRAK_CLAUDE_MODELS": "bad model"},
		{"CIRAK_CLAUDE_MODELS": "sonnet", "CIRAK_CLAUDE_MODEL": "opus"},
		{"CIRAK_OPENCODE_AGENT_PERMISSIONS": `{"build":{"edit":"ask","extra":"x"}}`},
	}
	for _, env := range cases {
		if _, err := routingConfig(func(k string) string { return env[k] }); err == nil {
			t.Errorf("routingConfig accepted %v", env)
		}
	}
	if r, err := routingConfig(func(string) string { return "" }); err != nil || r != nil {
		t.Fatalf("an absent configuration must stay nil: %v %v", r, err)
	}
}

func TestCheckClaudeModelsWithoutTheAdapter(t *testing.T) {
	run := func(env map[string]string) (int, string) {
		var buf bytes.Buffer
		rep := &report{out: &buf}
		checkClaudeModels(rep, func(k string) string { return env[k] })
		return rep.refused, buf.String()
	}
	if n, out := run(map[string]string{"CIRAK_CLAUDE_MODELS": "sonnet,opus"}); n != 0 || !strings.Contains(out, "harness.claude.models") {
		t.Fatalf("a valid list with the adapter off: %d %s", n, out)
	}
	if n, _ := run(map[string]string{"CIRAK_CLAUDE_MODELS": "sonnet", "CIRAK_CLAUDE_MODEL": "opus"}); n == 0 {
		t.Fatal("model outside the list must be refused even with the adapter off")
	}
	if n, _ := run(map[string]string{"CIRAK_CLAUDE_MODELS": "bad model"}); n == 0 {
		t.Fatal("an invalid list must be refused even with the adapter off")
	}
}

func TestProbeRoutingCapsTheModelList(t *testing.T) {
	var body strings.Builder
	body.WriteString(`{"providers":[{"id":"p","models":{`)
	for i := 0; i < opencode.MaxModels+1; i++ {
		if i > 0 {
			body.WriteString(",")
		}
		fmt.Fprintf(&body, `"m%d":{"id":"m%d"}`, i, i)
	}
	body.WriteString(`}}]}`)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/config/providers" {
			_, _ = w.Write([]byte(body.String()))
			return
		}
		if r.URL.Path == "/config" {
			_, _ = w.Write([]byte(`{"model":"p/m0"}`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer ts.Close()
	inv := probeRouting(context.Background(), ts.URL, "", "")
	if len(inv.Models) != opencode.MaxModels || !inv.ModelsTruncated {
		t.Fatalf("models = %d truncated=%v", len(inv.Models), inv.ModelsTruncated)
	}
}

func TestProductionDepsWiresRouting(t *testing.T) {
	d := productionDeps(func(string) string { return "" }, strings.NewReader(""), io.Discard, io.Discard)
	if d.routing == nil {
		t.Fatal("production init must wire the routing detection; otherwise S1 detection is a no-op")
	}
}

func TestRoutingSummaryUnavailableAndEscapesNames(t *testing.T) {
	w := &wizard{
		o:               &initOptions{},
		routingDetected: true,
		routing: routingInventory{
			Models: []string{"p/a"}, DefaultModel: "bad model",
			Agents:       []routingAgent{{Name: "\x1b[31mred", Mode: "primary"}, {Name: "plan", Mode: "primary"}},
			DefaultAgent: "\x1b]0;x\x07evil",
		},
	}
	got := strings.Join(w.routingSummaryLines(), "\n")
	if strings.Contains(got, "\x1b") {
		t.Fatalf("a server-controlled name reached the summary: %q", got)
	}
	for _, want := range []string{"(invalid model name dropped)", "(invalid agent name dropped)", "plan edit=unavailable bash=unavailable"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
}

func TestInitUsageNamesTheDetectionReads(t *testing.T) {
	for _, want := range []string{"/config/providers", "/agent", "listener-owner"} {
		if !strings.Contains(initUsage, want) {
			t.Errorf("init help lacks %q", want)
		}
	}
}

// R3-LIVE (#809 R3-3): the init summary lets the operator choose which detected models Chat may route to: default only (Enter), all
// detected, or a list. The choice is models-only (it never widens the agents) and an unknown model is refused.
func newModelWizard(answers string) (*wizard, *strings.Builder) {
	var out strings.Builder
	w := &wizard{
		routing: routingInventory{Models: []string{"p/b", "p/a", "p/c"}, DefaultModel: "p/a", DefaultAgent: "plan",
			Agents: []routingAgent{{Name: "plan", Mode: "primary"}, {Name: "build", Mode: "primary"}}},
		routingDetected: true, o: &initOptions{},
		in: bufio.NewReader(strings.NewReader(answers)),
	}
	w.d.stdout = &out
	return w, &out
}

func TestTheModelChoiceOfTheSummaryIsDefaultOnlyAllDetectedOrAList(t *testing.T) {
	// Enter keeps default only
	w, _ := newModelWizard("\n")
	if err := w.editModels(); err != nil {
		t.Fatal(err)
	}
	if m, err := w.selectedModels(); err != nil || strings.Join(m, ",") != "p/a" {
		t.Fatalf("default only: %v %v", m, err)
	}
	// all detected: the default first, models only (agents stay default only)
	w, _ = newModelWizard("a\n")
	if err := w.editModels(); err != nil {
		t.Fatal(err)
	}
	m, err := w.selectedModels()
	if err != nil || len(m) != 3 || m[0] != "p/a" {
		t.Fatalf("all detected: %v %v", m, err)
	}
	if ag, err := w.selectedAgents(); err != nil || strings.Join(ag, ",") != "plan" {
		t.Fatalf("the model choice widened the agents: %v %v", ag, err)
	}
	// a list: only those, the default first when it is among them
	w, _ = newModelWizard("p/c,p/a\n")
	if err := w.editModels(); err != nil {
		t.Fatal(err)
	}
	if m, err := w.selectedModels(); err != nil || strings.Join(m, ",") != "p/a,p/c" {
		t.Fatalf("a list: %v %v", m, err)
	}
	// an unknown model is refused and the earlier choice stays
	w, out := newModelWizard("p/zzz\n")
	if err := w.editModels(); err != nil {
		t.Fatal(err)
	}
	if w.modelChoice != "" || !strings.Contains(out.String(), "not in the detected") {
		t.Fatalf("an unknown model: choice %q, output %q", w.modelChoice, out.String())
	}
}

func TestTheRoutingSummaryTellsWhereTheModelChoiceIs(t *testing.T) {
	w, _ := newModelWizard("")
	lines := strings.Join(w.routingSummaryLines(), "\n")
	if !strings.Contains(lines, "default only") || !strings.Contains(lines, "models") {
		t.Fatalf("the summary does not say how to allow more models:\n%s", lines)
	}
	w.modelChoice = "all"
	if got := strings.Join(w.routingSummaryLines(), "\n"); !strings.Contains(got, "allowed: all 3 detected") {
		t.Fatalf("after the choice:\n%s", got)
	}
}

// #817 P3-4: --allow-model / --all-detected give an explicit model list that wins over the summary's `models` choice; the edit says so
// and changes nothing (it is refused, never silently ignored).
func TestTheModelsEditIsRefusedWhenTheCommandLineGaveAnExplicitList(t *testing.T) {
	for name, set := range map[string]func(*initOptions){
		"allow-model":  func(o *initOptions) { o.allowModels = []string{"p/b"} },
		"all-detected": func(o *initOptions) { o.allDetected = true },
	} {
		w, out := newModelWizard("a\n")
		set(w.o)
		before, _ := w.selectedModels()
		if err := w.editModels(); err != nil {
			t.Fatal(err)
		}
		after, _ := w.selectedModels()
		if w.modelChoice != "" || strings.Join(before, ",") != strings.Join(after, ",") {
			t.Errorf("%s: the edit changed the choice (%q) or the list (%v -> %v)", name, w.modelChoice, before, after)
		}
		if !strings.Contains(out.String(), "wins") || !strings.Contains(out.String(), "rerun init without") {
			t.Errorf("%s: the edit did not say that the explicit list wins: %q", name, out.String())
		}
	}
}
