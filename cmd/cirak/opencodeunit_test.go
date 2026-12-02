package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// R3-LIVE (#809 R3-2, security): the OpenCode user service's own EnvironmentFile and credential sources (a provider key) are read
// from the caller's unit files (read-only, fixed paths under ~/.config/systemd/user) and protected by the inline deny rules, so the
// operator does not have to know to list them.

func unitHome(t *testing.T) (home, dir string) {
	t.Helper()
	home = t.TempDir()
	dir = filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return home, dir
}

func writeUnit(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTheOpenCodeUnitSecretsAreReadFromTheUnitAndItsDropIns(t *testing.T) {
	home, dir := unitHome(t)
	writeUnit(t, filepath.Join(dir, "opencode.service"), "[Service]\nExecStart=/usr/bin/opencode serve\n# EnvironmentFile=%h/commented\nEnvironmentFile=-%h/.config/opencode-unit.env\n")
	writeUnit(t, filepath.Join(dir, "opencode.service.d", "10-keys.conf"), "[Service]\nEnvironmentFile=%h/.config/opencode.env\nLoadCredential=provider:%h/.secrets/provider.key\nLoadCredentialEncrypted=enc:/opt/creds/enc.cred\n; EnvironmentFile=/nope\n")
	writeUnit(t, filepath.Join(dir, "opencode.service.d", "20-more.conf"), "[Service]\nEnvironmentFile=/srv/oc/extra.env\n")
	writeUnit(t, filepath.Join(dir, "other.service"), "[Service]\nEnvironmentFile=/should/not/appear\n")
	writeUnit(t, filepath.Join(dir, "opencode-web.service.d", "x.conf"), "[Service]\nEnvironmentFile=%E/web.env\nEnvironmentFile=%S/state.env\n")
	got, notes := opencodeUnitSecrets(home, 1004, "/run/user/1004")
	want := []string{
		filepath.Join(home, ".config/opencode-unit.env"), filepath.Join(home, ".config/opencode.env"), filepath.Join(home, ".secrets/provider.key"),
		"/opt/creds/enc.cred", "/srv/oc/extra.env", filepath.Join(home, ".config/web.env"), filepath.Join(home, ".local/state/state.env"),
	}
	if strings.Join(sortedCopy(got), "\n") != strings.Join(sortedCopy(want), "\n") {
		t.Fatalf("paths\n got  %v\n want %v\n notes %v", got, want, notes)
	}
	for _, p := range got {
		if strings.Contains(p, "should/not/appear") || strings.Contains(p, "commented") || strings.Contains(p, "/nope") {
			t.Errorf("a path of another unit or a comment was taken: %s", p)
		}
	}
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func TestTheOpenCodeUnitParserFollowsSystemdResetsAndRefusesWhatItCannotRead(t *testing.T) {
	home, dir := unitHome(t)
	// an empty assignment resets the list (systemd): the earlier path is no longer a source
	writeUnit(t, filepath.Join(dir, "opencode.service"), "[Service]\nEnvironmentFile=/old/path.env\n")
	writeUnit(t, filepath.Join(dir, "opencode.service.d", "reset.conf"), "[Service]\nEnvironmentFile=\nEnvironmentFile=/new/path.env\n")
	got, _ := opencodeUnitSecrets(home, 1004, "")
	if len(got) != 1 || got[0] != "/new/path.env" {
		t.Fatalf("after a reset: %v", got)
	}
	// an unresolved specifier, a relative path, a glob and a quote are NOT taken, and each is a note (never silently dropped)
	writeUnit(t, filepath.Join(dir, "opencode.service.d", "bad.conf"), "[Service]\nEnvironmentFile=%x/odd.env\nEnvironmentFile=relative.env\nEnvironmentFile=/glob/*.env\nEnvironmentFile=/q\"uote.env\nEnvironmentFile=%t/rt.env\n")
	got, notes := opencodeUnitSecrets(home, 1004, "")
	for _, p := range got {
		if strings.Contains(p, "odd.env") || p == "relative.env" || strings.Contains(p, "*") || strings.Contains(p, `"`) || strings.HasSuffix(p, "rt.env") {
			t.Errorf("an unusable path was taken: %s", p)
		}
	}
	if len(notes) < 5 {
		t.Fatalf("each unusable path must be a note: %v", notes)
	}
	// a symlinked unit file, an oversized file and a non-regular file are ignored with a note
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "opencode-link.service")); err != nil {
		t.Fatal(err)
	}
	writeUnit(t, filepath.Join(dir, "opencode-big.service"), "[Service]\nEnvironmentFile=/big/one.env\n"+strings.Repeat("#x\n", 40000))
	got, notes = opencodeUnitSecrets(home, 1004, "")
	for _, p := range got {
		if strings.Contains(p, "passwd") || strings.Contains(p, "/big/one.env") {
			t.Errorf("a symlinked or oversized unit was read: %s", p)
		}
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "opencode-link.service") || !strings.Contains(joined, "opencode-big.service") {
		t.Fatalf("the ignored units are not named in the notes: %v", notes)
	}
}

// The effective deny list (the start, config check, doctor and init) carries the unit's secret sources, in both spellings of a path.
func TestTheDenyListCarriesTheOpenCodeUnitSecretSources(t *testing.T) {
	home, dir := unitHome(t)
	writeUnit(t, filepath.Join(dir, "opencode.service.d", "k.conf"), "[Service]\nEnvironmentFile=%h/.config/opencode.env\n")
	list := claudeDenyList(func(string) string { return "" }, func(string) string { return "" }, home, filepath.Join(home, "cirak.json"))
	if !hasPath(list, filepath.Join(home, ".config/opencode.env")) {
		t.Fatalf("the deny list lacks the unit's EnvironmentFile: %v", list)
	}
}

// init --claude records the unit's secret sources in the config it writes and says so; no "add by hand" note remains.
func TestInitClaudeRecordsTheOpenCodeUnitEnvironmentFileInDenyPaths(t *testing.T) {
	c := newClaudeIH(t, goodSpec())
	home := filepath.Join(c.base, "home")
	writeUnit(t, filepath.Join(home, ".config", "systemd", "user", "opencode.service.d", "key.conf"), "[Service]\nEnvironmentFile=%h/.config/opencode.env\nLoadCredential=k:%h/.secrets/provider.key\n")
	if code := c.init(c.yesArgs("--claude")...); code != 0 {
		t.Fatalf("exit %d:\n%s", code, c.all())
	}
	out := c.out.String()
	if !strings.Contains(out, "deny_paths: 2 OpenCode unit secret source(s)") || strings.Contains(out, "must be added to harness.claude.deny_paths by hand") {
		t.Fatalf("the summary:\n%s", out)
	}
	deny := c.claudeKeys(t).EnvForm("harness.claude.deny_paths")
	for _, want := range []string{filepath.Join(home, ".config/opencode.env"), filepath.Join(home, ".secrets/provider.key")} {
		if !strings.Contains(deny, want) {
			t.Errorf("deny_paths lacks %s: %q", want, deny)
		}
	}
}
