package projects

import (
	"context"
	"errors"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/owner"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// ADR-044 P2: a project is made with its owner. The fixed owner's project writes nothing new (the file is byte-identical to one of before); another person's project carries "owner"; a file that
// names a second owner is still refused at load (owners_not_supported), so nothing is switched on.
func TestAProjectIsMadeWithItsOwnerAndTheFixedOwnersFileIsUnchanged(t *testing.T) {
	cfg, dir := testConfig(t)
	r := open(t, cfg, true)
	r.ownerOK = func(string) error { return nil } // the seam of this test only: the day the loader accepts a second owner, this is what it will say
	if _, err := r.Add("plain", "shyntr/plain", nil, false); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, FileName))
	if strings.Contains(string(raw), "owner") {
		t.Errorf("the fixed owner's project writes an owner: %s", raw)
	}
	if o, ok := r.OwnerOf("plain"); !ok || o != "" {
		t.Errorf("OwnerOf(plain) = %q, %v: the fixed owner is the empty owner", o, ok)
	}
	if _, err := r.AddOwned("alice", "hers", "shyntr/hers", nil, false); err != nil {
		t.Fatal(err)
	}
	if o, ok := r.OwnerOf("hers"); !ok || o != "alice" {
		t.Errorf("OwnerOf(hers) = %q, %v", o, ok)
	}
	if _, ok := r.OwnerOf("nothing"); ok {
		t.Error("OwnerOf of a project that does not exist says it is held")
	}
	raw, _ = os.ReadFile(filepath.Join(dir, FileName))
	if !strings.Contains(string(raw), `"owner":"alice"`) {
		t.Errorf("another person's project does not write its owner: %s", raw)
	}
	// the fixed owner's own reads do not see another person's project
	if _, ok := r.Get("hers"); ok {
		t.Error("Get answers for a project of another owner")
	}
	if _, ok := r.Get("plain"); !ok {
		t.Error("Get does not answer for the fixed owner's project")
	}
	// the owner "default" is the fixed owner, stored as nothing
	if _, err := r.AddOwned("default", "fixed2", "shyntr/fixed2", nil, false); err != nil {
		t.Fatal(err)
	}
	if o, _ := r.OwnerOf("fixed2"); o != "" {
		t.Errorf("OwnerOf(fixed2) = %q", o)
	}
	// a second owner is still refused when the file is read again
	again := open(t, cfg, false)
	if _, ok := again.OwnerOf("hers"); ok {
		t.Error("a second owner's project loaded")
	}
	if len(again.Warnings()) == 0 {
		t.Error("no warning for the ignored entry")
	}
}

// An owner that is not a plain word is refused before anything is written.
func TestAProjectOwnerThatIsNotAPlainWordIsRefused(t *testing.T) {
	cfg, dir := testConfig(t)
	r := open(t, cfg, true)
	for _, bad := range []string{"a b", "../x", "a\nb", strings.Repeat("a", 129), "ä"} {
		if _, err := r.AddOwned(bad, "p", "shyntr/p", nil, false); err == nil {
			t.Errorf("owner %q accepted", bad)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); err == nil {
		t.Error("a refused owner wrote the file")
	}
}

// ADR-044 P2: the project an onboarding makes belongs to the person of the request; with no person in the context it is the fixed owner's, as before.
func TestOnboardingMakesTheProjectOfThePersonOfTheRequest(t *testing.T) {
	h := newHarness(t)
	h.reg.ownerOK = func(string) error { return nil } // the seam of this test only
	ctx := access.WithPerson(context.Background(), "alice")
	res, err := h.svc.Onboard(ctx, OnboardInput{Name: "hers", Remote: "shyntr/hers", IdempotencyKey: "key-onboard-p2-01"})
	if err != nil || res.Replay {
		t.Fatalf("onboard: %+v %v", res, err)
	}
	h.svc.running.Wait()
	if o, ok := h.reg.OwnerOf("hers"); !ok || o != "alice" {
		t.Errorf("OwnerOf(hers) = %q, %v", o, ok)
	}
	if _, err := h.onboard("plain", "shyntr/plain", "key-onboard-p2-02"); err != nil {
		t.Fatal(err)
	}
	if o, ok := h.reg.OwnerOf("plain"); !ok || o != "" {
		t.Errorf("OwnerOf(plain) = %q, %v: no person in the context is the fixed owner", o, ok)
	}
}

// FIX-2620 (R2620-A P2-1): what the registry cannot read back it does not write. Until the loader accepts a second owner, AddOwned refuses one and writes nothing, so a restart cannot turn
// a person's project into a free name that somebody else takes over.
func TestAProjectOfASecondOwnerIsRefusedAtWriteAsAtRead(t *testing.T) {
	cfg, dir := testConfig(t)
	r := open(t, cfg, true)
	if _, err := r.AddOwned("alice", "hers", "shyntr/hers", nil, false); !errors.Is(err, owner.ErrNotSupported) {
		t.Fatalf("a second owner's project: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); err == nil {
		t.Error("the refused project wrote the file")
	}
	if _, ok := r.OwnerOf("hers"); ok {
		t.Error("the refused project is held")
	}
	if _, err := r.AddOwned(owner.Fixed, "plain", "shyntr/plain", nil, false); err != nil {
		t.Fatal(err)
	}
	again := open(t, cfg, true) // a restart: the name is held by the fixed owner, nobody can take over a name that was never written
	if o, ok := again.OwnerOf("plain"); !ok || o != "" {
		t.Errorf("after a restart OwnerOf(plain) = %q, %v", o, ok)
	}
	if _, err := again.AddOwned("bob", "plain", "shyntr/other", nil, false); err == nil {
		t.Error("a second person took the name over")
	}
}

// FIX-2620 (R2620-A P3-2): the onboarding service itself refuses a project that exists and is not the person's; the Chat tool's check is not the only guard.
func TestOnboardingAProjectThatIsAnotherPersonsIsRefusedByTheService(t *testing.T) {
	h := newHarness(t)
	if _, err := h.onboard("plain", "shyntr/plain", "key-onboard-p2-10"); err != nil {
		t.Fatal(err)
	}
	runs := h.run.count()
	ctx := access.WithPerson(context.Background(), "mallory")
	_, err := h.svc.Onboard(ctx, OnboardInput{Name: "plain", Remote: "shyntr/plain", IdempotencyKey: "key-onboard-p2-11"})
	if code(err) != "FORBIDDEN" {
		t.Fatalf("mallory onboarding the fixed owner's project: %v", err)
	}
	if h.run.count() != runs {
		t.Error("a refused onboarding ran git")
	}
	if got := stateOf(t, h, "plain"); got != StateCloned {
		t.Errorf("state %q", got)
	}
}

// MERGE-2620 (R2620-A2 N2): an old record with no owner is the fixed owner's, and the fixed owner onboarding it again is not refused (the compare is between owners, not between the
// stored text and the person's name).
func TestTheFixedOwnerOnboardsAgainTheirOldProjectThatNamesNoOwner(t *testing.T) {
	h := newHarness(t)
	if _, err := h.onboard("plain", "shyntr/plain", "key-onboard-p2-20"); err != nil {
		t.Fatal(err)
	}
	if o, _ := h.reg.OwnerOf("plain"); o != "" {
		t.Fatalf("the record names %q", o)
	}
	for i, ctx := range []context.Context{context.Background(), access.WithPerson(context.Background(), owner.Fixed)} {
		_, err := h.svc.Onboard(ctx, OnboardInput{Name: "plain", Remote: "shyntr/plain", IdempotencyKey: "key-onboard-p2-2" + strconv.Itoa(i+1)})
		if code(err) == "FORBIDDEN" {
			t.Errorf("the fixed owner was refused their own project: %v", err)
		}
	}
}

// MERGE-2620 (N3): a Registry that Open did not make refuses an owner instead of panicking, and the empty person is the fixed owner's (stored as nothing).
func TestAZeroRegistryRefusesAnOwnerAndTheEmptyPersonIsTheFixedOwner(t *testing.T) {
	var z Registry
	if _, err := z.AddOwned("alice", "p", "shyntr/p", nil, false); !errors.Is(err, owner.ErrNotSupported) {
		t.Errorf("a zero registry: %v", err)
	}
	cfg, dir := testConfig(t)
	r := open(t, cfg, true)
	if _, err := r.AddOwned("", "plain", "shyntr/plain", nil, false); err != nil {
		t.Fatal(err)
	}
	if o, ok := r.OwnerOf("plain"); !ok || o != "" {
		t.Errorf("OwnerOf = %q, %v", o, ok)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, FileName))
	if strings.Contains(string(raw), "owner") {
		t.Errorf("the empty person wrote an owner: %s", raw)
	}
}
