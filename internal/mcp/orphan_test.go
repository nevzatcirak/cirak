package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
)

// OC-ORPHAN (#3212), through the tool: a session whose last assistant message never ended is refused in words that name settle_orphan; the flag gives it up, and the audit line says so (the flag, and
// the native id of the message that was given up, never a prompt or a path). A Claude Code session refuses the flag.
func TestSendPromptNamesTheOrphanAndSettleOrphanGivesItUpWithAnAuditLine(t *testing.T) {
	buf := captureLog(t)
	client, f, bridge, _ := integration(t, true)
	bridge.Runs.SetOrphanLookGap(20 * time.Millisecond)
	f.mu.Lock()
	orphan := opencode.Message{}
	orphan.Info.ID, orphan.Info.Role, orphan.Info.SessionID, orphan.Info.ParentID = "msg_orphan001", "assistant", "ses_existing", "msg_seed"
	orphan.Info.Time.Created = time.Now().Add(-20 * time.Minute).UnixMilli()
	f.messages = append(f.messages, orphan)
	f.mu.Unlock()
	ctx := context.Background()
	seen := 0

	r := invoke(t, client, "send_prompt", PromptInput{SessionID: "opencode:ses_existing", Prompt: "go on", IdempotencyKey: "orphan-mcp-key-01"}, true)
	var refusal execution.Error
	raw, _ := json.Marshal(r.StructuredContent)
	_ = json.Unmarshal(raw, &refusal)
	if refusal.Code != "SESSION_BUSY" || !strings.Contains(refusal.Message, "settle_orphan") || !strings.Contains(refusal.Message, "no proof") {
		t.Fatalf("the refusal does not name the step: %+v", refusal)
	}
	line := lastAudit(t, buf, &seen)
	if _, has := line["settle_orphan"]; has || line["accepted"] != false {
		t.Errorf("a refusal line: %v", line)
	}

	x, e := mcpclient.Call[execution.Execution](ctx, client, "send_prompt", PromptInput{SessionID: "opencode:ses_existing", Prompt: "go on", IdempotencyKey: "orphan-mcp-key-02", SettleOrphan: true})
	if e != nil || x.ID == "" {
		t.Fatalf("settle_orphan: %+v %v", x, e)
	}
	line = lastAudit(t, buf, &seen)
	if line["settle_orphan"] != true || line["orphan_message"] != "msg_orphan001" || line["accepted"] != true {
		t.Errorf("the audit line of the settled orphan: %v", line)
	}
	assertNoSecrets(t, buf, "go on")
}

func TestSettleOrphanIsRefusedForAClaudeCodeSession(t *testing.T) {
	s := &Server{}
	_, err := s.claudeSessionCall(context.Background(), "send_prompt", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", args{SettleOrphan: true, Prompt: "x", IdempotencyKey: "orphan-claude-01"}, nil)
	if err == nil || !strings.Contains(err.Error(), "opencode: sessions only") {
		t.Fatalf("%v", err)
	}
}
