package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/profiles"
)

// ADR-038 A2 HP1: `cirak config check` and `cirak doctor` lines for profiles. Fake tables and a fake state directory only.

func hpCheck(t *testing.T, m map[string]string, read func(string) ([]byte, error), now time.Time) (*report, string) {
	t.Helper()
	var out bytes.Buffer
	rep := &report{out: &out}
	checkProfiles(rep, func(k string) string { return m[k] }, ownerBridge, read, now)
	return rep, out.String()
}

func hpState(t *testing.T) (string, *profiles.Store) {
	t.Helper()
	d, err := os.MkdirTemp("", "hpc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	_ = os.Chmod(d, 0o700)
	return d, &profiles.Store{Dir: filepath.Join(d, "profiles"), Now: func() time.Time { return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC) }}
}

func TestConfigCheckProfilesSocketRules(t *testing.T) {
	d, _ := hpState(t)
	sock := "/run/user/1000/cirak/profiles.sock"
	rep, out := hpCheck(t, map[string]string{"CIRAK_CONSOLE_PROFILES_SOCKET": sock}, nil, time.Now())
	if rep.refused != 1 || !strings.Contains(out, "workspace.state_dir is not") {
		t.Errorf("no state dir: %d %q", rep.refused, out)
	}
	env := map[string]string{"CIRAK_CONSOLE_PROFILES_SOCKET": sock, "CIRAK_WORKSPACE_STATE_DIR": d, "OPENCODE_URL": "http://127.0.0.1:4096"}
	rep, out = hpCheck(t, env, netFor(tcpLine(0, lo4, "0A", ownerBridge), ""), time.Now())
	if rep.refused != 1 || !strings.Contains(out, "same user") || !strings.Contains(out, "console.profiles_socket") {
		t.Errorf("same user: %d %q", rep.refused, out)
	}
	rep, out = hpCheck(t, env, netFor("", ""), time.Now())
	if rep.refused != 1 || !strings.Contains(out, "could not be determined") {
		t.Errorf("undeterminable: %d %q", rep.refused, out)
	}
	rep, out = hpCheck(t, env, netFor(tcpLine(0, lo4, "0A", 1002), ""), time.Now())
	if rep.refused != 0 || rep.warnings != 0 || !strings.Contains(out, "another user") {
		t.Errorf("another user: %d %d %q", rep.refused, rep.warnings, out)
	}
	// nothing configured: no line at all, and no directory created
	rep, out = hpCheck(t, map[string]string{"CIRAK_WORKSPACE_STATE_DIR": d}, nil, time.Now())
	if rep.refused != 0 || rep.warnings != 0 || out != "" {
		t.Errorf("nothing set: %d %d %q", rep.refused, rep.warnings, out)
	}
	if _, err := os.Lstat(filepath.Join(d, "profiles")); err == nil {
		t.Error("a check created the store directory")
	}
	if rep, out = hpCheck(t, nil, nil, time.Now()); out != "" || rep.refused != 0 {
		t.Errorf("no keys: %q", out)
	}
}

func TestConfigCheckWarnsOfExpiringSecretsAt30And7And0DaysWithNoValue(t *testing.T) {
	d, store := hpState(t)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	for name, exp := range map[string]time.Time{"far": now.Add(100 * day), "month": now.Add(29 * day), "week": now.Add(6 * day), "soon": now.Add(2 * time.Hour)} {
		if _, _, err := store.PutSecret("default", name, "CANARY-"+name, false, exp); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := store.PutSecret("default", "noexp", "CANARY-noexp", false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"CIRAK_WORKSPACE_STATE_DIR": d}
	rep, out := hpCheck(t, env, nil, now)
	if rep.warnings != 3 || rep.refused != 0 {
		t.Fatalf("warnings %d: %s", rep.warnings, out)
	}
	for _, want := range []string{"ok       profiles: 1 profile(s), 5 secret(s)", "profile default: secret month expires in 29 day(s)", "profile default: secret week expires in 6 day(s)", "profile default: secret soon expires in 0 day(s)"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "far") || strings.Contains(out, "noexp") || strings.Contains(out, "CANARY") {
		t.Errorf("a line for a secret that does not expire soon, or a value:\n%s", out)
	}
	rep, out = hpCheck(t, env, nil, now.Add(10*day))
	if !strings.Contains(out, "profile default: secret soon expired") || rep.warnings < 3 {
		t.Errorf("an expired secret:\n%s", out)
	}
}

func TestConfigCheckWarnsOfAStoreThatIsNotStrict(t *testing.T) {
	d, store := hpState(t)
	if _, err := store.SetFields("default", 1, profiles.Fields{Description: "x"}); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(filepath.Join(store.Dir, profiles.FileName), 0o644)
	rep, out := hpCheck(t, map[string]string{"CIRAK_WORKSPACE_STATE_DIR": d}, nil, time.Now())
	if rep.warnings != 1 || !strings.Contains(out, "store_unusable") || strings.Contains(out, d) {
		t.Errorf("%d %q", rep.warnings, out)
	}
}
