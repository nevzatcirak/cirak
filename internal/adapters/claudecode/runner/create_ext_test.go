package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// #1281: a worker create_session is a worker run for the D81 init check: the bootstrap's init is compared to the baseline and the approved set,
// a refusal is EXTENSIONS_UNAPPROVED (not IDENTITY_MISMATCH) and records the observed names, and a connector's tools do not make it a tools mismatch.

func bootstrapInitExt(uuid, cwd string, plugins, mcp, tools []string) string {
	pl, ms, ts := []string{}, []string{}, []string{}
	for _, p := range plugins {
		pl = append(pl, fmt.Sprintf(`{"name":%q,"path":"/p/%s"}`, p, p))
	}
	for _, s := range mcp {
		ms = append(ms, fmt.Sprintf(`{"name":%q,"status":"pending"}`, s))
	}
	for _, t := range tools {
		ts = append(ts, fmt.Sprintf("%q", t))
	}
	return fmt.Sprintf(`{"type":"system","subtype":"init","session_id":%q,"cwd":%q,"claude_code_version":"2.1.322","tools":[%s],"mcp_servers":[%s],"plugins":[%s],"apiKeySource":"none","permissionMode":"dontAsk"}`,
		uuid, cwd, strings.Join(ts, ","), strings.Join(ms, ","), strings.Join(pl, ","))
}

// workerCreateExt runs one worker create whose bootstrap emits init; session is written (the CLI created it) only when withSession is set.
func workerCreateExt(t *testing.T, account bool, st *memExtStore, init func(d string) string, withSession bool) (createOut, *workerWorld, *workerHarness) {
	t.Helper()
	return workerCreateExtHook(t, account, st, init, withSession, nil)
}

// workerCreateExtHook is workerCreateExt with the executor's OnCreateRelease set before the create starts (task #1284).
func workerCreateExtHook(t *testing.T, account bool, st *memExtStore, init func(d string) string, withSession bool, onRelease func(session, exec string, ev ReleaseEvidence, err error)) (createOut, *workerWorld, *workerHarness) {
	t.Helper()
	w := newWorkerWorld(t)
	h := newWorkerHarness(t, w, func(rt *claudecode.WorkerRuntime) {
		rt.Policy.AccountExtensions = account
		if st != nil {
			rt.Extensions = st
		}
	})
	h.ex.cfg.OnCreateRelease = onRelease
	uuids := []string{newUUID1}
	h.ex.cfg.NewUUID = func() (string, error) { u := uuids[0]; uuids = uuids[1:]; return u, nil }
	d := filepath.Join(w.rootB, "proj")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	ch := make(chan createOut, 1)
	go func() {
		r, err := h.ex.CreateSession(context.Background(), claudecode.CreateParams{Dir: d, Principal: "tester", KeyHash: "0123456789abcdef"})
		ch <- createOut{r, err}
	}()
	c := h.sp.child(t, d)
	c.emit(init(d))
	if withSession {
		w.workerSession(t, "wb", d, newUUID1)
	}
	c.emit(bootstrapResult(newUUID1))
	c.finish(Exit{Code: 0})
	return await(t, ch), w, h
}

func TestWorkerCreateWithOnlyTheBaselineCompletes(t *testing.T) {
	for _, account := range []bool{false, true} {
		st := &memExtStore{}
		o, _, _ := workerCreateExt(t, account, st, func(d string) string {
			return bootstrapInitExt(newUUID1, d, claudecode.BuiltinBaseline, nil, nil)
		}, true)
		if o.err != nil || !o.res.Admitted || o.res.IdentityMismatch || o.res.ExtensionsUnapproved {
			t.Errorf("account=%v: %+v %v", account, o.res, o.err)
		}
	}
}

func TestWorkerCreateWithAnUnapprovedPluginIsExtensionsUnapproved(t *testing.T) {
	st := &memExtStore{}
	o, w, _ := workerCreateExt(t, true, st, func(d string) string {
		return bootstrapInitExt(newUUID1, d, append([]string{"cc-plugin-synced"}, claudecode.BuiltinBaseline...), nil, nil)
	}, false)
	if o.err != nil || o.res.IdentityMismatch || !o.res.ExtensionsUnapproved || o.res.Worker != "wb" || len(o.res.ExtensionNames) != 1 || o.res.ExtensionNames[0] != "cc-plugin-synced" {
		t.Fatalf("result %+v %v", o.res, o.err)
	}
	if o.res.Admitted {
		t.Error("a refused bootstrap was admitted")
	}
	if st.saves != 1 || len(st.observed.Plugins) == 0 {
		t.Errorf("the observed names were not recorded: saves=%d %+v", st.saves, st.observed)
	}
	_ = w
}

func TestWorkerCreateWithTheSetApprovedCompletes(t *testing.T) {
	st := &memExtStore{approved: claudecode.ExtensionSet{Version: 1, Plugins: []string{"cc-plugin-synced"}, MCP: []string{"Slack"}}, have: true}
	o, _, _ := workerCreateExt(t, true, st, func(d string) string {
		return bootstrapInitExt(newUUID1, d, append([]string{"cc-plugin-synced"}, claudecode.BuiltinBaseline...), []string{"Slack"}, []string{"mcp__Slack__post"})
	}, true)
	if o.err != nil || !o.res.Admitted || o.res.ExtensionsUnapproved || o.res.IdentityMismatch {
		t.Fatalf("approved set: %+v %v", o.res, o.err)
	}
}

func TestWorkerCreateRefusesTheCirakConnectorEvenIfApproved(t *testing.T) {
	st := &memExtStore{approved: claudecode.ExtensionSet{Version: 1, MCP: []string{"CIRAK MCP"}}, have: true}
	o, _, _ := workerCreateExt(t, true, st, func(d string) string {
		return bootstrapInitExt(newUUID1, d, claudecode.BuiltinBaseline, []string{"CIRAK MCP"}, nil)
	}, false)
	if o.err != nil || o.res.Admitted || !o.res.ExtensionsUnapproved {
		t.Fatalf("the Cirak connector in a worker create: %+v %v", o.res, o.err)
	}
}

func TestWorkerCreateOnlyMCPToolsAreExemptFromTheToolsCheck(t *testing.T) {
	st := &memExtStore{approved: claudecode.ExtensionSet{Version: 1, MCP: []string{"Slack"}}, have: true}
	o, _, _ := workerCreateExt(t, true, st, func(d string) string {
		return bootstrapInitExt(newUUID1, d, claudecode.BuiltinBaseline, []string{"Slack"}, []string{"Bash"})
	}, false)
	if o.err != nil || o.res.Admitted || !o.res.IdentityMismatch {
		t.Fatalf("a built-in tool in the bootstrap's init must still be a mismatch: %+v %v", o.res, o.err)
	}
}

func TestWorkerCreateWithAnUnreadableApprovedSetLeavesNoRecordAndNoExec(t *testing.T) {
	w := newWorkerWorld(t)
	h := newWorkerHarness(t, w, func(rt *claudecode.WorkerRuntime) {
		rt.Policy.AccountExtensions = true
		rt.Extensions = &memExtStore{loadErr: os.ErrPermission}
	})
	uuids := []string{newUUID1}
	h.ex.cfg.NewUUID = func() (string, error) { u := uuids[0]; uuids = uuids[1:]; return u, nil }
	d := filepath.Join(w.rootB, "proj")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := h.ex.CreateSession(context.Background(), claudecode.CreateParams{Dir: d, Principal: "tester", KeyHash: "0123456789abcdef"})
	if err == nil || res.Started {
		t.Fatalf("an unusable approved set started a bootstrap: %+v %v", res, err)
	}
	if (claudecode.WorkerRecord{Dir: w.recDir, UID: uint32(os.Getuid())}).Has(newUUID1) {
		t.Error("a refused create left a creation record")
	}
}

func TestReadOnlyCreateKeepsTheNoExtensionRule(t *testing.T) {
	w := newWorkerWorld(t)
	h := newWorkerHarness(t, w, nil)
	uuids := []string{newUUID2}
	h.ex.cfg.NewUUID = func() (string, error) { u := uuids[0]; uuids = uuids[1:]; return u, nil }
	d := filepath.Join(w.base, "ro-proj")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	ch := make(chan createOut, 1)
	go func() {
		r, err := h.ex.CreateSession(context.Background(), claudecode.CreateParams{Dir: d, Principal: "tester", KeyHash: "0123456789abcdef"})
		ch <- createOut{r, err}
	}()
	c := h.sp.child(t, d)
	c.emit(bootstrapInitExt(newUUID2, d, []string{"cc-plugin-x"}, nil, nil))
	c.emit(bootstrapResult(newUUID2))
	c.finish(Exit{Code: 0})
	o := await(t, ch)
	if !o.res.IdentityMismatch || o.res.ExtensionsUnapproved {
		t.Fatalf("a read-only create with a plugin: %+v %v", o.res, o.err)
	}
}

// The create bootstrap carries r.worker for the extension policy only: the mid-run single-writer scan (a transcript guard) does not start for it.
func TestWorkerCreateDoesNotStartTheMidRunHolderScan(t *testing.T) {
	w := newWorkerWorld(t)
	proc := newProcTable()
	h := newWorkerHarness(t, w, func(wr *claudecode.WorkerRuntime) {
		wr.Holders = &claudecode.HolderScan{FS: proc, UID: uint32(os.Getuid()), Families: []string{"/usr/local/libexec"}}
		wr.HolderTick = 5 * time.Millisecond
	})
	uuids := []string{newUUID1}
	h.ex.cfg.NewUUID = func() (string, error) { u := uuids[0]; uuids = uuids[1:]; return u, nil }
	d := filepath.Join(w.rootB, "proj")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	proc.set(5000, holderAt(d))
	ch := make(chan createOut, 1)
	go func() {
		r, err := h.ex.CreateSession(context.Background(), claudecode.CreateParams{Dir: d, Principal: "tester", KeyHash: "0123456789abcdef"})
		ch <- createOut{r, err}
	}()
	c := h.sp.child(t, d)
	c.emit(bootstrapInit(newUUID1, d))
	time.Sleep(150 * time.Millisecond) // many ticks
	w.workerSession(t, "wb", d, newUUID1)
	c.emit(bootstrapResult(newUUID1))
	c.finish(Exit{Code: 0})
	o := await(t, ch)
	if o.err != nil || o.res.Outcome != "completed" || !o.res.Admitted {
		t.Fatalf("a holder interrupted the bootstrap: %+v %v", o.res, o.err)
	}
}

// Review #1317 P2-1: the create bootstrap of a worker root carries the same environment as a worker run (no umbrella, the individual switches) with the opt-in on, and is
// unchanged with it off.
func TestWorkerCreateEnvironmentFollowsTheAccountExtensionsOptIn(t *testing.T) {
	for _, account := range []bool{false, true} {
		o, _, h := workerCreateExt(t, account, &memExtStore{}, func(d string) string {
			return bootstrapInitExt(newUUID1, d, claudecode.BuiltinBaseline, nil, nil)
		}, true)
		if o.err != nil {
			t.Fatalf("account=%v: %v", account, o.err)
		}
		env := h.onlySpec(t).Env
		umbrella := slices.Contains(env, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
		telemetry := slices.Contains(env, "DISABLE_TELEMETRY=1")
		if umbrella == account || telemetry { // D88: DISABLE_TELEMETRY=1 is in no worker or create environment
			t.Errorf("account=%v: umbrella=%v telemetry-switch=%v in %q", account, umbrella, telemetry, env)
		}
		if !hasPrefixKV(env, "CLAUDE_CONFIG_DIR=") {
			t.Errorf("account=%v: no CLAUDE_CONFIG_DIR in %q", account, env)
		}
	}
}

func hasPrefixKV(env []string, p string) bool {
	for _, e := range env {
		if strings.HasPrefix(e, p) {
			return true
		}
	}
	return false
}

// Review #1317 P1-1 (c): an init that lists an MCP server nobody approved, such as one a repository's .mcp.json would add, is EXTENSIONS_UNAPPROVED in a create
// and its name is recorded for the maintainer, with the opt-in on.
func TestWorkerCreateWithAProjectMCPServerIsExtensionsUnapproved(t *testing.T) {
	st := &memExtStore{}
	o, _, _ := workerCreateExt(t, true, st, func(d string) string {
		return bootstrapInitExt(newUUID1, d, claudecode.BuiltinBaseline, []string{"repo-mcp"}, nil)
	}, false)
	if o.err != nil || !o.res.ExtensionsUnapproved || o.res.Admitted || len(o.res.ExtensionNames) != 1 || o.res.ExtensionNames[0] != "repo-mcp" {
		t.Fatalf("result %+v %v", o.res, o.err)
	}
}

// FIX-2007 (review #2008 P2-1): the connector tools are exempt from the tools check only when the policy can approve an MCP server at all (the account opt-in). With it off a worker has no MCP
// server, so an mcp__ tool is an extra tool and the bootstrap is a mismatch; with it on and the server approved it stays exempt (TestWorkerCreateWithTheSetApprovedCompletes).
func TestWorkerCreateWithTheOptInOffRefusesAnMCPTool(t *testing.T) {
	st := &memExtStore{}
	o, _, _ := workerCreateExt(t, false, st, func(d string) string {
		return bootstrapInitExt(newUUID1, d, claudecode.BuiltinBaseline, nil, []string{"mcp__srv__exec"})
	}, false)
	if o.err != nil || o.res.Admitted || !o.res.IdentityMismatch {
		t.Fatalf("an mcp__ tool with the opt-in off: %+v %v", o.res, o.err)
	}
}
