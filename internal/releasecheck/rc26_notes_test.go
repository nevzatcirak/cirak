package releasecheck

import (
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// NOTES-26 (task #2304): the rc.26 part of docs/RELEASE_NOTES.md says what a person sees, what stays off, what to do before the upgrade and to go back to rc.25,
// and the known limits; it names only keys that exist and cites no pull request that is not on main.

func rc26Part(t *testing.T) string {
	t.Helper()
	src := read(t, releaseNotes)
	i, j := strings.Index(src, "\n## v0.1.0-rc.26"), strings.Index(src, "\n## v0.1.0-rc.25")
	if i < 0 || j < i {
		t.Fatal("the rc.26 part must come before rc.25")
	}
	return src[i:j]
}

func TestTheRc26PartHasTheFourPartsOfAReleaseNote(t *testing.T) {
	part := rc26Part(t)
	for _, h := range []string{"### Before you upgrade", "### What you will see", "### What is off in this release", "### Going back to rc.25", "### Known limits"} {
		if !strings.Contains(part, h) {
			t.Errorf("the rc.26 part lacks %q", h)
		}
	}
	for _, w := range []string{
		"cirak console login reset", // the way back for the state file
		"`epoch`", "`linked`",       // the new keys of the state file
		"console.login_settings_file", "console.login_socket", // the sign-in page's keys
		"GET /events",         // the out-of-memory sentence's source
		"MACHINES_TRAEFIK.md", // the document of the machines
		"/login/oidc/stepup",  // the step-up, off until Approve asks it
		"UNVERIFIED",          // what was not seen on a real host
	} {
		if !strings.Contains(part, w) {
			t.Errorf("the rc.26 part does not say %q", w)
		}
	}
}

func TestTheRc26PartNamesOnlyKeysThatExistAndNoOpenPullRequest(t *testing.T) {
	part := rc26Part(t)
	paths, envs := map[string]bool{}, map[string]bool{}
	for _, k := range config.Keys {
		paths[k.Path], envs[k.Env] = true, true
	}
	for _, m := range regexp.MustCompile("`((?:console|machines|auth|publish)\\.[a-z_.]+)`").FindAllStringSubmatch(part, -1) {
		if !paths[m[1]] {
			t.Errorf("the rc.26 part names a key that does not exist: %s", m[1])
		}
	}
	for _, m := range regexp.MustCompile("`(CIRAK_[A-Z_]+)(=[^`]*)?`").FindAllStringSubmatch(part, -1) {
		if !envs[m[1]] && !strings.Contains(m[1], "CIRAK_...") {
			t.Errorf("the rc.26 part names a variable that does not exist: %s", m[1])
		}
	}
	// #2285, #2298 and #2299 are not on main at the time of writing: the notes are refreshed at the cut
	for _, gone := range []string{"#2285", "#2298", "#2299", "LOGIN_KEYCLOAK"} {
		if strings.Contains(part, gone) {
			t.Errorf("the rc.26 part cites %q, which is not on main", gone)
		}
	}
}
