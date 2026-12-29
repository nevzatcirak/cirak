package execution

import (
	"os"
	"strings"
	"testing"
)

// MESSAGE-RUNNING (task #2350, D173): the record names what was observed, the three ways with their states, ids, restart and idempotency, the waiting message, the console's gate, the slices and the
// questions, and claims nothing it does not build.
func TestADR043SaysWhatTheHarnessesDoAndWhatABridgeMayDoAboutIt(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-043-writing-to-a-working-agent.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"# ADR-043: Writing to an agent that is working", "**PROPOSED**", "**no product code**", "**D173**", "**OBSERVED**", "**VERIFIED (docs)**", "**UNVERIFIED**",
		// the evidence
		"Claude Code 2.1.354", "OpenCode 1.19.6", "--input-format stream-json", "--replay-user-messages", "`isReplay: true`", "`user_message_uuids`", "The user sent a new message while you were working:",
		"after the tool result", "**one `result`**", "**message 2 became the next turn**", "the process stays alive", "`error_during_execution`", "`cancel_async_message`", "**does not depend on it**",
		"`prompt_async`", "**Both answered 204.**", "`SESSION_BUSY`", "**The refusal is the Bridge's.**", "`priority`",
		// today
		"`CheckArgvContainerWork`", "`CloseStdin()`", "`unresolved`", "one execution at a time per session",
		// the three ways and the recommendation
		"### (b) When it finishes", "### (c) Stop and do this now", "### (a) At its next step", "**no change to either runner**", "**no new execution**", "`message_id`", "`taken_back`", "`expired`",
		"**lost with the child**", "`unknown`", "not sent automatically", "**Recommendation: build (b) alone first**", "**DQ-MSG-1: which way first?",
		// the waiting message
		"**One per session**", "`waiting_messages.json`", "**8 KiB**", "deleted from the file the moment it is sent", "**never the text**", "`message_waiting_exists`",
		// D174: the console writes no prompt; the page shows a waiting message and nothing more
		"**D174", "the console writes no prompt and has no message box", "writing to a working agent is for Chat only", "**the agent's page only shows a waiting message**", "no new `POST` template",
		"The page has **no button and no field**", "**A person cannot take it back from the console**", "`workspace_message`", "6 messages per session per hour", "MSG-2: the agent's page",
		// the slices
		"MSG-1: (b) for Chat", "MSG-5: (a) for Claude Code", "`send_message{session_id, prompt, idempotency_key, when: \"after\"}`", "DQ-MSG-7", "do not build on them",
		"**Nothing is**",
		// review #2368 (task #2387): an interrupt or an unresolved run never sends a held message by itself
		"ends **`finished` or `failed`** (and only then)", "does NOT go out by itself", "**`held`**", "`resolve_message{session_id, message_id, action: \"send_now\" | \"take_back\"}`", "`message_not_held`", "`message_not_found`",
		"**releasing the guard does not send it**", "tells (c) from a plain interrupt by the cause it records", "**30 minutes by default, at most 4 hours**", "**the expiry is the only thing between a forgotten message and a send**",
		"a fence by principal is not claimed", "built only after a live check on the OpenCode version in production", "this record names no number"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	for _, w := range []string{"## 0. Summary", "## 1. The spike", "### 1.1 Claude Code 2.1.354", "### 1.2 OpenCode 1.19.6", "## 2. What is true today", "## 3. The three ways", "## 4. A waiting message",
		"## 5. The console does not write", "## 6. Errors, in sentences", "## 7. Slices", "## 8. DESIGN-QUESTIONs", "## 9. What this record does not claim"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record lacks the section %q", w)
		}
	}
	// D174: nothing of the console as a sender is left in the record
	for _, w := range []string{"**BUILT**", "has been built", "Status: **ACCEPTED**", "A switch per project", "`console_message`", "`message_console_off`", "`message_code_needed`", "`message_host_session`", "the one-time code from a shell for the first message",
		"Let me write to agents from the console", "MSG-2: the console"} {
		if strings.Contains(s, w) {
			t.Errorf("the record claims %q", w)
		}
	}
}

// The spike's scripts are in the repository, say they are not the program, and use no real credential or host path.
func TestADR043SpikeScriptsAreSandboxedAndNotTheProgram(t *testing.T) {
	for _, f := range []string{"fake_anthropic.py", "drive_claude.py", "scenarios_claude.py", "drive_opencode.py", "README.md"} {
		b, err := os.ReadFile("../../scripts/spikes/message-running/" + f)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		for _, bad := range []string{"/opt/cirak", "/home/cirak", ".claude/", ".config/opencode", "sk-ant-api03-REAL"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s names %q", f, bad)
			}
		}
		if f == "README.md" && !strings.Contains(s, "not part of the program") {
			t.Error("the README does not say the scripts are not part of the program")
		}
	}
}

// The spike's directory holds no compiled Python (a .pyc names the author's host path) and the repository ignores it (review #2368 P3-1).
func TestADR043SpikeHoldsNoCompiledPython(t *testing.T) {
	entries, err := os.ReadDir("../../scripts/spikes/message-running")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() == "__pycache__" || strings.HasSuffix(e.Name(), ".pyc") {
			t.Errorf("the spike directory holds %s", e.Name())
		}
	}
	ign, err := os.ReadFile("../../.gitignore")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"__pycache__/", "*.pyc"} {
		if !strings.Contains(string(ign), want) {
			t.Errorf(".gitignore does not ignore %s", want)
		}
	}
}

// MSG-1 (task #2423, DQ-MSG-6): ADR-030's sentence "never queues a second prompt" changes in words, the contract names the two tools, and ADR-043 says what was built.
func TestMSG1ChangesADR030InWordsAndTheContractNamesTheTools(t *testing.T) {
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(string(b)), " ")
	}
	adr30 := read("../../docs/adr/ADR-030-harness-and-model-routing.md")
	if strings.Contains(adr30, "never queues a second prompt") {
		t.Error("ADR-030 still says the Bridge never queues a second prompt")
	}
	for _, want := range []string{"never queues more than one message per session", "held as the person's text until the agent finishes", "ADR-043"} {
		if !strings.Contains(adr30, want) {
			t.Errorf("ADR-030 does not say %q", want)
		}
	}
	contracts := read("../../docs/CONTRACTS.md")
	for _, want := range []string{"### ADR-043 MSG-1: `send_message` and `resolve_message`", "`waiting_message`", "message_waiting_exists", "message_not_held", "`completed` and `failed` send by themselves", "workspace_message", "never the text"} {
		if !strings.Contains(contracts, want) {
			t.Errorf("CONTRACTS.md does not say %q", want)
		}
	}
	adr43 := read("../../docs/adr/ADR-043-writing-to-a-working-agent.md")
	for _, want := range []string{"## 10. As built: MSG-1", "get_execution_status", "bucket `other`", "Not built: MSG-2", "the cause recorded on an interrupt", "may already have been sent"} {
		if !strings.Contains(adr43, want) {
			t.Errorf("ADR-043 does not say %q", want)
		}
	}
}
