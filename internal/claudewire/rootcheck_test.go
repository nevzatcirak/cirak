package claudewire

import (
	"context"
	"errors"
	"testing"
)

// R784-FIX-2 (#792 P3-1 i): the runner's identity check is DEFAULT-DENY. Until main installs the Policy's check nothing
// starts; afterwards the installed check decides, its error is passed on, and a nil Harness denies.
func TestCheckRootDeniesUntilThePolicyCheckIsInstalled(t *testing.T) {
	h := &Harness{}
	ctx := context.Background()
	if ok, err := h.CheckRoot(ctx, "claudecode:x", "/srv/app"); ok || err != nil {
		t.Fatalf("an uninstalled check must deny without error: %v %v", ok, err)
	}
	var asked []string
	h.SetRootCheck(func(_ context.Context, session, dir string) (bool, error) {
		asked = append(asked, session+"@"+dir)
		return dir == "/srv/app", nil
	})
	if ok, err := h.CheckRoot(ctx, "claudecode:x", "/srv/app"); !ok || err != nil {
		t.Fatalf("an installed check that allows: %v %v", ok, err)
	}
	if ok, _ := h.CheckRoot(ctx, "claudecode:x", "/etc"); ok {
		t.Fatal("an installed check that denies must deny")
	}
	boom := errors.New("boom")
	h.SetRootCheck(func(context.Context, string, string) (bool, error) { return true, boom })
	if _, err := h.CheckRoot(ctx, "claudecode:x", "/srv/app"); !errors.Is(err, boom) {
		t.Fatalf("the check's error must be passed on: %v", err)
	}
	// #797 P3-3: SetRootCheck(nil) uninstalls (default deny again); it never panics.
	h.SetRootCheck(func(context.Context, string, string) (bool, error) { return true, nil })
	h.SetRootCheck(nil)
	if ok, err := h.CheckRoot(ctx, "claudecode:x", "/srv/app"); ok || err != nil {
		t.Fatalf("SetRootCheck(nil) must deny again: %v %v", ok, err)
	}
	var nilH *Harness
	if ok, err := nilH.CheckRoot(ctx, "claudecode:x", "/srv/app"); ok || err != nil {
		t.Fatalf("a nil Harness must deny: %v %v", ok, err)
	}
	if len(asked) != 2 {
		t.Fatalf("asked %v", asked)
	}
}
