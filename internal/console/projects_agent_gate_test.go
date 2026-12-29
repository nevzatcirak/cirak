package console

import "testing"

// CONSOLE-S4: the console's gate lets the page of one agent through (GET /projects/<project>/<workspace>/<agent>), each part in its closed shape, and nothing else under /projects/.
func TestGateLetsTheAgentPageThroughAndOnlyItsClosedShape(t *testing.T) {
	for _, ok := range []string{"login-keycloak/main/kindi", "api/dev-2/cezeri-2", "a/b/c"} {
		up, tmpl, _, got := matchProjectPath(ok)
		if !got || up != "/projects/"+ok || tmpl != tmplProjectAgent {
			t.Errorf("%q: %q %q %v", ok, up, tmpl, got)
		}
	}
	for _, bad := range []string{"api/main", "api/main/kindi/x", "api//kindi", "api/main/", "/main/kindi", "api/Main/kindi", "api/main/Kindi", "api/ma in/kindi", "api/../kindi", "api/main/1kindi",
		"API/main/kindi", "api/main/kindi-aaaaaaaaaaaaaaaaaa", "api/%2e%2e/kindi", "api/main/ki.ndi", "", "api/publish/forget", "api/onboard/x", "api/limits/x", "api/publish/x"} {
		if _, _, _, got := matchProjectPath(bad); got {
			t.Errorf("%q accepted", bad)
		}
	}
	if up, tmpl, _, got := matchProjectPath("api"); !got || up != "/projects/api" || tmpl != tmplProject {
		t.Errorf("the project page itself: %q %q %v", up, tmpl, got)
	}
}
