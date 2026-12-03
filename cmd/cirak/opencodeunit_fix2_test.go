package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// R813-FIX-2 (#826; #825 P2-1, P3-1; #824 P3-1, P3-2): comment lines never start or continue a continuation (systemd.syntax: a
// comment block inside a continuation is ignored and the continuation goes on), an even run of backslashes is not a continuation,
// the top-level service.d drop-in is read, and an empty LoadCredential= is not a reset.

// #825 P2-1: `# note \` followed by a secret line must NOT swallow the secret line (it did, silently, at c08a609).
func TestACommentLineEndingInABackslashSwallowsNothing(t *testing.T) {
	home, dir := unitHome(t)
	writeUnit(t, filepath.Join(dir, "opencode.service"), "[Service]\n# note \\\nEnvironmentFile=/srv/secret.env\n; other \\\nEnvironmentFile=/srv/second.env\n")
	got, notes := opencodeUnitSecrets(home, 1004, "")
	if strings.Join(got, ",") != "/srv/second.env,/srv/secret.env" || len(notes) != 0 {
		t.Fatalf("paths=%v notes=%v", got, notes)
	}
}

// a comment block INSIDE a continuation is dropped and the continuation goes on: the joined line is still a continued line, so it
// is a note, never a silent gap
func TestACommentInsideAContinuationIsDroppedAndTheContinuedLineIsANote(t *testing.T) {
	home, dir := unitHome(t)
	writeUnit(t, filepath.Join(dir, "opencode.service"), "[Service]\nEnvironmentFile=/srv/a.env \\\n# comment\n; another\n /srv/b.env\nEnvironmentFile=/srv/c.env\n")
	got, notes := opencodeUnitSecrets(home, 1004, "")
	if strings.Join(got, ",") != "/srv/c.env" {
		t.Fatalf("paths=%v", got)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "continu") {
		t.Fatalf("the continued line is not a note: %v", notes)
	}
}

// an even run of trailing backslashes is an escaped backslash, not a continuation: the next line stays its own line
func TestAnEvenRunOfTrailingBackslashesIsNotAContinuation(t *testing.T) {
	home, dir := unitHome(t)
	writeUnit(t, filepath.Join(dir, "opencode.service"), "[Service]\nEnvironmentFile=/srv/x.env \\\\\nEnvironmentFile=/srv/y.env\n")
	got, notes := opencodeUnitSecrets(home, 1004, "")
	if !hasPath(got, "/srv/y.env") {
		t.Fatalf("the line after an even backslash run was swallowed: paths=%v notes=%v", got, notes)
	}
}

// #825 P3-1: the top-level per-type drop-in applies to every service: it is read like an opencode*.service.d drop-in
func TestTheTopLevelServiceDropInIsRead(t *testing.T) {
	home, dir := unitHome(t)
	writeUnit(t, filepath.Join(dir, "service.d", "10-all.conf"), "[Service]\nEnvironmentFile=/srv/top.env\n")
	writeUnit(t, filepath.Join(dir, "other.service.d", "x.conf"), "[Service]\nEnvironmentFile=/not/this.env\n")
	got, _ := opencodeUnitSecrets(home, 1004, "")
	if strings.Join(got, ",") != "/srv/top.env" {
		t.Fatalf("paths=%v", got)
	}
}

// #824 P3-2: an empty LoadCredential= is NOT a reset (not documented): the earlier source stays protected
func TestAnEmptyLoadCredentialIsNotAReset(t *testing.T) {
	home, dir := unitHome(t)
	writeUnit(t, filepath.Join(dir, "opencode.service"), "[Service]\nLoadCredential=k:/srv/c\n")
	writeUnit(t, filepath.Join(dir, "opencode.service.d", "r.conf"), "[Service]\nLoadCredential=\nLoadCredentialEncrypted=\n")
	got, _ := opencodeUnitSecrets(home, 1004, "")
	if strings.Join(got, ",") != "/srv/c" {
		t.Fatalf("an empty LoadCredential= erased a source: %v", got)
	}
}

// #825 P3-2: a path-less LoadCredential=<id> whose credstore candidates WERE protected is informational, not a skipped source: the
// scan separates the two, and config check warns for the second kind only.
func TestInformationalNotesAreNotSkippedSources(t *testing.T) {
	home, dir := unitHome(t)
	writeUnit(t, filepath.Join(dir, "opencode.service"), "[Service]\nLoadCredential=provider\n")
	r := scanOpenCodeUnits(unitEnv{home: home, uid: 1004, runtimeDir: "/run/user/1004"})
	if len(r.Skipped) != 0 || len(r.Info) != 1 || len(r.Paths) == 0 {
		t.Fatalf("scan: %+v", r)
	}
	writeUnit(t, filepath.Join(dir, "opencode.service.d", "g.conf"), "[Service]\nEnvironmentFile=/glob/*.env\n")
	r = scanOpenCodeUnits(unitEnv{home: home, uid: 1004, runtimeDir: "/run/user/1004"})
	if len(r.Skipped) != 1 {
		t.Fatalf("a glob is a skipped source: %+v", r)
	}
}

func TestDoctorStaysQuietForAHandledCredstoreEntryAndWarnsForASkippedSource(t *testing.T) {
	c := newCSCheck(t)
	unit := filepath.Join(c.f.home, ".config", "systemd", "user", "opencode.service")
	writeUnit(t, unit, "[Service]\nLoadCredential=provider\n")
	n, out := c.run()
	if n != 0 || strings.Contains(out, "INCOMPLETE") {
		t.Fatalf("a handled credstore entry must not read as INCOMPLETE:\n%s", out)
	}
	writeUnit(t, unit, "[Service]\nLoadCredential=provider\nEnvironmentFile=/srv/*.env\n")
	if n, out = c.run(); n != 0 || !strings.Contains(out, "INCOMPLETE") {
		t.Fatalf("a skipped source must warn:\n%s", out)
	}
}

// #825 P3-3: %E, %S and %C follow XDG_CONFIG_HOME / XDG_STATE_HOME / XDG_CACHE_HOME (systemd.unit: used if set, ~/.config etc.
// otherwise), and the units under $XDG_CONFIG_HOME/systemd/user are scanned too.
func TestTheSpecifiersAndTheUnitDirectoryFollowTheXDGDirectories(t *testing.T) {
	home := t.TempDir()
	xdg := filepath.Join(t.TempDir(), "cfg")
	writeUnit(t, filepath.Join(xdg, "systemd", "user", "opencode.service"), "[Service]\nEnvironmentFile=%E/web.env\nEnvironmentFile=%S/st.env\nEnvironmentFile=%C/ca.env\n")
	getenv := func(k string) string {
		return map[string]string{"XDG_CONFIG_HOME": xdg, "XDG_STATE_HOME": "/x/state", "XDG_CACHE_HOME": "/x/cache", "XDG_RUNTIME_DIR": "/run/user/1004"}[k]
	}
	r := scanOpenCodeUnits(unitEnvFrom(home, 1004, getenv))
	want := []string{filepath.Join(xdg, "web.env"), "/x/state/st.env", "/x/cache/ca.env"}
	for _, w := range want {
		if !hasPath(r.Paths, w) {
			t.Errorf("%s not taken: paths=%v skipped=%v", w, r.Paths, r.Skipped)
		}
	}
	// a relative or unclean XDG value is ignored: the default under home applies
	r = scanOpenCodeUnits(unitEnvFrom(home, 1004, func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return "relative/cfg"
		}
		return ""
	}))
	if len(r.Paths) != 0 {
		t.Errorf("a relative XDG_CONFIG_HOME was honoured: %v", r.Paths)
	}
}
