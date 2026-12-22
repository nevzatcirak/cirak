package profilesrc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/profiles"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

const canary = "CANARY-sk-ant-oat01-0123456789abcdef-DO-NOT-LEAK"

// ADR-038 A2 HP2: the store as the docker provider's profile source: names and fields out, a value only through OpenSecret.
func TestTheStoreIsAProfileSourceThatReturnsNamesAndOnlyOpensAValue(t *testing.T) {
	st := &profiles.Store{Dir: t.TempDir() + "/profiles"}
	if _, _, err := st.PutSecret("default", "tok", canary, false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.PutSecret("default", "abc", "x", false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	src := New(st)
	d, err := src.Profile(context.Background(), "default")
	if err != nil || d.Name != "default" || d.Version < 1 || len(d.Secrets) != 2 || d.Secrets[0].Name != "abc" || d.Secrets[1].Name != "tok" {
		t.Fatalf("%+v %v", d, err)
	}
	if out := fmt.Sprintf("%+v %#v", d, d); strings.Contains(out, "CANARY") {
		t.Error("the profile data holds a value")
	}
	rc, err := src.OpenSecret(context.Background(), "default", "tok")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != canary {
		t.Errorf("value %q", b)
	}
	if _, err := src.Profile(context.Background(), "nope"); !errors.Is(err, workspace.ErrProfileNotFound) {
		t.Errorf("a missing profile: %v", err)
	}
	if _, err := src.Profile(context.Background(), "../x"); err == nil || errors.Is(err, workspace.ErrProfileNotFound) {
		t.Errorf("a bad name: %v", err)
	}
	if _, err := src.OpenSecret(context.Background(), "default", "nope"); err == nil {
		t.Error("opened a secret the record does not list")
	}
}

// ADR-038 A2 HP4: the store's canonical OpenCode body reaches the render as the same string, and holds a reference, never the value.
func TestTheOpenCodeBodyReachesTheRenderAsTheStoreKeepsIt(t *testing.T) {
	st := &profiles.Store{Dir: t.TempDir() + "/profiles"}
	if _, _, err := st.PutSecret("default", "acme_key", canary, false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	cur, _ := st.Get("default")
	p, err := st.SetOpenCode("default", cur.Version, []byte(`{"model":"acme/big-1","provider":{"acme":{"options":{"apiKey":{"secret":"acme_key"}},"models":{"big-1":{}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	d, err := New(st).Profile(context.Background(), "default")
	if err != nil || d.OpenCode == "" || d.OpenCode != p.OpenCode || d.Version != p.Version || strings.Contains(d.OpenCode, canary) || !strings.Contains(d.OpenCode, "acme_key") {
		t.Fatalf("%+v %v", d, err)
	}
}
