package runner

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// D81: the worker start reads the approved set, the init check compares names to it, and a refused init records what it observed.

type memExtStore struct {
	approved, observed claudecode.ExtensionSet
	have               bool
	loadErr            error
	saves              int
}

func (m *memExtStore) Load(w string, observed bool) (claudecode.ExtensionSet, bool, error) {
	if m.loadErr != nil {
		return claudecode.ExtensionSet{}, false, m.loadErr
	}
	if observed {
		return m.observed, true, nil
	}
	return m.approved, m.have, nil
}

func (m *memExtStore) Save(w string, observed bool, s claudecode.ExtensionSet) error {
	if !observed {
		return errors.New("the runner must never write the approved set")
	}
	m.saves++
	m.observed = s
	return nil
}

func workerInitExt(uuid, cwd string, plugins, mcp []string) string {
	pl, ms := []string{}, []string{}
	for _, p := range plugins {
		pl = append(pl, fmt.Sprintf(`{"name":%q,"path":"/p/%s"}`, p, p))
	}
	for _, s := range mcp {
		ms = append(ms, fmt.Sprintf(`{"name":%q,"status":"pending"}`, s))
	}
	return fmt.Sprintf(`{"type":"system","subtype":"init","session_id":%q,"cwd":%q,"claude_code_version":"2.1.322","tools":["Read","Glob","Grep","Edit","Write","Bash"],"mcp_servers":[%s],"plugins":[%s],"apiKeySource":"none","permissionMode":"dontAsk"}`,
		uuid, cwd, strings.Join(ms, ","), strings.Join(pl, ","))
}

func extRun(t *testing.T, account bool, st *memExtStore, init func(d string) string) (state, errText string, err error) {
	t.Helper()
	w := newWorkerWorld(t)
	d := filepath.Join(w.rootB, "repo")
	w.workerSession(t, "wb", d, workerUUID)
	w.record(t, workerUUID)
	h := newWorkerHarness(t, w, func(rt *claudecode.WorkerRuntime) {
		rt.Policy.AccountExtensions = account
		if st != nil {
			rt.Extensions = st
		}
	})
	x, _, err := h.send(workerUUID, "p", "key-worker-ext-01")
	if err != nil {
		return "", "", err
	}
	c := h.sp.child(t, d)
	c.emit(init(d))
	c.emit(workerResult(workerUUID))
	c.finish(Exit{Code: 0})
	y := h.wait(x.ID)
	return y.State, y.Error, nil
}

func TestWorkerExtensionsOffAcceptsOnlyTheBaseline(t *testing.T) {
	st, _, err := extRun(t, false, nil, func(d string) string { return workerInitExt(workerUUID, d, claudecode.BuiltinBaseline, nil) })
	if err != nil || st != "completed" {
		t.Fatalf("baseline with the opt-in off: %q %v", st, err)
	}
	st, msg, err := extRun(t, false, nil, func(d string) string {
		return workerInitExt(workerUUID, d, append(append([]string{}, claudecode.BuiltinBaseline...), "design"), nil)
	})
	if err != nil || st != "unknown" || !strings.Contains(msg, "EXTENSIONS_UNAPPROVED") {
		t.Fatalf("a synced plugin with the opt-in off: %q %q %v", st, msg, err)
	}
}

func TestWorkerExtensionsApprovedSetCompletesAndNewNameIsRecordedNamesOnly(t *testing.T) {
	plugins := append(append([]string{}, claudecode.BuiltinBaseline...), "design")
	st := &memExtStore{have: true, approved: claudecode.ExtensionSet{Version: 1, Plugins: []string{"design"}, MCP: []string{"claude.ai Gmail"}}}
	state, msg, err := extRun(t, true, st, func(d string) string { return workerInitExt(workerUUID, d, plugins, []string{"claude.ai Gmail"}) })
	if err != nil || state != "completed" {
		t.Fatalf("approved set: %q %q %v", state, msg, err)
	}
	if st.saves != 0 {
		t.Error("a passing run wrote the observed file")
	}
	state, msg, err = extRun(t, true, st, func(d string) string {
		return workerInitExt(workerUUID, d, plugins, []string{"claude.ai Gmail", "claude.ai Slack"})
	})
	if err != nil || state != "unknown" || !strings.Contains(msg, "EXTENSIONS_UNAPPROVED") || !strings.Contains(msg, "claude.ai Slack") ||
		!strings.Contains(msg, "cirak claude extensions approve wb") || strings.Contains(msg, "/p/") {
		t.Fatalf("new connector: %q %q %v", state, msg, err)
	}
	if st.saves != 1 || len(st.observed.MCP) != 2 || len(st.observed.Plugins) != len(plugins) {
		t.Errorf("observed %v saves %d", st.observed, st.saves)
	}
}

func TestWorkerExtensionsFirstRunWithAnEmptyStoreRefusesAndIsNotAutoApproved(t *testing.T) {
	st := &memExtStore{}
	state, msg, err := extRun(t, true, st, func(d string) string {
		return workerInitExt(workerUUID, d, claudecode.BuiltinBaseline, []string{"claude.ai Gmail"})
	})
	if err != nil || state != "unknown" || !strings.Contains(msg, "claude.ai Gmail") {
		t.Fatalf("first run: %q %q %v", state, msg, err)
	}
	if len(st.approved.MCP) != 0 || st.have {
		t.Error("the first run approved something by itself")
	}
}

func TestWorkerExtensionsUnusableStoreRefusesTheStartWithNoChild(t *testing.T) {
	for name, st := range map[string]*memExtStore{"unreadable": {loadErr: errors.New("mode 0644")}} {
		_, _, err := extRun(t, true, st, func(d string) string { return workerInit(workerUUID, d) })
		if err == nil || !strings.Contains(err.Error(), "approved-extension set") {
			t.Errorf("%s: err %v", name, err)
		}
	}
	// the opt-in on with no store wired at all is also a refusal
	if _, _, err := extRun(t, true, nil, func(d string) string { return workerInit(workerUUID, d) }); err == nil {
		t.Error("no store: the start was accepted")
	}
}

func TestWorkerExtensionsCirakConnectorRefusedEvenWhenApproved(t *testing.T) {
	st := &memExtStore{have: true, approved: claudecode.ExtensionSet{Version: 1, MCP: []string{"claude.ai CIRAK MCP"}}}
	state, msg, err := extRun(t, true, st, func(d string) string {
		return workerInitExt(workerUUID, d, claudecode.BuiltinBaseline, []string{"claude.ai CIRAK MCP"})
	})
	if err != nil || state != "unknown" || !strings.Contains(msg, "EXTENSIONS_UNAPPROVED") {
		t.Fatalf("%q %q %v", state, msg, err)
	}
}
