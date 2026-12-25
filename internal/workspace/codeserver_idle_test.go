package workspace

import (
	"strings"
	"testing"
)

// ADR-038 A1 CS2: apps.code_server_idle_minutes, the template's time without a connection after which code-server is stopped.
func TestTheCodeServerIdleMinutesAreAWholeNumberFromFiveTo480AndNeedCodeServer(t *testing.T) {
	img := `"image":"registry.example/a@` + dig + `",`
	mk := func(apps string) string {
		return f2(`{` + img + f2Body + `,"toolchain":{"source":"image"},"apps":{` + apps + `}}`)
	}
	for _, n := range []string{"5", "30", "480"} {
		ts, err := ParseTemplates([]byte(mk(`"code_server":true,"code_server_idle_minutes":` + n)))
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		x, _ := ts.Lookup("dev")
		if x.Apps.CodeServerIdleMinutes == 0 || !x.Apps.CodeServer {
			t.Errorf("%s: %+v", n, x.Apps)
		}
	}
	ts, err := ParseTemplates([]byte(mk(`"code_server":true`)))
	if err != nil {
		t.Fatal(err)
	}
	if x, _ := ts.Lookup("dev"); x.Apps.CodeServerIdleMinutes != 0 || DefaultCodeServerIdleMinutes != 30 {
		t.Errorf("the default is the code's, not the file's: %+v", x.Apps)
	}
	for name, apps := range map[string]string{"4": `"code_server":true,"code_server_idle_minutes":4`, "481": `"code_server":true,"code_server_idle_minutes":481`, "0": `"code_server":true,"code_server_idle_minutes":0`,
		"negative": `"code_server":true,"code_server_idle_minutes":-5`, "fraction": `"code_server":true,"code_server_idle_minutes":5.5`, "string": `"code_server":true,"code_server_idle_minutes":"30"`,
		"null": `"code_server":true,"code_server_idle_minutes":null`} {
		if _, err := ParseTemplates([]byte(mk(apps))); err == nil || !strings.Contains(err.Error(), "code_server_idle_minutes") {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, apps := range map[string]string{"without code_server": `"agent":true,"code_server_idle_minutes":30`, "code_server false": `"code_server":false,"code_server_idle_minutes":30`} {
		if _, err := ParseTemplates([]byte(mk(apps))); err == nil || !strings.Contains(err.Error(), "needs apps.code_server") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
