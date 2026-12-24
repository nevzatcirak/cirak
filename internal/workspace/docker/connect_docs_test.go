package docker

import (
	"os"
	"strings"
	"testing"
)

// The as-built paragraph of CN2 in ADR-038 A4 names what the code does; this pins the words so that the page and the body cannot drift apart silently.
func TestA4NamesTheAsBuiltHelperBody(t *testing.T) {
	b, err := os.ReadFile("../../../docs/adr/ADR-038-A4-connect-accounts-from-the-console.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"As built (CN2", "cirak-cn-", "`LogConfig` `none`", "Engine.StartExecTTY", "no kill, logs, attach, archive or update", "**injected**", "`Sweep`", "sleep infinity"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("A4 lacks %q", want)
		}
	}
	body, _ := BuildConnectBody("img", "1000:1000", "br", "net", nil)
	if body.Cmd[0] != "sleep" || body.HostConfig.LogConfig.Type != "none" {
		t.Errorf("the body: %+v", body)
	}
}
