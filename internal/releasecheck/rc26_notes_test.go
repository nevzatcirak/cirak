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
	paths, envs, prefixes := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, k := range config.Keys {
		paths[k.Path], envs[k.Env] = true, true
		prefixes[strings.SplitN(k.Path, ".", 2)[0]] = true // P3-2 of #2312: every prefix the schema has, not four
	}
	var alt []string
	for p := range prefixes {
		alt = append(alt, regexp.QuoteMeta(p))
	}
	for _, m := range regexp.MustCompile("`((?:"+strings.Join(alt, "|")+")\\.[a-z_.]+)`").FindAllStringSubmatch(part, -1) {
		if !paths[m[1]] {
			t.Errorf("the rc.26 part names a key that does not exist: %s", m[1])
		}
	}
	for _, m := range regexp.MustCompile("`(CIRAK_[A-Z_]+)(=[^`]*)?`").FindAllStringSubmatch(part, -1) {
		if !envs[m[1]] && !strings.Contains(m[1], "CIRAK_...") {
			t.Errorf("the rc.26 part names a variable that does not exist: %s", m[1])
		}
	}
	// #2285 (the pairing) is open at the time of writing; #2298, #2299 and #2305 are merged and named below. The list is short on purpose: a test cannot ask GitHub, so it is
	// shortened by hand at the cut (P3-1 of #2312), and the notes say they are refreshed then.
	for _, gone := range []string{"#2285"} {
		if strings.Contains(part, gone) {
			t.Errorf("the rc.26 part cites %q, which is not on main", gone)
		}
	}
}

// FIX-2306 (#2312 D P2-1, #2315 WALK-UP26 P3-1 to P3-5): what is merged since the first text is told, and the way back to rc.25 says what rc.25 refuses and what to run.
func TestTheRc26PartNamesTheKeycloakGuideAndTheArchiveButtonWithOnlyWhatIsTrue(t *testing.T) {
	part := rc26Part(t)
	seen := part[strings.Index(part, "### What you will see"):strings.Index(part, "### What is off in this release")]
	for _, w := range []string{"docs/deploy/LOGIN_KEYCLOAK.md", "admin API", "not verified", "Shyntr", "Archive", "stopped", "/work"} {
		if !strings.Contains(seen, w) {
			t.Errorf("What you will see does not say %q", w)
		}
	}
	// the last bullet no longer lists as unmerged what is merged
	for _, stale := range []string{"the archive button of one agent, the Keycloak guide", "the Keycloak guide) is not here"} {
		if strings.Contains(part, stale) {
			t.Errorf("a stale sentence is left: %q", stale)
		}
	}
	for _, f := range []string{"docs/deploy/LOGIN_KEYCLOAK.md"} {
		if b := read(t, f); len(b) == 0 {
			t.Errorf("%s named by the notes is empty", f)
		}
	}
}

func TestTheWayBackToRc25NamesWhatItRefusesAndWhatToRun(t *testing.T) {
	part := rc26Part(t)
	i, j := strings.Index(part, "### Going back to rc.25"), strings.Index(part, "### Known limits")
	if i < 0 || j < i {
		t.Fatal("no going-back part")
	}
	back := part[i:j]
	// P3-1: the five keys rc.25 refuses are named, and they exist
	for _, k := range []string{"console.login_socket", "console.login_settings_file", "console.login_allow_private_issuer", "machines.listen", "machines.registry_file"} {
		found := false
		for _, c := range config.Keys {
			found = found || c.Path == k
		}
		if !found {
			t.Errorf("%s is not a key", k)
		}
		if !strings.Contains(back, "`"+k+"`") {
			t.Errorf("the way back does not name %s", k)
		}
	}
	// P3-2, P3-3, P3-4: reset of rc.26 keeps `linked`, `off` keeps `epoch`; rc.25's own reset (or moving the file aside) is the remedy; the step ends with status
	for _, w := range []string{"keeps `linked`", "`off` leaves", "rc.25's own `cirak console login reset`", "move the file aside", "linked sign-ins are lost", "After the downgrade run `cirak console login status`"} {
		if !strings.Contains(back, w) {
			t.Errorf("the way back does not say %q", w)
		}
	}
	// the commands named exist in the code
	src := goSource(t)
	for _, w := range []string{"cirak console login reset", "cirak console login status"} {
		if !strings.Contains(src, w) {
			t.Errorf("%q is not a command of the code", w)
		}
	}
	// P3-5: oauth list and revoke need --owner, and the flag exists
	if !strings.Contains(part, "`--owner`") || !strings.Contains(src, "--store <file> --owner <name>") {
		t.Error("the notes do not say that oauth list and revoke need --owner")
	}
	// the rc.24 corrections no longer send a person with a linked sign-in to rc.26's reset
	if strings.Contains(part, "Before you go back to rc.25, run `cirak console login reset`, then test") {
		t.Error("the going-back-to-rc.24 text still gives the rc.26 reset as the remedy")
	}
}

// R1430-C (task #2322): #2307 is merged and told, the guide's own words are not contradicted, and FIX-SECOND-SERVE has its mark until its pull request is merged.
func TestTheRc26PartTellsWhatTheRefusedReturnShowsAndKeepsTheMarkOfTheSecondServe(t *testing.T) {
	part := rc26Part(t)
	for _, w := range []string{"A refused return from the sign-in provider says why", "`Reason: id_token`", "nothing of the token", "the status codes are unchanged"} {
		if !strings.Contains(part, w) {
			t.Errorf("the rc.26 part does not say %q", w)
		}
	}
	// the sentence that was true before #2307 is gone from the limits
	if strings.Contains(part, "A failed login shows only a closed word") {
		t.Error("the limit that #2307 ended is still said")
	}
	// KC-GUIDE-2 (#2326): the guide's table says what the page says now (the sentence and `Reason: <word>`): the notes no longer say it is behind, and the guide really has the words
	guide := read(t, "docs/deploy/LOGIN_KEYCLOAK.md")
	if strings.Contains(part, "still describes the page as \"forbidden\"") || strings.Contains(part, "read the `Reason:` line of the page as the word of its first column") {
		t.Error("the notes still say the guide is behind the page")
	}
	if strings.Contains(guide, "| \"forbidden\"") || !strings.Contains(guide, "`Reason: identity`") {
		t.Error("the guide does not say what the page says after #2307")
	}
	if !strings.Contains(part, "`Reason: <word>`") && !strings.Contains(part, "`Reason: id_token`") {
		t.Error("the notes do not say what the page says")
	}
	// the guide's first box is not described with the words it had before the rehearsal
	if strings.Contains(part, "its first box still says no Keycloak container was run") {
		t.Error("the notes describe the guide's first box as it was before #2305")
	}
}

// NOTES-26-2 (task #2334): the mark of FIX-SECOND-SERVE is filled from PR #2324 at its last head (after FIX-2324): what a second start says, what a bare `cirak` on a terminal does, what nobody has to do.
func TestTheRc26PartSaysWhatASecondCirakAndABareCirakDo(t *testing.T) {
	part := rc26Part(t)
	if strings.Contains(part, "FILL AT MERGE") {
		t.Error("the mark of FIX-SECOND-SERVE is still there")
	}
	i := strings.Index(part, "A second `cirak` never takes over")
	if i < 0 {
		t.Fatal("the part does not say that a second cirak never takes over the running Bridge's sockets")
	}
	item := part[i:]
	if j := strings.Index(item, "\n5. "); j > 0 {
		item = item[:j]
	}
	for _, w := range []string{
		"refusing to start: the Bridge is already running on", "nothing was changed", "(or another program listens there)", // the sentence of a second start
		"binds its TCP address first", "with another port", "a process answers on the socket", // the instance check and the probe of every socket
		"only when nobody answers", "start as before", // a stale socket file after a crash or a restart
		"A bare `cirak` typed on a terminal", "starts nothing", "`cirak serve`", "`cirak start`", // the terminal
		"packaged unit", "no terminal", "unchanged", "Nothing to do", // what nobody has to do
		"`cirak console serve`", "the console gate is already running on",
		"shutting down", "wait", "backlog", // the two short windows (P3-3 and P3-5 of #2320)
	} {
		if !strings.Contains(item, w) {
			t.Errorf("the FIX-SECOND-SERVE item does not say %q", w)
		}
	}
	// the commands it names are commands of the code
	src := goSource(t)
	for _, c := range []string{"cirak status", "cirak stop", "cirak start", "cirak serve"} {
		if !strings.Contains(src, c) {
			t.Errorf("%q is not a command of the code", c)
		}
	}
	// it is in "Before you upgrade", where a person who runs the Bridge by hand reads it
	if k := strings.Index(part, "### Before you upgrade"); k < 0 || i < k || i > strings.Index(part, "### What you will see") {
		t.Error("the item is not in Before you upgrade")
	}
}

// NOTES-26-3 (task #2345, #2333 part 3): item 1 counts the three things that change without a key, item 4 does not claim the state directory is checked, the second
// start is told once, and the release text holds no open question, no broken sentence and no wrong count.
func TestTheRc26PartCountsWhatChangesAndToldTheSecondStartOnce(t *testing.T) {
	part := rc26Part(t)
	upgrade := part[strings.Index(part, "### Before you upgrade"):]
	upgrade = upgrade[:strings.Index(upgrade, "### What you will see")]
	one := upgrade[strings.Index(upgrade, "\n1. "):strings.Index(upgrade, "\n2. ")]
	// P2-1: three things, and the third is named with what to type instead
	if strings.Contains(one, "Two things") || !strings.Contains(one, "Three things can still change") || !strings.Contains(one, "a bare `cirak` typed on a terminal") || !strings.Contains(one, "`cirak serve`") {
		t.Errorf("item 1 does not count the bare cirak on a terminal as the third thing: %q", one)
	}
	four := upgrade[strings.Index(upgrade, "\n4. "):strings.Index(upgrade, "\n5. ")]
	// P2-2: the state directory is not checked; two Bridges that share only it are not stopped
	if strings.Contains(four, "or the state directory") {
		t.Error("item 4 says a shared state directory is refused: it is not checked")
	}
	for _, w := range []string{"share only the state directory", "are not stopped by this release", "no instance lock"} {
		if !strings.Contains(four, w) {
			t.Errorf("item 4 does not say %q", w)
		}
	}
	// P3-4: one text of the second start: #2324's own section is gone, item 4 stays
	if n := strings.Count(part, "A second `cirak` never takes over"); n != 1 {
		t.Errorf("the second start is told %d times, want once (item 4)", n)
	}
	if strings.Contains(part, "no lock, state file or socket is touched before it") {
		t.Error("the section of #2324 is still in the part")
	}
	// P3-3: no open question in release text; the edge of the terminal rule is said, with the command to use
	if strings.Contains(part, "maintainer's to confirm") || strings.Contains(part, "stays as built until then") {
		t.Error("the part still holds an open question")
	}
	for _, w := range []string{"`cirak > log 2>&1 &`", "writes the help to the log and exits 0", "start it with `cirak serve`"} {
		if !strings.Contains(four, w) {
			t.Errorf("item 4 does not say the edge %q", w)
		}
	}
	// P3-5: the window after a stop is the worst case, not the rule
	if !strings.Contains(four, "can, not does") {
		t.Error("the window after a stop does not say it is the worst case")
	}
	// P3-1: the way back to rc.25 is two whole sentences and names the right moment
	if strings.Contains(part, "after the upgrade). and then") || !strings.Contains(part, "add them again with a link when you upgrade again). After the downgrade run `cirak console login status`") {
		t.Error("the state-file item of the way back to rc.25 is still the broken sentence")
	}
	// P3-2: the heading counts its bullets
	i := strings.Index(part, "### Going back to rc.24: four corrections")
	if i < 0 {
		t.Fatal("the heading of the rc.24 corrections does not say four")
	}
	sec := part[i+4:]
	if j := strings.Index(sec, "\n### "); j > 0 {
		sec = sec[:j]
	}
	if n := strings.Count(sec, "\n- **"); n != 4 || !strings.Contains(sec, "these four things") {
		t.Errorf("the rc.24 corrections have %d bullets or do not say four in the text", n)
	}
}
