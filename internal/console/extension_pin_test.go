package console

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Task #1099 item 3: the binary knows which attach extension it installs: the id, the version and the sha256 of the pinned .vsix. They are copies of
// extension/cirak-attach (PINNED.json and package.json); this test keeps them equal, so a re-pin of the extension cannot leave the installer behind.
func TestTheInstallerPinEqualsThePinnedExtension(t *testing.T) {
	b, err := os.ReadFile("../../extension/cirak-attach/PINNED.json")
	if err != nil {
		t.Fatal(err)
	}
	var pin struct {
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal(b, &pin); err != nil {
		t.Fatal(err)
	}
	if AttachExtensionSHA256 != pin.SHA256 {
		t.Fatalf("AttachExtensionSHA256 %s is not the pinned %s: update it with the re-pin", AttachExtensionSHA256, pin.SHA256)
	}
	pb, err := os.ReadFile("../../extension/cirak-attach/package.json")
	if err != nil {
		t.Fatal(err)
	}
	var pkg struct {
		Name, Publisher, Version string
	}
	if err := json.Unmarshal(pb, &pkg); err != nil {
		t.Fatal(err)
	}
	if AttachExtensionID != pkg.Publisher+"."+pkg.Name || AttachExtensionVersion != pkg.Version {
		t.Fatalf("id %s version %s, the extension is %s.%s %s", AttachExtensionID, AttachExtensionVersion, pkg.Publisher, pkg.Name, pkg.Version)
	}
	if len(AttachExtensionSHA256) != 64 || strings.ToLower(AttachExtensionSHA256) != AttachExtensionSHA256 {
		t.Fatalf("the pin is not 64 lower-case hex characters: %q", AttachExtensionSHA256)
	}
}
