//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/execution"
)

var _ admin.Releaser = (*execution.Manager)(nil)

type countingReleaser struct{ calls int }

func (c *countingReleaser) ReleaseGuard(context.Context, string, string, execution.ReleaseOptions) (execution.ReleaseEvidence, error) {
	c.calls++
	return execution.ReleaseEvidence{NativeRead: true, NativeState: "idle", CorrelatedUser: "found", SettleMS: 5000}, nil
}

func adminDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "hbcli")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err = os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

// ADR-020 group 9: the admin socket is never opened in read-only mode.
func TestAdminSocketNotOpenedReadOnly(t *testing.T) {
	path := filepath.Join(adminDir(t), "admin.sock")
	srv, err := openAdmin(envOf(map[string]string{"CIRAK_ADMIN_SOCKET": path}), true, &countingReleaser{}, nil, nil, nil)
	if err != nil || srv != nil {
		t.Fatalf("read-only: srv=%v err=%v", srv, err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("socket created in read-only mode: %v", err)
	}
	if srv, err := openAdmin(envOf(nil), false, &countingReleaser{}, nil, nil, nil); err != nil || srv != nil {
		t.Fatalf("unset socket: srv=%v err=%v", srv, err)
	}
}

func TestAdminSocketUnsafeDirectoryFailsStartup(t *testing.T) {
	dir := adminDir(t)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if srv, err := openAdmin(envOf(map[string]string{"CIRAK_ADMIN_SOCKET": filepath.Join(dir, "admin.sock")}), false, &countingReleaser{}, nil, nil, nil); err == nil {
		srv.Close()
		t.Fatal("0755 directory accepted")
	}
}

func TestAdminCLIReleaseGuard(t *testing.T) {
	path := filepath.Join(adminDir(t), "admin.sock")
	runs := &countingReleaser{}
	srv, err := openAdmin(envOf(map[string]string{"CIRAK_ADMIN_SOCKET": path}), false, runs, nil, nil, nil)
	if err != nil || srv == nil {
		t.Fatalf("writer: srv=%v err=%v", srv, err)
	}
	defer srv.Close()
	env := envOf(map[string]string{"CIRAK_ADMIN_SOCKET": path})
	var out, errOut bytes.Buffer
	code := runAdmin([]string{"release-guard", "--session", "opencode:ses_example", "--execution", "0f1e2d3c4b5a69788796a5b4c3d2e1f0", "--ticket", "OPS-1234"}, env, &out, &errOut)
	if code != 0 || runs.calls != 1 {
		t.Fatalf("exit %d calls %d stderr %q", code, runs.calls, errOut.String())
	}
	var resp admin.Response
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil || resp.Outcome != "released" || resp.Evidence == nil {
		t.Fatalf("stdout %q: %v", out.String(), err)
	}
	// A refused request exits 1.
	out.Reset()
	code = runAdmin([]string{"release-guard", "--session", "ses_bare", "--execution", "0f1e2d3c4b5a69788796a5b4c3d2e1f0", "--ticket", "OPS-1234"}, env, &out, &errOut)
	if code != 1 || !strings.Contains(out.String(), `"refused"`) || runs.calls != 1 {
		t.Fatalf("refusal: exit %d calls %d out %q", code, runs.calls, out.String())
	}
}

func TestAdminCLIUsage(t *testing.T) {
	env := envOf(map[string]string{"CIRAK_ADMIN_SOCKET": "/nonexistent/admin.sock"})
	for name, args := range map[string][]string{
		"no_subcommand":  {},
		"unknown":        {"restart"},
		"missing_ticket": {"release-guard", "--session", "opencode:ses_x", "--execution", "0f1e2d3c4b5a69788796a5b4c3d2e1f0"},
		"bad_ticket":     {"release-guard", "--session", "opencode:ses_x", "--execution", "0f1e2d3c4b5a69788796a5b4c3d2e1f0", "--ticket", "has space"},
		"reason_flag":    {"release-guard", "--session", "opencode:ses_x", "--execution", "0f1e2d3c4b5a69788796a5b4c3d2e1f0", "--ticket", "OPS-1", "--reason", "free text"},
		"extra_args":     {"release-guard", "--session", "opencode:ses_x", "--execution", "0f1e2d3c4b5a69788796a5b4c3d2e1f0", "--ticket", "OPS-1", "free", "text"},
	} {
		t.Run(name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if code := runAdmin(args, env, &out, &errOut); code != 2 {
				t.Fatalf("exit %d, want 2 (stderr %q)", code, errOut.String())
			}
		})
	}
	var out, errOut bytes.Buffer
	if code := runAdmin([]string{"release-guard", "--session", "opencode:ses_x", "--execution", "0f1e2d3c4b5a69788796a5b4c3d2e1f0", "--ticket", "OPS-1"}, env, &out, &errOut); code != 1 {
		t.Fatalf("unreachable socket: exit %d", code)
	}
}

type statusReleaser struct {
	countingReleaser
	n int
}

func (s *statusReleaser) InFlight() int { return s.n }

// ADR-029 S3 P2-3: while the Claude adapter is enabled the admin status cannot
// count its executions, so the answer must be unknown (fail closed), not zero.
func TestAdminStatusIsUnknownWhenClaudeEnabled(t *testing.T) {
	for name, rel := range map[string]admin.ClaudeReleaser{"off": nil, "on": &claudeStub{}} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(adminDir(t), "admin.sock")
			srv, err := openAdmin(envOf(map[string]string{"CIRAK_ADMIN_SOCKET": path}), false, &statusReleaser{n: 2}, rel, nil, nil)
			if err != nil || srv == nil {
				t.Fatalf("openAdmin: srv=%v err=%v", srv, err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			n, callErr := admin.CallStatus(ctx, path)
			cancel()
			srv.Close()
			switch name {
			case "off":
				if callErr != nil || n != 2 {
					t.Fatalf("off: n=%d err=%v", n, callErr)
				}
			case "on":
				if callErr == nil {
					t.Fatalf("on: the status answered %d with Claude enabled; it must be unknown", n)
				}
			}
		})
	}
}

type claudeCounting struct {
	claudeStub
	n int
}

func (c *claudeCounting) InFlight() int { return c.n }

// R3-LIVE (#809 P2): with the Claude adapter enabled the admin status ADDS the adapter's own in-flight count to the OpenCode
// manager's, so `status` and the restart guard have a real number; an adapter that cannot report keeps the answer unknown
// (fail closed), never a misleading zero.
func TestAdminStatusCountsClaudeExecutionsWhenTheAdapterReports(t *testing.T) {
	path := filepath.Join(adminDir(t), "admin.sock")
	srv, err := openAdmin(envOf(map[string]string{"CIRAK_ADMIN_SOCKET": path}), false, &statusReleaser{n: 2}, &claudeCounting{n: 3}, nil, nil)
	if err != nil || srv == nil {
		t.Fatalf("openAdmin: srv=%v err=%v", srv, err)
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	n, callErr := admin.CallStatus(ctx, path)
	if callErr != nil || n != 5 {
		t.Fatalf("status = %d, %v; want 2 (OpenCode) + 3 (Claude) = 5", n, callErr)
	}
	// a Claude-only deployment (the OpenCode side reports nothing in flight)
	path2 := filepath.Join(adminDir(t), "admin2.sock")
	srv2, err := openAdmin(envOf(map[string]string{"CIRAK_ADMIN_SOCKET": path2}), false, &statusReleaser{n: 0}, &claudeCounting{n: 1}, nil, nil)
	if err != nil || srv2 == nil {
		t.Fatal(err)
	}
	defer srv2.Close()
	if n, err := admin.CallStatus(ctx, path2); err != nil || n != 1 {
		t.Fatalf("status = %d, %v; want 1", n, err)
	}
}

// R836-FIX-1 (#845 P2-1): through openAdmin, an adapter that reports the unresolved-with-child-gone list reaches the admin status
// (the mutant "sumStatus returns nil" must not survive); the production Harness satisfies the same interface (admin.go).
type claudeUnresolved struct {
	claudeCounting
	list []execution.UnresolvedRun
}

func (c *claudeUnresolved) UnresolvedExited() []execution.UnresolvedRun { return c.list }

func TestAdminStatusCarriesTheClaudeAdaptersUnresolvedList(t *testing.T) {
	path := filepath.Join(adminDir(t), "admin.sock")
	want := execution.UnresolvedRun{SessionID: "claudecode:ee47ece4-ff62-423e-9b27-67c9401e5c60", ExecutionID: "112bc40e64d7f9b9f28cd647847fb2e2"}
	srv, err := openAdmin(envOf(map[string]string{"CIRAK_ADMIN_SOCKET": path}), false, &statusReleaser{n: 0}, &claudeUnresolved{claudeCounting{n: 1}, []execution.UnresolvedRun{want}}, nil, nil)
	if err != nil || srv == nil {
		t.Fatalf("openAdmin: srv=%v err=%v", srv, err)
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, err := admin.CallStatusDetail(ctx, path)
	if err != nil || st.InFlight != 1 || len(st.Unresolved) != 1 || st.Unresolved[0] != want {
		t.Fatalf("status = %+v, %v; want the adapter's unresolved list", st, err)
	}
}

type statusReleaserRuns struct {
	statusReleaser
	runs []execution.InFlightRun
}

func (s *statusReleaserRuns) InFlightRuns() []execution.InFlightRun { return s.runs }

type claudeRuns struct {
	claudeCounting
	runs []execution.InFlightRun
}

func (c *claudeRuns) InFlightRuns() []execution.InFlightRun { return c.runs }

func TestAdminStatusCarriesBothInFlightRunListsBounded(t *testing.T) {
	path := filepath.Join(adminDir(t), "admin.sock")
	a := execution.InFlightRun{SessionID: "opencode:ses_a", ExecutionID: "112bc40e64d7f9b9f28cd647847fb2e2", Started: "2027-01-01T20:00:00Z", State: execution.InFlightNoAnswer}
	b := execution.InFlightRun{SessionID: "claudecode:ee47ece4-ff62-423e-9b27-67c9401e5c60", ExecutionID: "212bc40e64d7f9b9f28cd647847fb2e2", Started: "2027-01-01T20:01:00Z", State: execution.InFlightWorking}
	mg := &statusReleaserRuns{statusReleaser{n: 1}, []execution.InFlightRun{a}}
	cg := &claudeRuns{claudeCounting{n: 1}, []execution.InFlightRun{b}}
	srv, err := openAdmin(envOf(map[string]string{"CIRAK_ADMIN_SOCKET": path}), false, mg, cg, nil, nil)
	if err != nil || srv == nil {
		t.Fatalf("openAdmin: srv=%v err=%v", srv, err)
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, err := admin.CallStatusDetail(ctx, path)
	if err != nil || st.InFlight != 2 || len(st.InFlightRuns) != 2 {
		t.Fatalf("status = %+v, %v; want both in-flight run lists", st, err)
	}
	seen := map[string]bool{}
	for _, r := range st.InFlightRuns {
		seen[r.SessionID] = true
	}
	if !seen[a.SessionID] || !seen[b.SessionID] {
		t.Fatalf("in-flight runs = %+v, want both reporters", st.InFlightRuns)
	}

	path2 := filepath.Join(adminDir(t), "admin2.sock")
	many := make([]execution.InFlightRun, 12)
	for i := range many {
		many[i] = a
		many[i].ExecutionID = fmt.Sprintf("%032x", i+1)
	}
	mg2 := &statusReleaserRuns{statusReleaser{n: 12}, many}
	srv2, err := openAdmin(envOf(map[string]string{"CIRAK_ADMIN_SOCKET": path2}), false, mg2, nil, nil, nil)
	if err != nil || srv2 == nil {
		t.Fatalf("openAdmin: srv=%v err=%v", srv2, err)
	}
	defer srv2.Close()
	st2, err := admin.CallStatusDetail(ctx, path2)
	if err != nil || len(st2.InFlightRuns) != 10 {
		t.Fatalf("status len = %d, %v; want the server bound of 10", len(st2.InFlightRuns), err)
	}
}
