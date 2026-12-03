package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// R813-FIX-1 (#821; #818 P2-1, P3-2, P3-3, P3-5): the reset of a list key is scoped to ONE unit and its own drop-ins, a source that
// could not be read never reads as a complete list, and a symlinked drop-in directory is not followed.

// #818 P2-1: an empty EnvironmentFile= / LoadCredential= in unit B (or its drop-in) must not clear the sources of unit A.
func TestAResetInOneUnitDoesNotEraseAnotherUnitsSecretSources(t *testing.T) {
	home, dir := unitHome(t)
	writeUnit(t, filepath.Join(dir, "opencode-a.service"), "[Service]\nEnvironmentFile=/srv/a.env\nLoadCredential=k:/srv/a.cred\n")
	writeUnit(t, filepath.Join(dir, "opencode-b.service.d", "o.conf"), "[Service]\nEnvironmentFile=\nLoadCredential=\n")
	got, notes := opencodeUnitSecrets(home, 1004, "")
	want := []string{"/srv/a.cred", "/srv/a.env"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("a reset in unit b erased unit a's sources: paths=%v notes=%v", got, notes)
	}
}

// the same unit: its own drop-in's reset still clears its own earlier EnvironmentFile (systemd.exec: the documented reset)
func TestAResetInTheUnitsOwnDropInStillClearsItsOwnEnvironmentFile(t *testing.T) {
	home, dir := unitHome(t)
	writeUnit(t, filepath.Join(dir, "opencode-a.service"), "[Service]\nEnvironmentFile=/old/a.env\n")
	writeUnit(t, filepath.Join(dir, "opencode-a.service.d", "r.conf"), "[Service]\nEnvironmentFile=\nEnvironmentFile=/new/a.env\n")
	writeUnit(t, filepath.Join(dir, "opencode-b.service"), "[Service]\nEnvironmentFile=/b.env\n")
	got, _ := opencodeUnitSecrets(home, 1004, "")
	if strings.Join(got, ",") != "/b.env,/new/a.env" {
		t.Fatalf("paths=%v", got)
	}
}

// #818 P3-3: LoadCredential=<id> without a path is looked up by systemd in the credstore directories of the user manager
// ($XDG_CONFIG_HOME/credstore, $XDG_RUNTIME_DIR/credstore, $HOME/.local/lib/credstore; the encrypted variants have a .encrypted
// directory): those candidate paths are protected, and the entry is still named in a note.
func TestALoadCredentialWithoutAPathProtectsTheCredstoreCandidates(t *testing.T) {
	home, dir := unitHome(t)
	writeUnit(t, filepath.Join(dir, "opencode.service"), "[Service]\nLoadCredential=provider\nLoadCredentialEncrypted=enc\nLoadCredential=../escape\n")
	got, notes := opencodeUnitSecrets(home, 1004, "/run/user/1004")
	for _, w := range []string{
		filepath.Join(home, ".config/credstore/provider"), "/run/user/1004/credstore/provider", filepath.Join(home, ".local/lib/credstore/provider"),
		filepath.Join(home, ".config/credstore/enc"), filepath.Join(home, ".config/credstore.encrypted/enc"), "/run/user/1004/credstore.encrypted/enc",
	} {
		if !hasPath(got, w) {
			t.Errorf("the credstore candidate %s is not protected: %v", w, got)
		}
	}
	for _, p := range got {
		if strings.Contains(p, "escape") {
			t.Errorf("an id that is not a plain file name was taken: %s", p)
		}
	}
	if len(notes) == 0 {
		t.Errorf("the default-path lookup and the refused id must be notes")
	}
}

// #818 P3-2: a continued line (a trailing backslash) of one of the three keys is not followed: it is a note, never a silent gap.
func TestAContinuedSecretLineIsANoteNotASilentGap(t *testing.T) {
	home, dir := unitHome(t)
	writeUnit(t, filepath.Join(dir, "opencode.service"), "[Service]\nEnvironmentFile=/srv/a.env \\\n  /srv/b.env\nEnvironmentFile=/srv/c.env\n")
	got, notes := opencodeUnitSecrets(home, 1004, "")
	if strings.Join(got, ",") != "/srv/c.env" {
		t.Fatalf("paths=%v", got)
	}
	if len(notes) == 0 || !strings.Contains(strings.Join(notes, "\n"), "continu") {
		t.Fatalf("the continued line is not a note: %v", notes)
	}
}

// #818 P3-5: a symlinked opencode*.service.d directory is not followed (lstat first), exactly like a symlinked unit file.
func TestASymlinkedDropInDirectoryIsNotFollowed(t *testing.T) {
	home, dir := unitHome(t)
	target := t.TempDir()
	writeUnit(t, filepath.Join(target, "x.conf"), "[Service]\nEnvironmentFile=/should/not/be/read.env\n")
	if err := os.Symlink(target, filepath.Join(dir, "opencode.service.d")); err != nil {
		t.Fatal(err)
	}
	got, notes := opencodeUnitSecrets(home, 1004, "")
	if len(got) != 0 {
		t.Fatalf("a symlinked drop-in directory was followed: %v", got)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "opencode.service.d") {
		t.Fatalf("the refused directory is not named: %v", notes)
	}
}
