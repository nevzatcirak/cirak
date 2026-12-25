package ports

import (
	"os"
	"strings"
	"testing"
)

// The A5 record says what PT3 built, and keeps saying it while the code does.
func TestTheA5RecordSaysWhatPT3Built(t *testing.T) {
	b, err := os.ReadFile("../../../docs/adr/ADR-038-A5-a-host-per-workspace.md")
	if err != nil {
		t.Fatal(err)
	}
	a5 := string(b)
	i := strings.Index(a5, "## As built: PT3, the port rule and the record (task #1812)")
	if i < 0 {
		t.Fatal("A5 has no As built: PT3 section")
	}
	sec := a5[i:]
	for _, want := range []string{
		"`internal/workspace/portrule/testdata/rule.txt`", "`{OpenCode 4096, CodeServer 8080}`", "`ProxyPort` (3128)",
		"`Store.update` under one process lock", "`ErrUnreadable`", "mode exactly `0600`, one link", "`O_EXCL|O_NOFOLLOW`",
		"`{\"v\":1,\"id\":\"ws_…\",\"port\":3000,\"until\":\"<RFC3339>\"}`", "writes the new token file **last**", "**never overwritten**",
		"The package logs nothing", "No D-item was changed",
	} {
		if !strings.Contains(sec, want) {
			t.Errorf("the As built: PT3 section does not say %s", want)
		}
	}
	if MaxPorts != 8 || MaxBytes != 4096 || MaxBy != 64 || FileName != "ports.json" || PublicDir != "public" {
		t.Error("a bound of section 4 changed: change A5 with it")
	}
}
