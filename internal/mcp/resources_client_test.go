package mcp

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/mcpclient"
	"github.com/nevzatcirak/cirak/internal/security"
)

// CHAIN-31c (#3021, D's P3-1 in #3015): the resources travel the whole way, the tool's input, the conversion to args (the registration's Resources: a.Resources) and the workspace source.
// The other resources tests call create directly; a mutant that drops them in the conversion is killed here.
func TestResourcesOverTheMCPTransportReachTheWorkspaceSource(t *testing.T) {
	e, _, pw, _ := projEnv(t, "")
	rw := &resWS{namedWS: &namedWS{agentWS: &agentWS{projWS: pw}}, view: WorkspaceView{Resources: Resources{MemoryMiB: 4096, CPUs: 2, Agents: 2, DiskGiB: 20}, ResourcesFrom: "chosen"}}
	e.cc.SetWorkspaces(rw)
	pol, err := security.New([]string{e.rootA}, []string{"ses_none"})
	if err != nil {
		t.Fatal(err)
	}
	e.s.Policy = pol
	e.s.Token = strings.Repeat("t", 32)
	ts := httptest.NewServer(e.s)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client, err := mcpclient.Connect(ctx, ts.URL, e.s.Token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	args := map[string]any{"project": "api", "workspace": "build", "resources": map[string]any{"memory_mib": 4096, "cpus": 2, "agents": 2, "disk_gib": 20}, "idempotency_key": "key-mcp-res001"}
	out := decode[CreateOutput](t, invoke(t, client, "create_session", args, false))
	if len(rw.seen) != 1 || rw.seen[0] != (Resources{MemoryMiB: 4096, CPUs: 2, Agents: 2, DiskGiB: 20}) {
		t.Fatalf("the source saw %+v", rw.seen)
	}
	if r := out.Workspace.Resources; r == nil || r.From != "chosen" {
		t.Errorf("the answer: %+v", r)
	}
}
