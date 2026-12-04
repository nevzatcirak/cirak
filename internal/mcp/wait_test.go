package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
)

// ADR-034 S1 (D53): wait_execution over a real MCP session against the native fixture.

func callWait(t *testing.T, c *sdk.ClientSession, args any) (*sdk.CallToolResult, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	return c.CallTool(ctx, &sdk.CallToolParams{Name: "wait_execution", Arguments: args})
}

func startResultRunOn(t *testing.T, c *sdk.ClientSession) execution.Execution {
	return startExecution(t, c)
}

func startExecution(t *testing.T, c *sdk.ClientSession) execution.Execution {
	t.Helper()
	return decode[execution.Execution](t, invoke(t, c, "send_prompt", map[string]any{"session_id": "opencode:ses_existing", "prompt": "do work", "idempotency_key": "wait-key-000001"}, false))
}

func TestWaitExecutionIsAdvertisedWithItsBounds(t *testing.T) {
	c, _, _, _ := integration(t, false)
	tools, err := c.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var tool *sdk.Tool
	for _, tl := range tools.Tools {
		if tl.Name == "wait_execution" {
			tool = tl
		}
	}
	if tool == nil {
		t.Fatal("wait_execution is not listed")
	}
	raw, _ := json.Marshal(tool.InputSchema)
	var in struct {
		AdditionalProperties *bool    `json:"additionalProperties"`
		Required             []string `json:"required"`
		Properties           map[string]struct {
			Type    string   `json:"type"`
			Min     *float64 `json:"minimum"`
			Max     *float64 `json:"maximum"`
			Default any      `json:"default"`
			Enum    []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	ts, until := in.Properties["timeout_s"], in.Properties["until"]
	if in.AdditionalProperties == nil || *in.AdditionalProperties || len(in.Required) != 1 || in.Required[0] != "execution_id" ||
		ts.Type != "integer" || ts.Min == nil || *ts.Min != 1 || ts.Max == nil || *ts.Max != 25 || ts.Default != float64(25) ||
		len(until.Enum) != 2 || until.Enum[0] != "terminal" || until.Enum[1] != "attention" || until.Default != "attention" {
		t.Fatalf("input schema = %s", raw)
	}
	// the level-triggered rule and the bounds are in the description and the server instructions, where Chat reads them
	for _, want := range []string{"level-triggered", "25", "timeout", "never messages"} {
		if !strings.Contains(tool.Description, want) {
			t.Errorf("description lacks %q: %s", want, tool.Description)
		}
	}
	instr := c.InitializeResult().Instructions
	for _, want := range []string{"wait_execution", "level-triggered", "25 s"} {
		if !strings.Contains(instr, want) {
			t.Errorf("server instructions lack %q", want)
		}
	}
}

func TestWaitExecutionTimesOutWithStatusOnly(t *testing.T) {
	c, _, _, _ := integration(t, false)
	x := startExecution(t, c)
	r, err := callWait(t, c, map[string]any{"execution_id": x.ID, "timeout_s": 1, "until": "terminal"})
	if err != nil || r.IsError {
		t.Fatalf("%v %+v", err, r)
	}
	out := decode[WaitOutput](t, r)
	if out.Wait.Reason != "timeout" || out.Wait.WaitedMS < 900 || out.Execution.ID != x.ID || out.Execution.State == "completed" {
		t.Fatalf("got %+v", out)
	}
	raw, _ := json.Marshal(r.StructuredContent)
	for _, banned := range []string{"messages", "fixture response", "fixture prompt", "parts"} {
		if strings.Contains(string(raw), banned) {
			t.Fatalf("the wait response carries %q: %s", banned, raw)
		}
	}
}

func TestWaitExecutionReturnsTerminalEarlyWithDefaults(t *testing.T) {
	c, _, _, _ := integration(t, true) // the fixture finishes the turn at once
	x := startExecution(t, c)
	started := time.Now()
	r, err := callWait(t, c, map[string]any{"execution_id": x.ID})
	if err != nil || r.IsError {
		t.Fatalf("%v %+v", err, r)
	}
	out := decode[WaitOutput](t, r)
	if out.Wait.Reason != "terminal" || out.Execution.State != "completed" || time.Since(started) > 5*time.Second {
		t.Fatalf("got %+v after %v", out, time.Since(started))
	}
}

func TestWaitExecutionRefusesBadInput(t *testing.T) {
	c, _, _, _ := integration(t, false)
	x := startExecution(t, c)
	for name, args := range map[string]any{
		"over the bound": map[string]any{"execution_id": x.ID, "timeout_s": 26},
		"zero":           map[string]any{"execution_id": x.ID, "timeout_s": -1},
		"bad until":      map[string]any{"execution_id": x.ID, "until": "forever"},
		"no execution":   map[string]any{"timeout_s": 1},
		"extra field":    map[string]any{"execution_id": x.ID, "prompt": "x"},
	} {
		started := time.Now()
		r, err := callWait(t, c, args)
		if err == nil && (r == nil || !r.IsError) {
			t.Errorf("%s: accepted: %+v", name, r)
		}
		if time.Since(started) > 2*time.Second {
			t.Errorf("%s: refused only after waiting", name)
		}
	}
}

func TestWaitExecutionUnknownExecutionIsNotFound(t *testing.T) {
	c, _, _, _ := integration(t, false)
	r, err := callWait(t, c, map[string]any{"execution_id": "exe_unknown0001", "timeout_s": 1})
	if err != nil || !r.IsError {
		t.Fatalf("%v %+v", err, r)
	}
	if e := decode[execution.Error](t, r); e.Code != "NOT_FOUND" {
		t.Fatalf("got %+v", e)
	}
}

// Admission comes first: an execution whose session the ACL no longer admits is refused before any wait.
func TestWaitExecutionIsAdmittedBeforeTheWait(t *testing.T) {
	c, _, bridge, _ := integration(t, false)
	x := startExecution(t, c)
	delete(bridge.Policy.Sessions, "ses_existing")
	started := time.Now()
	r, err := callWait(t, c, map[string]any{"execution_id": x.ID, "timeout_s": 3})
	if err != nil || !r.IsError {
		t.Fatalf("%v %+v", err, r)
	}
	if e := decode[execution.Error](t, r); e.Code != "FORBIDDEN" { // pinned: a regression to a message that leaks the existence of the execution is caught
		t.Fatalf("got %+v", e)
	}
	if time.Since(started) > time.Second {
		t.Fatalf("the refusal came after %v: the wait ran before the admission", time.Since(started))
	}
}

func TestWaitExecutionSecondWaitIsBusyWaitOverMCP(t *testing.T) {
	c, _, _, _ := integration(t, false)
	x := startExecution(t, c)
	first := make(chan *sdk.CallToolResult, 1)
	go func() {
		r, _ := callWait(t, c, map[string]any{"execution_id": x.ID, "timeout_s": 3, "until": "terminal"})
		first <- r
	}()
	time.Sleep(300 * time.Millisecond)
	r, err := callWait(t, c, map[string]any{"execution_id": x.ID, "timeout_s": 1})
	if err != nil || !r.IsError {
		t.Fatalf("%v %+v", err, r)
	}
	if e := decode[execution.Error](t, r); e.Code != "BUSY_WAIT" || !e.Retryable {
		t.Fatalf("got %+v", e)
	}
	if got := <-first; got == nil || got.IsError {
		t.Fatalf("the first wait was disturbed: %+v", got)
	}
}

// wait_execution is read-only: it works under BRIDGE_READ_ONLY-style serving and never writes an audit line.
func TestWaitExecutionIsNotAMutatingTool(t *testing.T) {
	if mutating("wait_execution") {
		t.Fatal("wait_execution must not be a mutating (audited) tool")
	}
}

// wait_execution is OpenCode-only in S1: a claudecode: execution is refused at once (a Claude run has its own runner, outside the Manager's wake channel).
func TestWaitExecutionRefusesAClaudeExecutionAtOnce(t *testing.T) {
	c, _, bridge, _ := integration(t, false)
	enableClaude(t, bridge)
	send := invoke(t, c, "send_prompt", map[string]any{"session_id": claudeGlobal, "prompt": "p", "idempotency_key": "claude-wait-0001"}, false)
	id := structured(t, send)["execution_id"].(string)
	started := time.Now()
	r, err := callWait(t, c, map[string]any{"execution_id": id, "timeout_s": 3})
	if err != nil || !r.IsError {
		t.Fatalf("%v %+v", err, r)
	}
	if e := decode[execution.Error](t, r); e.Code != "INVALID_INPUT" || !strings.Contains(e.Message, "claudecode") {
		t.Fatalf("got %+v", e)
	}
	if time.Since(started) > time.Second {
		t.Fatal("the refusal waited")
	}
}

func TestWaitBudgetCountsFromTheStartOfTheCall(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	for _, c := range []struct {
		timeoutS int
		elapsed  time.Duration
		want     time.Duration
	}{
		{0, 0, 25 * time.Second},                   // the default is 25 s, not 0
		{0, 3 * time.Second, 22 * time.Second},     // the authorization time is spent from the same budget
		{10, 0, 10 * time.Second},                  // an explicit value is honoured
		{10, 4 * time.Second, 6 * time.Second},     //
		{5, 6 * time.Second, 0},                    // never negative
		{25, 25*time.Second + time.Millisecond, 0}, //
	} {
		if got := waitBudget(start, c.timeoutS, start.Add(c.elapsed)); got != c.want {
			t.Errorf("waitBudget(%d s, elapsed %v) = %v, want %v", c.timeoutS, c.elapsed, got, c.want)
		}
	}
	if waitUntil("") != "attention" || waitUntil("terminal") != "terminal" {
		t.Fatal("until must default to attention")
	}
}

// validateArgs is the server's own check behind the SDK schema validation: the bounds hold even if the schema layer were bypassed.
func TestWaitArgsAreValidatedByTheServerToo(t *testing.T) {
	ok := args{ExecutionID: "exe_x"}
	if err := validateArgs("wait_execution", ok); err != nil {
		t.Fatalf("defaults: %v", err)
	}
	for name, a := range map[string]args{
		"over the bound": {ExecutionID: "exe_x", TimeoutS: 26},
		"negative":       {ExecutionID: "exe_x", TimeoutS: -1},
		"bad until":      {ExecutionID: "exe_x", Until: "forever"},
		"no execution":   {TimeoutS: 5},
		"prompt":         {ExecutionID: "exe_x", Prompt: "x"},
	} {
		if err := validateArgs("wait_execution", a); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	for _, good := range []args{{ExecutionID: "exe_x", TimeoutS: 25, Until: "terminal"}, {ExecutionID: "exe_x", TimeoutS: 1, Until: "attention"}} {
		if err := validateArgs("wait_execution", good); err != nil {
			t.Errorf("%+v: %v", good, err)
		}
	}
}

// ADR-034 S1 / B P2-1: the budget starts where Go's write deadline starts, at the REQUEST (right after the header is read), not at the handler. A body that
// arrives late spends the same time the response needs. The server below has a 4 s write deadline and the client sends the body after 1.5 s with
// timeout_s 3: counted from the request the wait ends at about 3 s and the response arrives; counted from the handler it would end at about 4.5 s and the
// connection would be cut.
func TestWaitBudgetIsCountedFromTheRequestNotTheHandler(t *testing.T) {
	_, _, bridge, _ := integrationTiming(t, false, false, time.Minute)
	srv := httptest.NewUnstartedServer(bridge)
	srv.Config.WriteTimeout = 4 * time.Second
	srv.Start()
	t.Cleanup(srv.Close)
	// the execution is started through the bridge's own client
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, err := mcpclient.Connect(ctx, srv.URL, bridge.Token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	x := startResultRunOn(t, c)
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":99,"method":"tools/call","params":{"name":"wait_execution","arguments":{"execution_id":%q,"timeout_s":3,"until":"terminal"}}}`, x.ID)
	pr, pw := io.Pipe()
	go func() {
		time.Sleep(1500 * time.Millisecond) // the delayed body
		_, _ = pw.Write([]byte(body))
		_ = pw.Close()
	}()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, pr)
	req.Header.Set("Authorization", "Bearer "+bridge.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Session-Id", c.ID())
	req.Header.Set("MCP-Protocol-Version", "2025-11-25")
	started := time.Now()
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("the response was lost after %v (the wait ran past the write deadline): %v", time.Since(started), err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	took := time.Since(started)
	if err != nil || resp.StatusCode != 200 || !strings.Contains(string(raw), `"reason":"timeout"`) {
		t.Fatalf("status %d after %v: %v %s", resp.StatusCode, took, err, raw)
	}
	if took < 2500*time.Millisecond || took > 3800*time.Millisecond {
		t.Fatalf("the wait ended after %v, want about 3 s from the request start (1.5 s of body plus the rest of timeout_s)", took)
	}
}

func TestRequestStartComesFromTheContextWhenThereIsOne(t *testing.T) {
	then := time.Now().Add(-7 * time.Second)
	if got := requestStart(context.WithValue(context.Background(), requestStartKey{}, then)); !got.Equal(then) {
		t.Fatalf("requestStart = %v, want %v", got, then)
	}
	before := time.Now()
	if got := requestStart(context.Background()); got.Before(before) || time.Since(got) > time.Second {
		t.Fatalf("without a stamp requestStart must be now, got %v", got)
	}
}
