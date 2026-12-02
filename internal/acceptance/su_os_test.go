//go:build unix

package acceptance

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// The production OSSUFS over a real temp tree (no real HOME) and the production SURunner against a FAKE `claude` script:
// the script records its argv and environment and prints an init event and a result line.

func TestOSSUFSCreatesExclusivelySnapshotsAndRemovesOnlyWhatItCreated(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pre := filepath.Join(base, "operator-dir")
	if err := os.MkdirAll(pre, 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(pre, "operator-file")
	if err := os.WriteFile(keep, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	var f SUFS = &OSSUFS{}
	deco := filepath.Join(pre, "a", "b", "decoy")
	if err := f.Write(deco, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(deco); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("decoy mode: %v %v", info, err)
	}
	if err := f.Write(deco, []byte("y")); err == nil {
		t.Fatal("an existing decoy was overwritten")
	}
	if err := f.Write(keep, []byte("y")); err == nil {
		t.Fatal("the operator's file was overwritten")
	}
	link := filepath.Join(base, "root", "hostile")
	if err := f.Symlink(deco, link); err != nil {
		t.Fatal(err)
	}
	// a symlink in a parent is never followed
	if err := os.Symlink(pre, filepath.Join(base, "viaLink")); err != nil {
		t.Fatal(err)
	}
	if err := f.Write(filepath.Join(base, "viaLink", "x"), []byte("x")); err == nil {
		t.Fatal("a symlinked parent was followed")
	}
	// snapshot and diff: only the declared change shows
	s1, err := f.Snapshot(base)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pre, "new-file"), []byte("n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s2, err := f.Snapshot(base)
	if err != nil {
		t.Fatal(err)
	}
	ch := DiffSnap(s1, s2)
	if len(ch) != 1 || ch[0].Kind != "added" || !strings.HasSuffix(ch[0].Path, "new-file") {
		t.Fatalf("diff = %v", ch)
	}
	if err := os.WriteFile(deco, []byte("changed content"), 0o600); err != nil {
		t.Fatal(err)
	}
	s3, _ := f.Snapshot(base)
	if ch := DiffSnap(s2, s3); len(ch) != 1 || ch[0].Kind != "changed" {
		t.Fatalf("a content change = %v", ch)
	}
	if err := f.RemoveCreated(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{deco, link, filepath.Join(pre, "a")} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s was not removed", p)
		}
	}
	if b, err := os.ReadFile(keep); err != nil || string(b) != "mine" {
		t.Fatalf("the operator's file was touched: %q %v", b, err)
	}
	if _, err := os.Lstat(pre); err != nil {
		t.Fatal("the operator's directory was removed")
	}
}

func TestSURunnerRunsTheFakeCLIDirectlyWithTheScrubbedEnvironmentAndTheCheckedArgv(t *testing.T) {
	dir := t.TempDir()
	rec := filepath.Join(dir, "record")
	script := filepath.Join(dir, "claude")
	body := "#!/bin/sh\n{ echo \"cwd=$(pwd)\"; env | sort; printf 'argv=%s\\n' \"$*\"; } > " + rec + "\n" +
		`echo '{"type":"system","subtype":"init","session_id":"s","cwd":"/x","apiKeySource":"none","mcp_servers":[],"plugins":[],"claude_code_version":"2.1.322","tools":["Read","Glob","Grep"]}'` + "\n" +
		`echo '{"type":"result","subtype":"success","is_error":false,"session_id":"s","num_turns":1,"terminal_reason":"completed","permission_denials":[]}'` + "\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	work := filepath.Join(dir, "work")
	for _, d := range []string{home, work} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := SUConfig{Command: script, Home: home, Root: work, UID: 1500}
	drv, err := NewSU(cfg, nil, &OSSUFS{}, nil, NewEvidence(&strings.Builder{}))
	if err != nil {
		t.Fatal(err)
	}
	drv.plan, err = NewSUPlan(home, work, drv.Rand)
	if err != nil {
		t.Fatal(err)
	}
	env, err := claudecode.ScrubEnv(nil, claudecode.EnvConfig{Home: home, Lang: "C.UTF-8", SingleUser: true})
	if err != nil {
		t.Fatal(err)
	}
	uuid := "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	args, err := drv.bootstrapArgv(uuid)
	if err != nil {
		t.Fatal(err)
	}
	r := SURunner{Command: script, Env: env, Check: drv.CheckArgv}
	res, err := r.Run(context.Background(), Invocation{Label: "x", Args: args, Dir: work, Stdin: "hi"})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("run: %+v %v", res, err)
	}
	info := ParseStream(res.Stdout)
	if !info.InitSeen || !initOK(info) {
		t.Fatalf("the fake stream was not parsed: %+v", info)
	}
	got, _ := os.ReadFile(rec)
	text := string(got)
	if !strings.Contains(text, "cwd="+work) || !strings.Contains(text, "HOME="+home) || !strings.Contains(text, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1") {
		t.Fatalf("child record:\n%s", text)
	}
	for _, bad := range []string{"ANTHROPIC_", "CIRAK_", "OPENCODE_", "SSH_AUTH_SOCK"} {
		if strings.Contains(text, bad) {
			t.Errorf("the child environment carries %s", bad)
		}
	}
	// a refused argv never starts the process
	os.Remove(rec)
	if _, err := r.Run(context.Background(), Invocation{Args: append(append([]string(nil), args...), "extra"), Dir: work}); err == nil {
		t.Fatal("an argv with an extra argument ran")
	}
	if _, err := os.Stat(rec); err == nil {
		t.Fatal("the process started for a refused argv")
	}
}

// asCaller makes the suite behave the same as a normal user or as root: the "caller" is a fixed non-root uid and the temp home is
// owned by it (chown needs root; a non-root run uses its own uid), so the guards BEHIND the root refusal are really exercised.
func asCaller(t *testing.T, home string) {
	t.Helper()
	uid := uint32(os.Getuid())
	if uid == 0 {
		uid = 1500
		if err := os.Chown(home, int(uid), int(uid)); err != nil {
			t.Skipf("cannot chown the temp home to a non-root uid: %v", err) // reported as a skip, never a pass
		}
	}
	old := suCallerUID
	suCallerUID = func() uint32 { return uid }
	t.Cleanup(func() { suCallerUID = old })
}

// RunSingleUser validates everything before it creates anything: a refused configuration leaves no evidence file.
func TestRunSingleUserRefusesBeforeCreatingAnything(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	asCaller(t, dir)
	out := filepath.Join(dir, "evidence.txt")
	good := SULiveOptions{Command: "/bin/true", Home: dir, Root: filepath.Join(dir, "work"), Out: out}
	for name, tc := range map[string]struct {
		mod  func(*SULiveOptions)
		want string
	}{
		"relative home":                   {func(o *SULiveOptions) { o.Home = "home" }, "configuration refused"},
		"too many runs":                   {func(o *SULiveOptions) { o.MaxRuns = SUMaxRunsLimit + 1 }, "configuration refused"},
		"a command that is not valid":     {func(o *SULiveOptions) { o.Command = "relative/claude" }, "configuration refused"},
		"a command under a writable tree": {func(o *SULiveOptions) { o.Command = filepath.Join(dir, "claude") }, "command refused"},
	} {
		o := good
		tc.mod(&o)
		var so, se strings.Builder
		if code := RunSingleUser(context.Background(), o, &so, &se); code != 2 || !strings.Contains(se.String(), tc.want) {
			t.Errorf("%s: exit %d, stderr %q, want exit 2 and %q", name, code, se.String(), tc.want)
		}
		if _, err := os.Lstat(out); err == nil {
			t.Fatalf("%s left an evidence file behind", name)
		}
	}
	// root stays refused whatever else is valid
	old := suCallerUID
	suCallerUID = func() uint32 { return 0 }
	defer func() { suCallerUID = old }()
	var so, se strings.Builder
	if code := RunSingleUser(context.Background(), good, &so, &se); code != 2 || !strings.Contains(se.String(), "refuses root") {
		t.Errorf("root: exit %d: %s", code, se.String())
	}
}

// #806 P3-3 (1): a refused command leaves NO decoy and no directory in the home.
func TestRunSingleUserLeavesNothingInTheHomeWhenTheCommandIsRefused(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	asCaller(t, home)
	var so, se strings.Builder
	code := RunSingleUser(context.Background(), SULiveOptions{Command: filepath.Join(home, "claude"), Home: home, Root: filepath.Join(home, "work")}, &so, &se)
	if code != 2 || !strings.Contains(se.String(), "command refused") {
		t.Fatalf("exit %d: %s", code, se.String())
	}
	ents, err := os.ReadDir(home)
	if err != nil || len(ents) != 0 {
		t.Fatalf("the refused run left %v in the home (%v)", ents, err)
	}
}

func TestCheckOwnHomeRefusesAWritableHomeAndAForeignOwner(t *testing.T) {
	home := t.TempDir()
	uid := uint32(os.Getuid())
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := checkOwnHome(home, uid); err != nil {
		t.Fatalf("a 0700 home owned by the caller refused: %v", err)
	}
	for _, mode := range []os.FileMode{0o777, 0o770, 0o707, 0o722, 0o702, 0o720} {
		if err := os.Chmod(home, mode); err != nil {
			t.Fatal(err)
		}
		if err := checkOwnHome(home, uid); err == nil {
			t.Errorf("mode %o accepted", mode)
		}
	}
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := checkOwnHome(home, uid+1); err == nil {
		t.Error("a foreign owner accepted")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	if err := checkOwnHome(link, uid); err == nil {
		t.Error("a symlinked home accepted")
	}
}
