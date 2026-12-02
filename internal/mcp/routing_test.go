package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/security"
)

func TestHarnessCapabilitiesCarryTheS1RoutingView(t *testing.T) {
	root := t.TempDir()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/session":
			_, _ = w.Write([]byte(`[{"id":"ses_a","directory":"` + filepath.ToSlash(root) + `"}]`))
		case "/session/ses_a":
			_, _ = w.Write([]byte(`{"id":"ses_a","directory":"` + filepath.ToSlash(root) + `"}`))
		case "/session/status":
			_, _ = w.Write([]byte(`{}`))
		case "/permission":
			_, _ = w.Write([]byte(`[]`))
		case "/session/ses_a/message":
			_, _ = w.Write([]byte(`[]`))
		case "/agent":
			_, _ = w.Write([]byte(`[{"name":"plan","mode":"primary","permission":[{"permission":"edit","pattern":"*","action":"deny"},{"permission":"bash","pattern":"*","action":"ask"}]},{"name":"build","mode":"primary","permission":{"*":"allow"}},{"name":"fallback","mode":"primary","permission":{"unknown":42}},{"name":"empty","mode":"primary","permission":{}},{"name":"internal","mode":"primary","hidden":true}]`))
		case "/doc":
			_, _ = w.Write([]byte(`{"paths":{}}`))
		case "/config/providers":
			_, _ = w.Write([]byte(`{"providers":[{"id":"p","name":"P","key":"DECOY-KEY","options":{"apiKey":"DECOY-OPTION"},"models":{"a":{"id":"a"},"b":{"id":"b","cost":{"input":1,"output":2,"cache":{"read":0.5},"experimentalOver200K":{"input":9}}}}}],"default":{"p":"a"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	client, err := opencode.New(upstream.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	policy, err := security.New([]string{root}, []string{"ses_a"})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Client: client, Policy: policy, ReadOnly: true, Routing: &RoutingConfig{
		AllowedModels: []string{"p/a", "p/b"}, AllowedAgents: []string{"plan", "build", "fallback", "empty"},
		DefaultModel: "p/a", DefaultAgent: "plan",
		AgentPermissions: map[string]map[string]string{"fallback": {"edit": "allow"}},
	}}
	out, err := s.call(context.Background(), "get_harness_capabilities", args{SessionID: "opencode:ses_a"})
	if err != nil {
		t.Fatal(err)
	}
	c := out.(Capabilities)
	if strings.Join(c.AllowedModels, ",") != "p/a,p/b" || c.DefaultModel != "p/a" || c.DefaultAgent != "plan" {
		t.Fatalf("allowed/default fields: %+v", c)
	}
	if len(c.AllowedAgents) != 4 || c.AllowedAgents[0].Name != "plan" || c.AllowedAgents[0].PermissionSource != "live" || c.AllowedAgents[0].Permission["edit"] != "deny" || c.AllowedAgents[0].Permission["bash"] != "ask" {
		t.Fatalf("allowed agents (ruleset): %+v", c.AllowedAgents)
	}
	if c.AllowedAgents[1].PermissionSource != "live" || c.AllowedAgents[1].Permission["edit"] != "allow" || c.AllowedAgents[1].Permission["bash"] != "allow" {
		t.Fatalf("allowed agents (SDK record): %+v", c.AllowedAgents[1])
	}
	if c.AllowedAgents[2].PermissionSource != "recorded" || c.AllowedAgents[2].Permission["edit"] != "allow" {
		t.Fatalf("allowed agents (recorded fallback): %+v", c.AllowedAgents[2])
	}
	if c.AllowedAgents[3].PermissionSource != "unavailable" || len(c.AllowedAgents[3].Permission) != 0 {
		t.Fatalf("allowed agents (unavailable): %+v", c.AllowedAgents[3])
	}
	if len(c.Models) != 2 || c.Models[0].ID != "p/a" || !c.Models[0].Default || c.Models[0].Cost != nil || c.Models[1].Cost == nil {
		t.Fatalf("live models: %+v", c.Models)
	}
	if c.Models[1].Cost.Input == nil || *c.Models[1].Cost.Input != 1 || c.Models[1].Cost.Output == nil || *c.Models[1].Cost.Output != 2 || c.Models[1].Cost.Cache == nil || c.Models[1].Cost.Cache.Read == nil || *c.Models[1].Cost.Cache.Read != 0.5 || c.Models[1].Cost.Cache.Write != nil {
		t.Fatalf("projected cost: %+v", c.Models[1].Cost)
	}
	raw, _ := json.Marshal(c)
	if strings.Contains(string(raw), "DECOY") {
		t.Fatalf("credential decoy reached capabilities: %s", raw)
	}
}

func TestHarnessCapabilitiesCapsTheModelList(t *testing.T) {
	root := t.TempDir()
	var body strings.Builder
	body.WriteString(`{"providers":[{"id":"p","models":{`)
	for i := 0; i < 501; i++ {
		if i > 0 {
			body.WriteString(",")
		}
		fmt.Fprintf(&body, `"m%d":{"id":"m%d"}`, i, i)
	}
	body.WriteString(`}}]}`)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/session":
			_, _ = w.Write([]byte(`[{"id":"ses_a","directory":"` + filepath.ToSlash(root) + `"}]`))
		case "/session/ses_a":
			_, _ = w.Write([]byte(`{"id":"ses_a","directory":"` + filepath.ToSlash(root) + `"}`))
		case "/session/status":
			_, _ = w.Write([]byte(`{}`))
		case "/permission":
			_, _ = w.Write([]byte(`[]`))
		case "/session/ses_a/message":
			_, _ = w.Write([]byte(`[]`))
		case "/agent":
			_, _ = w.Write([]byte(`[{"name":"plan","mode":"primary","permission":{"edit":"deny","bash":"deny"}}]`))
		case "/doc":
			_, _ = w.Write([]byte(`{"paths":{}}`))
		case "/config/providers":
			_, _ = w.Write([]byte(body.String()))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	client, err := opencode.New(upstream.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	policy, err := security.New([]string{root}, []string{"ses_a"})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Client: client, Policy: policy, ReadOnly: true, Routing: &RoutingConfig{
		AllowedModels: []string{"p/m0"}, DefaultModel: "p/m0",
		AllowedAgents: []string{"plan"}, DefaultAgent: "plan",
	}}
	out, err := s.call(context.Background(), "get_harness_capabilities", args{SessionID: "opencode:ses_a"})
	if err != nil {
		t.Fatal(err)
	}
	c := out.(Capabilities)
	if len(c.Models) != 500 || !strings.Contains(c.Evidence, "first 500 models") {
		t.Fatalf("models = %d, evidence = %q", len(c.Models), c.Evidence)
	}
}
