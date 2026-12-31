package mcp

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
)

// RESOURCES-BY-JOB part 2 (task #2781, D227 item 3): set_workspace_resources{project, workspace, resources, idempotency_key} changes a workspace that exists, inside the project's
// ceiling. The Bridge's service does it; the tool checks the shape, says what changed in closed words and sentences, and makes one change of one key once.

type fakeSizer struct {
	mu    sync.Mutex
	calls []SetResourcesRequest
	res   SetResourcesResult
	err   error
}

func (f *fakeSizer) SetResources(_ context.Context, r SetResourcesRequest) (SetResourcesResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r)
	return f.res, f.err
}

func sizerServer(t *testing.T, readOnly bool, z ResourcesSetter) (*sdk.ClientSession, context.Context) {
	t.Helper()
	s := &Server{Token: strings.Repeat("t", 32), ReadOnly: readOnly, Sizer: z}
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	c, err := mcpclient.Connect(ctx, ts.URL, s.Token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, ctx
}

func setRes(t *testing.T, c *sdk.ClientSession, ctx context.Context, a map[string]any) *sdk.CallToolResult {
	t.Helper()
	r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "set_workspace_resources", Arguments: a})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSetWorkspaceResourcesIsRegisteredOnlyWithAServiceAndNotReadOnly(t *testing.T) {
	for _, c := range []struct {
		ro   bool
		z    ResourcesSetter
		want bool
	}{{false, nil, false}, {true, &fakeSizer{}, false}, {false, &fakeSizer{}, true}} {
		cl, ctx := sizerServer(t, c.ro, c.z)
		found := false
		for _, n := range toolNames(t, cl, ctx) {
			found = found || n == "set_workspace_resources"
		}
		if found != c.want {
			t.Errorf("read-only %v, service %v: registered %v", c.ro, c.z != nil, found)
		}
	}
}

func TestSetWorkspaceResourcesPassesTheChoiceAndSaysWhatChanged(t *testing.T) {
	f := &fakeSizer{res: SetResourcesResult{Resources: Resources{MemoryMiB: 4096, CPUs: 1, Agents: 2, DiskGiB: 30}, From: "chosen", Applied: "at_next_start", Notes: []string{"memory_waits", "agent_slowed", "free text"}}}
	c, ctx := sizerServer(t, false, f)
	r := setRes(t, c, ctx, map[string]any{"project": "api", "workspace": "build", "resources": map[string]any{"cpus": 1, "disk_gib": 30}, "idempotency_key": "key-size-0001"})
	if r.IsError {
		t.Fatalf("%+v", r)
	}
	out := decode[SetResourcesOutput](t, r)
	if len(f.calls) != 1 || f.calls[0] != (SetResourcesRequest{Project: "api", Workspace: "build", Resources: Resources{CPUs: 1, DiskGiB: 30}}) {
		t.Fatalf("calls %+v", f.calls)
	}
	if out.Workspace != "build" || out.Resources != (ResourcesInfo{MemoryMiB: 4096, CPUs: 1, Agents: 2, DiskGiB: 30, From: "chosen"}) || out.Applied != "at_next_start" || len(out.Notes) != 2 ||
		!strings.Contains(out.Notes[0], "next start") || !strings.Contains(out.Notes[1], "slow") {
		t.Errorf("%+v", out)
	}
	// the same key: the recorded answer, no second change; another change with it is a conflict
	r = setRes(t, c, ctx, map[string]any{"project": "api", "workspace": "build", "resources": map[string]any{"cpus": 1, "disk_gib": 30}, "idempotency_key": "key-size-0001"})
	if out := decode[SetResourcesOutput](t, r); r.IsError || !out.Replayed || len(f.calls) != 1 {
		t.Errorf("a replay: %+v %d calls", out, len(f.calls))
	}
	r = setRes(t, c, ctx, map[string]any{"project": "api", "workspace": "build", "resources": map[string]any{"cpus": 2}, "idempotency_key": "key-size-0001"})
	if !r.IsError || decode[execution.Error](t, r).Code != "IDEMPOTENCY_CONFLICT" || len(f.calls) != 1 {
		t.Errorf("another change with the key: %+v", r)
	}
	// no workspace is main
	setRes(t, c, ctx, map[string]any{"project": "api", "resources": map[string]any{"agents": 1}, "idempotency_key": "key-size-0002"})
	if f.calls[1].Workspace != "main" {
		t.Errorf("no workspace: %+v", f.calls[1])
	}
}

func TestSetWorkspaceResourcesRefusesBadInputBeforeTheServiceAndUnderReadOnly(t *testing.T) {
	f := &fakeSizer{res: SetResourcesResult{Resources: Resources{MemoryMiB: 4096, CPUs: 1, Agents: 2, DiskGiB: 30}, From: "chosen", Applied: "now"}}
	c, ctx := sizerServer(t, false, f)
	for _, bad := range []map[string]any{
		{"project": "api", "resources": map[string]any{}}, {"project": "api"}, {"resources": map[string]any{"cpus": 1}}, {"project": "../x", "resources": map[string]any{"cpus": 1}},
		{"project": "api", "workspace": "Main", "resources": map[string]any{"cpus": 1}}, {"project": "api", "resources": map[string]any{"cpus": 9}},
		{"project": "api", "resources": map[string]any{"memory_mib": 100}}, {"project": "api", "resources": map[string]any{"pids": 5}}, {"project": "api", "resources": map[string]any{"cpus": 1}, "agent": "a1"},
	} {
		bad["idempotency_key"] = "key-size-bad1"
		if r := setRes(t, c, ctx, bad); !r.IsError {
			t.Errorf("%v accepted", bad)
		}
	}
	if r := setRes(t, c, ctx, map[string]any{"project": "api", "resources": map[string]any{"cpus": 1}, "idempotency_key": "short"}); !r.IsError {
		t.Error("a short key accepted")
	}
	if len(f.calls) != 0 {
		t.Errorf("the service was called %+v", f.calls)
	}
}

func TestSetWorkspaceResourcesTellsNothingAServiceSaysOutsideItsWords(t *testing.T) {
	for _, res := range []SetResourcesResult{
		{Resources: Resources{MemoryMiB: 4096, CPUs: 1, Agents: 2, DiskGiB: 30}, From: "chosen", Applied: "soon"},
		{Resources: Resources{MemoryMiB: 4096, CPUs: 1, Agents: 2, DiskGiB: 30}, From: "elsewhere", Applied: "now"},
	} {
		c, ctx := sizerServer(t, false, &fakeSizer{res: res})
		if r := setRes(t, c, ctx, map[string]any{"project": "api", "resources": map[string]any{"cpus": 1}, "idempotency_key": "key-size-word"}); !r.IsError {
			t.Errorf("%+v told", res)
		}
	}
}

func TestSetWorkspaceResourcesTellsARefusalInItsSentence(t *testing.T) {
	for err, want := range map[error][]string{
		&WorkspaceError{Reason: ReasonOverCeiling, Over: &Over{Field: "cpus", Want: 6, Ceiling: 2}}: {"workspace_over_ceiling", "ceiling of 2"},
		&WorkspaceError{Reason: ReasonDiskDown}:                                                     {"workspace_disk_down", "only be raised"},
		&WorkspaceError{Reason: ReasonNoWorkspace}:                                                  {"workspace_not_found", "create_session"},
		&WorkspaceError{Reason: "workspace_host_full"}:                                              {"FORBIDDEN"},
	} {
		f := &fakeSizer{err: err}
		c, ctx := sizerServer(t, false, f)
		r := setRes(t, c, ctx, map[string]any{"project": "api", "resources": map[string]any{"cpus": 1}, "idempotency_key": "key-size-ref1"})
		e := decode[execution.Error](t, r)
		for _, w := range want {
			if !r.IsError || !strings.Contains(e.Code+" "+e.Message, w) {
				t.Errorf("%v: %+v lacks %q", err, e, w)
			}
		}
	}
}

// The handler checks the key itself too (the schema is one wall; a caller in process meets the second).
func TestSetWorkspaceResourcesChecksTheKeyBehindTheSchema(t *testing.T) {
	f := &fakeSizer{res: SetResourcesResult{Resources: Resources{MemoryMiB: 4096, CPUs: 1, Agents: 2, DiskGiB: 30}, From: "chosen", Applied: "now"}}
	s := &Server{Sizer: f}
	for _, k := range []string{"short", strings.Repeat("k", 129)} {
		if _, err := s.setResourcesCall(context.Background(), args{Project: "api", Resources: &Resources{CPUs: 1}, IdempotencyKey: k}); err == nil {
			t.Errorf("key of %d bytes accepted", len(k))
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("the service was called %+v", f.calls)
	}
}

// FIX-2865 (D's P2-3): a refusal whose rollback could not be written says so, names the provider's closed word only when it is one, and says what holds now and how to undo it.
func TestAFailedRollbackIsTold(t *testing.T) {
	err := setResourcesRefusal(&WorkspaceError{Reason: ReasonChoiceKept, Err: errors.Join(&WorkspaceError{Reason: "workspace_host_full"}, errors.New("store down"))})
	got := err.Error()
	for _, w := range []string{"workspace_choice_kept", "(workspace_host_full)", "could not be written back", "next start", "earlier values"} {
		if !strings.Contains(got, w) {
			t.Errorf("%q lacks %q", got, w)
		}
	}
	if strings.Contains(got, "store down") {
		t.Errorf("the store's error reaches Chat: %q", got)
	}
	if got := setResourcesRefusal(&WorkspaceError{Reason: ReasonChoiceKept, Err: &WorkspaceError{Reason: "Free <text>"}}).Error(); strings.Contains(got, "Free") || !strings.Contains(got, "the change was refused and") {
		t.Errorf("a word that is not closed: %q", got)
	}
}
