package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

// MEMORY-GATE (D224 (2), task #2774): list_catalog tells Chat each workspace's memory and how many agents may work in it at once, so that Chat can choose before a start is refused.
func TestACatalogWorkspaceCarriesItsMemoryAndAgentsAtOnceWithinBounds(t *testing.T) {
	p := CleanCatalogProject(CatalogProject{Name: "api", State: "bound", Workspaces: []CatalogWorkspace{
		{Name: "main", State: "running", MemoryMiB: 2048, AgentsAtOnce: 2},
		{Name: "big", State: "stopped", MemoryMiB: 1 << 30, AgentsAtOnce: 99},
		{Name: "neg", State: "stopped", MemoryMiB: -1, AgentsAtOnce: -3},
	}})
	if w := p.Workspaces; len(w) != 3 || w[0].MemoryMiB != 2048 || w[0].AgentsAtOnce != 2 || w[1].MemoryMiB != 0 || w[1].AgentsAtOnce != 0 || w[2].MemoryMiB != 0 || w[2].AgentsAtOnce != 0 {
		t.Fatalf("%+v", p.Workspaces)
	}
	b, _ := json.Marshal(p.Workspaces[0])
	if !strings.Contains(string(b), `"memory_mib":2048,"agents_at_once":2`) {
		t.Errorf("json %s", b)
	}
	if b, _ := json.Marshal(p.Workspaces[1]); strings.Contains(string(b), "memory_mib") || strings.Contains(string(b), "agents_at_once") {
		t.Errorf("a value out of bounds is told: %s", b)
	}
}
