package opencode

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The three documented permission shapes must never fail the agent list: the SDK object with a
// record-valued bash, the runtime PermissionV1 ruleset array, and the flat string object some
// fixtures use. An unknown shape degrades to an empty summary, never an error.
func TestAgentInfosDecodesPermissionShapes(t *testing.T) {
	body := `[
 {"name":"flat","mode":"primary","permission":{"edit":"allow","bash":"deny"}},
 {"name":"sdk","mode":"primary","permission":{"edit":"ask","bash":{"*":"allow","git *":"deny"},"webfetch":"allow"}},
 {"name":"rules","mode":"subagent","permission":[{"permission":"edit","pattern":"*","action":"deny"},{"permission":"bash","pattern":"*","action":"ask"}]},
 {"name":"unknown","mode":"primary","permission":{"edit":{"nested":true},"bash":42}}
]`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer ts.Close()
	c, err := New(ts.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	infos, err := c.AgentInfos(context.Background())
	if err != nil {
		t.Fatalf("AgentInfos: %v", err)
	}
	if len(infos) != 4 {
		t.Fatalf("agents = %d", len(infos))
	}
	want := map[string]map[string]string{
		"flat":    {"edit": "allow", "bash": "deny"},
		"sdk":     {"edit": "ask", "bash": "allow"},
		"rules":   {"edit": "deny", "bash": "ask"},
		"unknown": {},
	}
	for _, a := range infos {
		got := a.PermissionSummary()
		w, ok := want[a.Name]
		if !ok {
			t.Fatalf("unexpected agent %q", a.Name)
		}
		for k, v := range w {
			if got[k] != v {
				t.Errorf("%s %s = %q, want %q (summary %v)", a.Name, k, got[k], v, got)
			}
		}
		if a.Name == "unknown" && len(got) != 0 {
			t.Errorf("unknown shape must give an empty summary, got %v", got)
		}
	}
	// The existing discovery decoder keeps its exact shape and must also tolerate every shape.
	agents, err := c.Agents(context.Background())
	if err != nil {
		t.Fatalf("Agents must still decode every shape: %v", err)
	}
	if len(agents) != 4 {
		t.Fatalf("Agents returned %d", len(agents))
	}
}

// The documented 1.19.4 defaults start with `"*": "allow"`; the default build agent has no edit/bash
// rule, so only the wildcard name matches. Plan adds an edit deny map with a pattern allow. The summary
// is the least restrictive action over every matching rule/pattern (a conservative ceiling).
func TestPermissionSummaryWildcardDefaults(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want map[string]string
	}{
		{"build ruleset", `[{"permission":"*","pattern":"*","action":"allow"},{"permission":"doom_loop","pattern":"*","action":"ask"},{"permission":"plan_enter","pattern":"*","action":"allow"}]`, map[string]string{"edit": "allow", "bash": "allow"}},
		{"plan ruleset", `[{"permission":"*","pattern":"*","action":"allow"},{"permission":"edit","pattern":"*","action":"deny"},{"permission":"edit","pattern":".opencode/plans/*.md","action":"allow"}]`, map[string]string{"edit": "allow", "bash": "allow"}},
		{"flat wildcard", `{"*":"allow"}`, map[string]string{"edit": "allow", "bash": "allow"}},
		{"flat wildcard with deny", `{"*":"allow","edit":"deny"}`, map[string]string{"edit": "allow", "bash": "allow"}},
		{"prefix rule", `[{"permission":"bash","pattern":"*","action":"deny"},{"permission":"ba*","pattern":"*","action":"ask"}]`, map[string]string{"bash": "ask"}},
		{"question mark", `[{"permission":"ed?t","pattern":"*","action":"allow"}]`, map[string]string{"edit": "allow"}},
		{"leading star", `[{"permission":"*it","pattern":"*","action":"allow"}]`, map[string]string{"edit": "allow"}},
		{"middle star", `[{"permission":"e*t","pattern":"*","action":"allow"}]`, map[string]string{"edit": "allow"}},
		{"exact rule", `[{"permission":"edit","pattern":"*","action":"deny"}]`, map[string]string{"edit": "deny"}},
		{"empty array", `[]`, map[string]string{}},
		{"empty object", `{}`, map[string]string{}},
		{"null", `null`, map[string]string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ProjectPermission([]byte(tc.raw))
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Errorf("%s = %q, want %q (all %v)", k, got[k], v, got)
				}
			}
		})
	}
}

func TestPermissionSummaryDropsHostileAndDeepValues(t *testing.T) {
	for _, raw := range []string{
		`[{"permission":"*","pattern":"*","action":"yolo"}]`,
		`[{"permission":"edit","pattern":"*","action":"allow\u001b[31m"}]`,
		`{"bash":{"*":"yolo","git *":"allow\u001b[0m"}}`,
		`{"edit":"allow","bash":"deny","other":"yolo"}`,
	} {
		got := ProjectPermission([]byte(raw))
		for k, v := range got {
			if k != "edit" && k != "bash" {
				t.Errorf("%s: unexpected tool %q", raw, k)
			}
			if v != "allow" && v != "ask" && v != "deny" {
				t.Errorf("%s: hostile action reached the summary: %q", raw, v)
			}
		}
	}
	// 2000 nested records: the depth cap returns an empty summary instead of recursing.
	var b strings.Builder
	b.WriteString(`{"edit":`)
	for i := 0; i < 2000; i++ {
		b.WriteString(`{"n":`)
	}
	b.WriteString(`"allow"`)
	for i := 0; i < 2000; i++ {
		b.WriteString(`}`)
	}
	b.WriteString(`}`)
	if got := ProjectPermission([]byte(b.String())); len(got) != 0 {
		t.Fatalf("deep value produced %v", got)
	}
}

// The top-level 64 KiB cap is separate from the nested/per-value cap: every nested value here is
// tiny, so only the head-of-function cap makes the projection "unavailable". Without it the reducer
// would walk the wide map and report edit=deny from the small direct entry.
func TestPermissionTopLevelSizeCap(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{`)
	for i := 0; i < 3000; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `"tool-%d":{"x":"allow"}`, i)
	}
	b.WriteString(`,"edit":"deny"}`)
	if len(b.String()) <= 64<<10 {
		t.Fatalf("fixture is only %d bytes", len(b.String()))
	}
	if got := ProjectPermission([]byte(b.String())); len(got) != 0 {
		t.Fatalf("an over-64KiB top-level value produced %v", got)
	}
}
