package mcp

import (
	"context"
	"encoding/json"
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
			_, _ = w.Write([]byte(`[{"name":"plan","mode":"primary","permission":{"edit":"deny","bash":"deny"}},{"name":"build","mode":"primary","permission":{"edit":"allow","bash":"allow"}},{"name":"internal","mode":"primary","hidden":true}]`))
		case "/doc":
			_, _ = w.Write([]byte(`{"paths":{}}`))
		case "/config/providers":
			_, _ = w.Write([]byte(`{"providers":[{"id":"p","name":"P","key":"DECOY-KEY","options":{"apiKey":"DECOY-OPTION"},"models":{"a":{"id":"a"},"b":{"id":"b","cost":{"input":1}}}}],"default":{"p":"a"}}`))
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
		AllowedModels: []string{"p/a", "p/b"}, AllowedAgents: []string{"plan", "build"},
		DefaultModel: "p/a", DefaultAgent: "plan",
		AgentPermissions: map[string]map[string]string{"build": {"edit": "allow"}},
	}}
	out, err := s.call(context.Background(), "get_harness_capabilities", args{SessionID: "opencode:ses_a"})
	if err != nil {
		t.Fatal(err)
	}
	c := out.(Capabilities)
	if strings.Join(c.AllowedModels, ",") != "p/a,p/b" || c.DefaultModel != "p/a" || c.DefaultAgent != "plan" {
		t.Fatalf("allowed/default fields: %+v", c)
	}
	if len(c.AllowedAgents) != 2 || c.AllowedAgents[0].Name != "plan" || c.AllowedAgents[1].Permission["edit"] != "allow" {
		t.Fatalf("allowed agents: %+v", c.AllowedAgents)
	}
	if len(c.Models) != 2 || c.Models[0].ID != "p/a" || !c.Models[0].Default || c.Models[0].Cost != nil || c.Models[1].Cost == nil {
		t.Fatalf("live models: %+v", c.Models)
	}
	raw, _ := json.Marshal(c)
	if strings.Contains(string(raw), "DECOY") {
		t.Fatalf("credential decoy reached capabilities: %s", raw)
	}
}
