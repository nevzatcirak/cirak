package mcp

import (
	"context"
	"strings"
	"testing"
)

// MSG-1 (task #2423, ADR-043): the two tools, the get_session field and the audit, through the real server and a fake Claude harness.

const messageCanary = "CANARY please summarize the failing test"

func TestTheMessageToolsAreRegisteredOnlyWhenTheEngineIsThere(t *testing.T) {
	client, _, _, _ := integration(t, true)
	tools, err := client.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		if tl.Name == "send_message" || tl.Name == "resolve_message" {
			t.Errorf("%s is registered without an engine", tl.Name)
		}
	}
	integrationHook = func(b *Server) { b.NewMessages(t.TempDir(), 0) }
	defer func() { integrationHook = nil }()
	client2, _, _, _ := integration(t, true)
	tools, err = client2.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, tl := range tools.Tools {
		if tl.Name == "send_message" || tl.Name == "resolve_message" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("registered %d of the two tools", n)
	}
}

func TestAMessageWaitsForABusyClaudeSessionAndGoesOutWhenItCompletes(t *testing.T) {
	logs := captureLog(t)
	integrationHook = func(b *Server) { b.NewMessages(t.TempDir(), 0) }
	defer func() { integrationHook = nil }()
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	run := structured(t, invoke(t, client, "send_prompt", map[string]any{"session_id": claudeGlobal, "prompt": "first", "idempotency_key": "msg-test-run-1"}, false))
	runID := run["execution_id"].(string)
	// a second prompt is refused as before, and a message waits
	if txt := toolText(invoke(t, client, "send_prompt", map[string]any{"session_id": claudeGlobal, "prompt": "again", "idempotency_key": "msg-test-run-2"}, true)); !strings.Contains(txt, "SESSION_BUSY") {
		t.Fatalf("send_prompt on a busy session: %q", txt)
	}
	m := structured(t, invoke(t, client, "send_message", map[string]any{"session_id": claudeGlobal, "prompt": messageCanary, "idempotency_key": "msg-test-msg-1"}, false))
	if m["state"] != "waiting" || m["waiting_behind"] != runID || m["execution_id"] != nil || !strings.Contains(m["note"].(string), "has not been told yet") {
		t.Fatalf("send_message = %v", m)
	}
	gs := structured(t, invoke(t, client, "get_session", map[string]any{"session_id": claudeGlobal}, false))
	wm, _ := gs["waiting_message"].(map[string]any)
	if wm == nil || wm["message_id"] != m["message_id"] || wm["state"] != "waiting" || wm["bytes"] != float64(len(messageCanary)) {
		t.Fatalf("get_session.waiting_message = %v", gs["waiting_message"])
	}
	if strings.Contains(toolText(invoke(t, client, "get_session", map[string]any{"session_id": claudeGlobal}, false)), "CANARY") {
		t.Error("the text of the message is in get_session")
	}
	bridge.Messages.Tick(context.Background())
	if len(f.sends) != 1 {
		t.Fatalf("a message went out while the execution runs: %v", f.sends)
	}
	f.endExec(runID, "completed")
	bridge.Messages.Tick(context.Background())
	if len(f.sends) != 2 || !strings.HasSuffix(f.sends[1], "|"+messageCanary) {
		t.Fatalf("after the execution completed: %v", f.sends)
	}
	if gs := structured(t, invoke(t, client, "get_session", map[string]any{"session_id": claudeGlobal}, false)); gs["waiting_message"] != nil {
		t.Errorf("a message that was sent still shows: %v", gs["waiting_message"])
	}
	again := structured(t, invoke(t, client, "send_message", map[string]any{"session_id": claudeGlobal, "prompt": messageCanary, "idempotency_key": "msg-test-msg-1"}, false))
	if again["state"] != "sent" || again["execution_id"] == nil || again["replay"] != true {
		t.Errorf("the same key after the send: %v", again)
	}
	if out := logs.String(); !strings.Contains(out, "workspace_message") || strings.Contains(out, "CANARY") {
		t.Errorf("the audit: has the line %v, has the text %v", strings.Contains(out, "workspace_message"), strings.Contains(out, "CANARY"))
	}
}

func TestAnInterruptedExecutionHoldsTheMessageUntilItIsSentOrTakenBack(t *testing.T) {
	integrationHook = func(b *Server) { b.NewMessages(t.TempDir(), 0) }
	defer func() { integrationHook = nil }()
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	run := structured(t, invoke(t, client, "send_prompt", map[string]any{"session_id": claudeGlobal, "prompt": "first", "idempotency_key": "msg-test-run-1"}, false))
	runID := run["execution_id"].(string)
	m := structured(t, invoke(t, client, "send_message", map[string]any{"session_id": claudeGlobal, "prompt": messageCanary, "idempotency_key": "msg-test-msg-1"}, false))
	id := m["message_id"].(string)
	f.endExec(runID, "interrupted")
	for i := 0; i < 3; i++ {
		bridge.Messages.Tick(context.Background())
	}
	if len(f.sends) != 1 {
		t.Fatalf("a held message went out by itself: %v", f.sends)
	}
	gs := structured(t, invoke(t, client, "get_session", map[string]any{"session_id": claudeGlobal}, false))
	if wm, _ := gs["waiting_message"].(map[string]any); wm == nil || wm["state"] != "held" || wm["held_why"] != "interrupted" {
		t.Fatalf("waiting_message = %v", gs["waiting_message"])
	}
	// a second message while one is held is refused, with the author named
	if txt := toolText(invoke(t, client, "send_message", map[string]any{"session_id": claudeGlobal, "prompt": "other", "idempotency_key": "msg-test-msg-2"}, true)); !strings.Contains(txt, "message_waiting_exists") || !strings.Contains(txt, "local") {
		t.Errorf("a second message while one is held: %q", txt)
	}
	if note := gs["waiting_message"]; note == nil {
		t.Fatal("no waiting_message")
	}
	if held := structured(t, invoke(t, client, "send_message", map[string]any{"session_id": claudeGlobal, "prompt": messageCanary, "idempotency_key": "msg-test-msg-1"}, false)); !strings.Contains(held["note"].(string), "may already have been sent") || held["state"] != "held" {
		t.Errorf("the held note: %v", held)
	}
	sent := structured(t, invoke(t, client, "resolve_message", map[string]any{"session_id": claudeGlobal, "message_id": id, "action": "send_now"}, false))
	if sent["state"] != "sent" || len(f.sends) != 2 {
		t.Fatalf("send_now = %v sends %v", sent, f.sends)
	}
	// take back
	f.endExec(sent["execution_id"].(string), "completed")
	run2 := structured(t, invoke(t, client, "send_prompt", map[string]any{"session_id": claudeGlobal, "prompt": "third", "idempotency_key": "msg-test-run-3"}, false))
	_ = run2
	m2 := structured(t, invoke(t, client, "send_message", map[string]any{"session_id": claudeGlobal, "prompt": "to be taken back", "idempotency_key": "msg-test-msg-3"}, false))
	tb := structured(t, invoke(t, client, "resolve_message", map[string]any{"session_id": claudeGlobal, "message_id": m2["message_id"], "action": "take_back"}, false))
	if tb["state"] != "taken_back" {
		t.Fatalf("take_back = %v", tb)
	}
	if txt := toolText(invoke(t, client, "resolve_message", map[string]any{"session_id": claudeGlobal, "message_id": m2["message_id"], "action": "send_now"}, true)); !strings.Contains(txt, "message_taken_back") {
		t.Errorf("send_now of a taken back message: %q", txt)
	}
}

func TestTheMessageToolsRefuseWhatIsNotTheirs(t *testing.T) {
	integrationHook = func(b *Server) { b.NewMessages(t.TempDir(), 0) }
	defer func() { integrationHook = nil }()
	client, _, bridge, _ := integration(t, true)
	enableClaude(t, bridge)
	good := map[string]any{"session_id": claudeGlobal, "prompt": "text", "idempotency_key": "msg-test-msg-1"}
	f := bridge.Claude.(*fakeClaude)
	for name, bad := range map[string]map[string]any{
		"another session":     {"session_id": claudeOther, "prompt": "text", "idempotency_key": "msg-test-msg-1"},
		"no key":              {"session_id": claudeGlobal, "prompt": "text"},
		"when now":            {"session_id": claudeGlobal, "prompt": "text", "idempotency_key": "msg-test-msg-1", "when": "now"},
		"an extra property":   {"session_id": claudeGlobal, "prompt": "text", "idempotency_key": "msg-test-msg-1", "model": "x"},
		"a control character": {"session_id": claudeGlobal, "prompt": "a\x00b", "idempotency_key": "msg-test-msg-1"},
	} {
		if r := invoke(t, client, "send_message", bad, true); r == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	for name, bad := range map[string]map[string]any{
		"a bad message id": {"session_id": claudeGlobal, "message_id": "msg_zz", "action": "take_back"},
		"a bad action":     {"session_id": claudeGlobal, "message_id": "msg_0123456789abcdef", "action": "delete"},
		"an unknown id":    {"session_id": claudeGlobal, "message_id": "msg_0123456789abcdef", "action": "take_back"},
	} {
		if r := invoke(t, client, "resolve_message", bad, true); r == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	_ = good
	// a session the caller may not use is refused by the session's own admission, before the engine is asked anything (the harness was not even reached)
	txt := toolText(invoke(t, client, "send_message", map[string]any{"session_id": claudeOther, "prompt": "text", "idempotency_key": "msg-test-msg-9"}, true))
	if f.sendCalls != 0 || !strings.Contains(txt, "NOT_FOUND") && !strings.Contains(txt, "FORBIDDEN") {
		t.Errorf("another session: harness calls %d, answer %q", f.sendCalls, txt)
	}
	// the argument check itself (the engine would refuse an unknown action too, but the tool says so first)
	for _, a := range []args{{SessionID: claudeGlobal, MessageID: "msg_0123456789abcdef", Action: "delete"}, {SessionID: claudeGlobal, MessageID: "x", Action: "take_back"}, {SessionID: claudeGlobal, Action: "take_back"}} {
		if err := validateArgs("resolve_message", a); err == nil {
			t.Errorf("resolve_message accepted %+v", a)
		}
	}
	if err := validateArgs("resolve_message", args{SessionID: claudeGlobal, MessageID: "msg_0123456789abcdef", Action: "take_back"}); err != nil {
		t.Errorf("a good resolve_message: %v", err)
	}
}

// After a restart the Bridge does not know the execution a message waited behind: it holds the message and sends nothing (ADR-043 section 3(b), DQ-MSG-3).
func TestAnExecutionTheBridgeDoesNotKnowAnyMoreHoldsTheMessage(t *testing.T) {
	integrationHook = func(b *Server) { b.NewMessages(t.TempDir(), 0) }
	defer func() { integrationHook = nil }()
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	run := structured(t, invoke(t, client, "send_prompt", map[string]any{"session_id": claudeGlobal, "prompt": "first", "idempotency_key": "msg-test-run-1"}, false))
	invoke(t, client, "send_message", map[string]any{"session_id": claudeGlobal, "prompt": messageCanary, "idempotency_key": "msg-test-msg-1"}, false)
	f.mu.Lock()
	delete(f.execs, run["execution_id"].(string)) // the restarted Bridge knows nothing of it
	f.state = "idle"
	f.mu.Unlock()
	for i := 0; i < 3; i++ {
		bridge.Messages.Tick(context.Background())
	}
	if len(f.sends) != 1 {
		t.Fatalf("a message went out over an execution nobody knows: %v", f.sends)
	}
	gs := structured(t, invoke(t, client, "get_session", map[string]any{"session_id": claudeGlobal}, false))
	if wm, _ := gs["waiting_message"].(map[string]any); wm == nil || wm["state"] != "held" || wm["held_why"] != "unresolved" {
		t.Errorf("waiting_message = %v", gs["waiting_message"])
	}
}

func TestAReadOnlyBridgeRefusesBothTools(t *testing.T) {
	integrationHook = func(b *Server) { b.NewMessages(t.TempDir(), 0); b.ReadOnly = true }
	defer func() { integrationHook = nil }()
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	if txt := toolText(invoke(t, client, "send_message", map[string]any{"session_id": claudeGlobal, "prompt": "text", "idempotency_key": "msg-test-msg-1"}, true)); !strings.Contains(txt, "FORBIDDEN") {
		t.Errorf("send_message on a read-only Bridge: %q", txt)
	}
	if txt := toolText(invoke(t, client, "resolve_message", map[string]any{"session_id": claudeGlobal, "message_id": "msg_0123456789abcdef", "action": "take_back"}, true)); !strings.Contains(txt, "FORBIDDEN") {
		t.Errorf("resolve_message on a read-only Bridge: %q", txt)
	}
	if len(f.sends) != 0 {
		t.Errorf("sends %v", f.sends)
	}
}

func TestARefusedMessageNeverPutsItsTextInTheAudit(t *testing.T) {
	logs := captureLog(t)
	integrationHook = func(b *Server) { b.NewMessages(t.TempDir(), 0) }
	defer func() { integrationHook = nil }()
	client, _, bridge, _ := integration(t, true)
	enableClaude(t, bridge)
	invoke(t, client, "send_message", map[string]any{"session_id": claudeOther, "prompt": messageCanary, "idempotency_key": "msg-test-msg-1"}, true)
	out := logs.String()
	if !strings.Contains(out, "workspace_message") || strings.Contains(out, "CANARY") {
		t.Errorf("the refusal's audit: has the line %v, has the text %v", strings.Contains(out, "workspace_message"), strings.Contains(out, "CANARY"))
	}
}
