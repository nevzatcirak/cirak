package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func oauthRun(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var o, e bytes.Buffer
	code := runOAuth(args, &o, &e, func() time.Time { return time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC) })
	return code, o.String(), e.String()
}

func TestOAuthCommandsWorkOnTheStoreAndPrintTheSecretOnce(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(dir, "oauth.json")
	base := []string{"--store", store, "--owner", "operator"}
	code, out, errs := oauthRun(t, append([]string{"client", "--redirect", "https://claude.ai/api/mcp/auth_callback"}, base...)...)
	if code != 0 || !strings.Contains(out, "client id:     cli_") || !strings.Contains(out, "client secret: ccs_") {
		t.Fatalf("client: %d %q %q", code, out, errs)
	}
	secret := out[strings.Index(out, "ccs_"):]
	secret = secret[:strings.IndexAny(secret, "\n ")]
	if b, _ := os.ReadFile(store); strings.Contains(string(b), secret) {
		t.Errorf("the secret is in the store file")
	}
	if code, out, _ := oauthRun(t, append([]string{"list"}, base...)...); code != 0 || out != "" {
		t.Errorf("list of no grants: %d %q", code, out)
	}
	if code, _, _ := oauthRun(t, append(append([]string{"revoke"}, base...), "gnt_nope")...); code != 1 {
		t.Errorf("revoke of an unknown grant: %d", code)
	}
	id := out[strings.Index(out, "cli_"):]
	id = id[:strings.IndexAny(id, "\n ")]
	if code, _, errs := oauthRun(t, append([]string{"client", "--delete", "cli_nope"}, base...)...); code != 1 {
		t.Errorf("delete of an unknown client: %d %q", code, errs)
	}
	if code, out, _ := oauthRun(t, append([]string{"client", "--delete", id}, base...)...); code != 0 || !strings.Contains(out, "deleted") {
		t.Errorf("delete: %d %q", code, out)
	}
	if code, _, _ := oauthRun(t, append([]string{"client", "--redirect", "http://claude.ai/cb"}, base...)...); code != 1 {
		t.Errorf("a plain http redirect: %d", code)
	}
	if code, out, _ := oauthRun(t, append([]string{"unlock"}, base...)...); code != 0 || !strings.Contains(out, "unlocked") {
		t.Errorf("unlock: %d %q", code, out)
	}
}

func TestOAuthCommandsRefuseWhatIsNotAStoreOrNotAUsage(t *testing.T) {
	if code, _, _ := oauthRun(t, "list"); code != 2 {
		t.Errorf("no flags: %d", code)
	}
	if code, _, _ := oauthRun(t, "list", "--store", "relative.json", "--owner", "o"); code != 1 {
		t.Errorf("a relative store path: %d", code)
	}
	if code, _, _ := oauthRun(t, "client", "--store", filepath.Join(t.TempDir(), "x.json"), "--owner", "o"); code == 0 {
		t.Errorf("client without a redirect")
	}
	if code, out, _ := oauthRun(t); code != 0 || !strings.Contains(out, "usage: cirak oauth") {
		t.Errorf("usage: %d %q", code, out)
	}
	if code, _, _ := oauthRun(t, "frobnicate", "--store", "/x", "--owner", "o"); code == 0 {
		t.Errorf("an unknown subcommand")
	}
}
