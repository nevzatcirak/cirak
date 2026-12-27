package owner

import (
	"errors"
	"testing"
)

// ADR-042 section 9 (M0): one fixed owner; OwnerOf is the one lookup and returns it for any subject; a stored value is absent or that owner;
// any other value is a second owner, refused with the closed reason owners_not_supported.
func TestThereIsOneOwnerAndASecondIsRefused(t *testing.T) {
	for _, sub := range []string{"", "local", "nevzat", "someone-else", "default"} {
		if OwnerOf(sub) != Fixed {
			t.Fatalf("OwnerOf(%q) = %q", sub, OwnerOf(sub))
		}
	}
	if Fixed != "default" || Reason != "owners_not_supported" {
		t.Fatalf("%q %q", Fixed, Reason)
	}
	for _, ok := range []string{"", Fixed} {
		if err := Check(ok); err != nil {
			t.Fatalf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"alice", "Default", "default ", " ", "local"} {
		err := Check(bad)
		if !errors.Is(err, ErrNotSupported) || err.Error() != "owners_not_supported: a second owner is not supported yet" {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	if Stored(Fixed) != "" || Stored("") != "" || Read("") != Fixed || Read(Fixed) != Fixed {
		t.Fatal("absence is the fixed owner, and it is never written")
	}
	if Machine != "server" || CheckMachine("") != nil || CheckMachine("server") != nil || CheckMachine("mac") == nil || StoredMachine("server") != "" || ReadMachine("") != "server" {
		t.Fatal("machine: absent or server")
	}
}
