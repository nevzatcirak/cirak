package runner

import (
	"path/filepath"
	"strings"
	"testing"
)

// Task #1452 (IDM-PLUGINS), measurement. A session under a worker root is a WORKER run only when its transcript is in that worker's own CLAUDE_CONFIG_DIR and the Bridge
// recorded it (selectProfile); otherwise it is the generic single-user profile, which has no approved-extension set at all and keeps the strict "no plugin" check (R4-PLUGINS, #830).
// With five synced plugins that is IDENTITY_MISMATCH "plugins=5", state unknown, the session guard held, and no name for anyone to approve. The same five plugins on a real worker
// run are EXTENSIONS_UNAPPROVED (TestARefusedWorkerStartIsFailedAndFreesTheSession).
func TestFivePluginsOnASessionUnderAWorkerRootThatIsNotAWorkerRunAreAnIdentityMismatch(t *testing.T) {
	w := newWorkerWorld(t)
	d := filepath.Join(w.rootB, "repo")
	w.session(t, d, rootUUID) // the transcript is in the generic home, not in the worker's config directory
	h := newWorkerHarness(t, w, nil)
	x, _, err := h.send(rootUUID, "p", "key-idm-plug-001")
	if err != nil {
		t.Fatal(err)
	}
	c := h.sp.child(t, d)
	c.emit(initWithPlugins(rootUUID, d, 5))
	c.emit(okResult)
	c.finish(Exit{Code: 0})
	y := h.wait(x.ID)
	if y.State == "completed" || !strings.Contains(y.Error, "plugins=5") || strings.Contains(y.Error, "EXTENSIONS_UNAPPROVED") {
		t.Fatalf("state %q error %q", y.State, y.Error)
	}
	if y.Unresolved == nil {
		t.Errorf("the generic profile's refusal is not a definite failure: state %q, unresolved nil", y.State)
	}
	if held, _ := h.ex.SessionGuard("claudecode:" + rootUUID); !held {
		t.Error("the guard was freed by the verdict")
	}
}
