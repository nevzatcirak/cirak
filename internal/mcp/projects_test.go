package mcp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/mcpclient"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-033 S1 (D55): the read-only list_projects tool.

type fakeLister struct{ entries []projects.Entry }

func (f fakeLister) List() []projects.Entry { return f.entries }

func projectsClient(t *testing.T, cfg *ProjectsConfig) (listed []string, call func() *ProjectsOutput, raw func() string) {
	t.Helper()
	s := &Server{Token: strings.Repeat("t", 32), Projects: cfg}
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	c, err := mcpclient.Connect(ctx, ts.URL, s.Token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	tools, err := c.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		listed = append(listed, tl.Name)
	}
	var last string
	call = func() *ProjectsOutput {
		r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "list_projects"})
		if err != nil || r.IsError {
			t.Fatalf("list_projects: %v %+v", err, r)
		}
		b, _ := json.Marshal(r.StructuredContent)
		last = string(b)
		var out ProjectsOutput
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return &out
	}
	return listed, call, func() string { return last }
}

func hasName(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func TestListProjectsIsAbsentWithoutProjectsConfiguration(t *testing.T) {
	listed, _, _ := projectsClient(t, nil)
	if hasName(listed, "list_projects") {
		t.Fatalf("list_projects is registered without configuration: %v", listed)
	}
	listed, _, _ = projectsClient(t, &ProjectsConfig{}) // a nil registry registers nothing either
	if hasName(listed, "list_projects") {
		t.Fatalf("list_projects is registered without a registry: %v", listed)
	}
}

func TestListProjectsListsTheRegistryAndNothingElse(t *testing.T) {
	reg := fakeLister{entries: []projects.Entry{
		{Name: "shyntr", Remote: "shyntr/shyntr", Harnesses: []string{"opencode", "claudecode"}, TrustInstructions: true, State: "cloned", CreatedAt: "2026-12-04T10:00:00Z"},
		{Name: "support", Remote: "shyntr/support", Harnesses: []string{"opencode"}, State: "registered", CreatedAt: "2026-12-04T11:00:00Z"},
	}}
	listed, call, raw := projectsClient(t, &ProjectsConfig{Registry: reg, Max: 50})
	if !hasName(listed, "list_projects") {
		t.Fatalf("list_projects is not registered: %v", listed)
	}
	out := call()
	if out.Count != 2 || out.Limit != 50 || len(out.Projects) != 2 || out.Projects[0].Name != "shyntr" || out.Projects[0].Remote != "shyntr/shyntr" ||
		!out.Projects[0].TrustInstructions || len(out.Projects[0].Harnesses) != 2 || out.Projects[0].State != "cloned" || out.Projects[1].TrustInstructions {
		t.Fatalf("output: %+v", out)
	}
	for _, banned := range []string{"https://", "clone_root", "credential", "remote_allow", "token", "/srv", "/etc"} {
		if strings.Contains(raw(), banned) {
			t.Errorf("list_projects shows %q: %s", banned, raw())
		}
	}
}

func TestListProjectsEmptyRegistryIsAnEmptyListNotNull(t *testing.T) {
	_, call, raw := projectsClient(t, &ProjectsConfig{Registry: fakeLister{}, Max: 5})
	out := call()
	if out.Count != 0 || out.Projects == nil || !strings.Contains(raw(), `"projects":[]`) {
		t.Fatalf("empty registry: %s", raw())
	}
}

// the tool can only read: the registry view it takes has the one method List
func TestProjectListerIsReadOnly(t *testing.T) {
	typ := reflect.TypeOf((*ProjectLister)(nil)).Elem()
	if typ.NumMethod() != 1 || typ.Method(0).Name != "List" {
		t.Fatalf("ProjectLister methods: %d", typ.NumMethod())
	}
	if mutating("list_projects") {
		t.Fatal("list_projects must not be a mutating tool")
	}
}

func TestListProjectsRejectsArguments(t *testing.T) {
	if err := validateArgs("list_projects", args{}); err != nil {
		t.Fatalf("no arguments: %v", err)
	}
	for _, a := range []args{{SessionID: "opencode:ses_x"}, {ExecutionID: "x"}, {Prompt: "x"}} {
		if err := validateArgs("list_projects", a); err == nil {
			t.Errorf("%+v accepted", a)
		}
	}
}

// the input schema is the empty closed object: a client cannot pass a filter, a path or a URL
func TestListProjectsInputSchemaIsTheEmptyClosedObject(t *testing.T) {
	s := &Server{Token: strings.Repeat("t", 32), Projects: &ProjectsConfig{Registry: fakeLister{}, Max: 5}}
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := mcpclient.Connect(ctx, ts.URL, s.Token)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	tools, _ := c.ListTools(ctx, nil)
	for _, tl := range tools.Tools {
		if tl.Name != "list_projects" {
			continue
		}
		raw, _ := json.Marshal(tl.InputSchema)
		var in struct {
			Type string         `json:"type"`
			Add  *bool          `json:"additionalProperties"`
			Prop map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(raw, &in); err != nil || in.Type != "object" || in.Add == nil || *in.Add || len(in.Prop) != 0 {
			t.Fatalf("input schema = %s", raw)
		}
		for _, bad := range []map[string]any{{"url": "https://x"}, {"path": "/etc"}, {"limit": 5}} {
			if r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "list_projects", Arguments: bad}); err == nil && !r.IsError {
				t.Errorf("arguments %v were accepted", bad)
			}
		}
		return
	}
	t.Fatal("list_projects is not listed")
}
