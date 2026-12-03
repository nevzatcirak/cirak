package dashboard

import (
	"encoding/json"
	"strings"
	"testing"
)

// ADR-031 slice S4: every text of a message item passes the redactor BEFORE its cap, so a pattern cannot be split by the
// cut; the title of a tool part (often the command line) is redacted and a bash title is collapsed by default.

// Planted values, one per default pattern. They are decoys that match the shipped patterns; none is a real credential.
const (
	plantedAnt    = "sk-ant-api03-PLANTEDMESSAGESECRETx1"
	plantedGhp    = "ghp_PLANTEDTOOLCOMMANDSECRETabcdefghijklm0123"
	plantedAKIA   = "AKIAPLANTEDOUTPUT001"
	plantedBearer = "Authorization: Bearer PLANTEDBEARERVALUE123456"
)

func mustNotContain(t *testing.T, what, body string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(body, s) {
			t.Errorf("%s still contains the planted value %q", what, s)
		}
	}
}

func TestMessageItemRedactsEveryTextBeforeItIsKept(t *testing.T) {
	parts := []PartLine{
		{ID: "prt_1", Type: "text", Text: "my key is " + plantedAnt + " ok"},
		{ID: "prt_2", Type: "tool", Tool: "bash", Status: "completed", Title: "curl -H '" + plantedBearer + "' https://x && echo " + plantedGhp},
		{ID: "prt_3", Type: "tool", Tool: "read", Status: "completed", Title: "read " + plantedAKIA},
	}
	diffs := []DiffLine{{File: "config/" + plantedAnt + ".env", Additions: 1}}
	m := NewMessageItem(nil, "user", parts, "changes", diffs)
	b, _ := json.Marshal(m)
	mustNotContain(t, "the message item", string(b), plantedAnt, plantedGhp, plantedAKIA, "PLANTEDBEARERVALUE123456")
	if m.Redactions != 5 {
		t.Errorf("item redactions = %d, want 5 (text, bearer, ghp, AKIA, file)", m.Redactions)
	}
	if got := []int{m.Parts[0].Redactions, m.Parts[1].Redactions, m.Parts[2].Redactions}; got[0] != 1 || got[1] != 2 || got[2] != 1 {
		t.Errorf("per-part redactions = %v, want [1 2 1]", got)
	}
	if !strings.Contains(m.Parts[0].Text, "[redacted]") || !strings.Contains(m.Parts[0].Text, "my key is") {
		t.Errorf("the surrounding text was lost: %q", m.Parts[0].Text)
	}
}

// the redactor of the request (the default list plus the operator's patterns) is the one applied.
func TestMessageItemUsesTheGivenRedactor(t *testing.T) {
	red, err := NewRedactor([]string{`corp-[0-9a-f]{16}`})
	if err != nil {
		t.Fatal(err)
	}
	m := NewMessageItem(red, "assistant", []PartLine{{ID: "p", Type: "text", Text: "token corp-0123456789abcdef and " + plantedAnt, Title: "corp-fedcba9876543210"}}, "", nil)
	b, _ := json.Marshal(m)
	mustNotContain(t, "the item", string(b), "corp-0123456789abcdef", "corp-fedcba9876543210", plantedAnt)
	// a nil redactor is the default list, never "no redaction"
	m = NewMessageItem(nil, "assistant", []PartLine{{ID: "p", Type: "text", Text: plantedAnt}}, "", nil)
	if strings.Contains(m.Parts[0].Text, "sk-ant-") {
		t.Fatalf("a nil redactor skipped the default list: %q", m.Parts[0].Text)
	}
}

// redact-then-truncate: a secret that straddles the 8 KiB cut is replaced as a whole BEFORE the cut; truncating first would
// keep the first half of the value.
func TestRedactionHappensBeforeTheTruncation(t *testing.T) {
	secret := "sk-ant-" + strings.Repeat("Q", 40)
	for _, offset := range []int{TimelineTextBytes - 3, TimelineTextBytes - 7, TimelineTextBytes - 12, TimelineTextBytes - 30} {
		text := strings.Repeat("a", offset) + secret + " " + strings.Repeat("b", 100)
		m := NewMessageItem(nil, "assistant", []PartLine{{ID: "p", Type: "text", Text: text}}, "", nil)
		got := m.Parts[0].Text
		if strings.Contains(got, "sk-ant") || strings.Contains(got, "QQQQ") {
			t.Fatalf("offset %d: a half of the secret survived the cut: ...%q", offset, got[len(got)-40:])
		}
		if len(got) > TimelineTextBytes || m.Parts[0].TextTruncated == 0 {
			t.Fatalf("offset %d: not capped (%d bytes, %d dropped)", offset, len(got), m.Parts[0].TextTruncated)
		}
	}
	// the same holds for a private key block that is cut off mid-way by the 8 KiB limit
	key := "-----BEGIN RSA PRIVATE KEY-----\n" + strings.Repeat("MIIEowIBAAKCAQEA", 700)
	m := NewMessageItem(nil, "assistant", []PartLine{{ID: "p", Type: "text", Text: "x" + key}}, "", nil)
	if strings.Contains(m.Parts[0].Text, "MIIEow") || strings.Contains(m.Parts[0].Text, "PRIVATE KEY") {
		t.Fatalf("a private key block survived: %q", m.Parts[0].Text)
	}
}

// the cap itself: a text over the limit is cut and counted, and the item as a whole stays inside its budget.
func TestMessageTextIsStillCapped(t *testing.T) {
	m := NewMessageItem(nil, "assistant", []PartLine{{ID: "p", Type: "text", Text: strings.Repeat("z", 100_000)}}, "", nil)
	if len(m.Parts[0].Text) > TimelineTextBytes || m.Parts[0].TextTruncated != 100_000-len(m.Parts[0].Text) {
		t.Fatalf("text %d bytes, %d dropped", len(m.Parts[0].Text), m.Parts[0].TextTruncated)
	}
}

// the title of a tool part is the command line for bash: collapsed by default (both forms carry the flag), redacted, and a
// non-bash tool title is not collapsed.
func TestABashToolTitleIsCollapsedAndRedacted(t *testing.T) {
	m := NewMessageItem(nil, "assistant", []PartLine{
		{ID: "a", Type: "tool", Tool: "bash", Status: "completed", Title: "export TOKEN=" + plantedGhp},
		{ID: "b", Type: "tool", Tool: "Bash", Status: "running", Title: "ls"},
		{ID: "c", Type: "tool", Tool: "read", Status: "completed", Title: "main.go"},
	}, "", nil)
	if !m.Parts[0].Collapsed || !m.Parts[1].Collapsed || m.Parts[2].Collapsed {
		t.Fatalf("collapsed flags: %v %v %v", m.Parts[0].Collapsed, m.Parts[1].Collapsed, m.Parts[2].Collapsed)
	}
	mustNotContain(t, "the bash title", m.Parts[0].Title, plantedGhp, "ghp_")
}

// a redacted value never changes the item's atomic caps: the redactor can only shorten or keep a text.
func TestRedactionKeepsTheItemCaps(t *testing.T) {
	var parts []PartLine
	for i := 0; i < 80; i++ {
		parts = append(parts, PartLine{ID: "p", Type: "text", Text: strings.Repeat(plantedAnt+" ", 400)})
	}
	m := NewMessageItem(nil, "assistant", parts, "", nil)
	b, _ := json.Marshal(m)
	if len(m.Parts) > TimelineMaxParts || len(b) > TimelineItemMarshaledBytes {
		t.Fatalf("%d parts, %d bytes", len(m.Parts), len(b))
	}
	mustNotContain(t, "the item", string(b), "sk-ant-api03")
}
