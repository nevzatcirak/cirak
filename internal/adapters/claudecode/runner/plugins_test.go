package runner

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// R4-PLUGINS (#830): the live single-user run named `IDENTITY_MISMATCH: plugins=5` and nothing else (the account's synced plugins
// loaded into the headless run). The inline settings carry `syncClaudeAiPlugins:false`; the init check stays strict (plugins must
// be 0). A fake CLI reports five plugins unless the settings of ITS OWN argv carry the mechanism.

func settingsOf(t *testing.T, argv []string) map[string]any {
	t.Helper()
	for i, a := range argv {
		if a == "--settings" && i+1 < len(argv) {
			var m map[string]any
			if err := json.Unmarshal([]byte(argv[i+1]), &m); err != nil {
				t.Fatal(err)
			}
			return m
		}
	}
	t.Fatalf("no --settings in %q", argv)
	return nil
}

func initWithPlugins(uuid, cwd string, n int) string {
	pl := make([]string, n)
	for i := range pl {
		pl[i] = fmt.Sprintf(`{"name":"p%d"}`, i)
	}
	return fmt.Sprintf(`{"type":"system","subtype":"init","session_id":%q,"cwd":%q,"claude_code_version":"2.1.322","tools":["Read","Glob","Grep"],"mcp_servers":[],"plugins":[%s],"apiKeySource":"none","permissionMode":"default"}`, uuid, cwd, strings.Join(pl, ","))
}

const okResult = `{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"` + rootUUID + `","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`

func TestTheSyncedPluginsOfTheAccountAreOffByTheInlineSettings(t *testing.T) {
	w := newRootWorld(t)
	sub := filepath.Join(w.root, "sub")
	w.session(t, sub, rootUUID)
	h := newDynHarness(t, w, nil)
	x, _, err := h.send(rootUUID, "hello", "key-plug-0000001")
	if err != nil {
		t.Fatal(err)
	}
	c := h.sp.child(t, sub)
	h.sp.mu.Lock()
	spec := h.sp.specs[0]
	h.sp.mu.Unlock()
	// the fake CLI: the account's five plugins load unless the settings of this very invocation switch the sync off
	n := 5
	if v, ok := settingsOf(t, spec.Argv)["syncClaudeAiPlugins"]; ok && v == false {
		n = 0
	}
	c.emit(initWithPlugins(rootUUID, sub, n))
	c.emit(okResult)
	c.finish(Exit{Code: 0})
	if y := h.wait(x.ID); y.State != "completed" {
		t.Fatalf("the run with the mechanism did not complete: state %q error %q (plugins reported: %d)", y.State, y.Error, n)
	}
}

// the check stays strict: a CLI that loads a plugin whatever the settings say (a locally installed or organization-required
// plugin, or a version that ignores the key) still ends the run unknown with the closed word
func TestAPluginTheMechanismDoesNotRemoveStillFailsTheRunClosed(t *testing.T) {
	w := newRootWorld(t)
	sub := filepath.Join(w.root, "sub")
	w.session(t, sub, rootUUID)
	h := newDynHarness(t, w, nil)
	x, _, err := h.send(rootUUID, "hello", "key-plug-0000002")
	if err != nil {
		t.Fatal(err)
	}
	c := h.sp.child(t, sub)
	c.emit(initWithPlugins(rootUUID, sub, 1))
	c.emit(okResult)
	c.finish(Exit{Code: 0})
	y := h.wait(x.ID)
	if y.State != "unknown" || !strings.Contains(y.Error, "IDENTITY_MISMATCH: plugins=1") {
		t.Fatalf("state %q error %q, want unknown / IDENTITY_MISMATCH: plugins=1", y.State, y.Error)
	}
}
