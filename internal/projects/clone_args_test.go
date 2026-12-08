package projects

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ADR-033 S2 (D55 Q3): the clone argv, the private environment, the credential and helper rules and the config keys of the clone runner.

const helperPath = "/opt/cirak/bin/git-credential-helper"

func shyntr(t *testing.T, repo string) Remote {
	t.Helper()
	r, err := ParseRemote("shyntr/"+repo, []string{"shyntr"})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// The argv of ADR-033 section 5, element by element: a Go slice, no shell, `--` before the URL and the destination, the hardening in the -c list.
func TestCloneArgvIsExactlyTheDocumentedOne(t *testing.T) {
	got := CloneArgv(shyntr(t, "shyntr"), helperPath, "/srv/p/shyntr")
	want := []string{"git",
		"-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
		"-c", "credential.helper=", "-c", "credential.https://github.com/shyntr.helper=" + helperPath, "-c", "credential.useHttpPath=true",
		"-c", "transfer.fsckObjects=true", "-c", "http.followRedirects=false",
		"clone", "--template=", "--no-tags", "--single-branch", "--", "https://github.com/shyntr/shyntr.git", "/srv/p/shyntr"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv\n got %q\nwant %q", got, want)
	}
}

// Without a configured helper the clone is anonymous: the URL-scoped helper pair is absent, the reset `credential.helper=` stays.
func TestCloneArgvWithoutAHelperHasNoScopedHelper(t *testing.T) {
	got := CloneArgv(shyntr(t, "x"), "", "/srv/p/x")
	joined := "\x00" + strings.Join(got, "\x00") + "\x00"
	if !strings.Contains(joined, "\x00credential.helper=\x00") {
		t.Fatalf("the inherited helper list is not reset: %q", got)
	}
	for _, a := range got {
		if strings.HasPrefix(a, "credential.https://") {
			t.Fatalf("a scoped helper without a configured helper: %q", got)
		}
	}
}

// No shell, no credential, the `--` exactly once and right before the built URL, the hardening options present.
func TestCloneArgvHasNoShellNoCredentialAndTheMarker(t *testing.T) {
	rem := shyntr(t, "shyntr")
	got := CloneArgv(rem, helperPath, "/srv/p/shyntr")
	if got[0] != "git" {
		t.Fatalf("argv[0] = %q: the clone is git itself, never a shell", got[0])
	}
	markers := 0
	for i, a := range got {
		switch a {
		case "sh", "bash", "/bin/sh", "/bin/bash", "dash", "env":
			t.Fatalf("a shell or wrapper in argv: %q", got)
		case "--":
			markers++
			if got[i+1] != rem.URL() || got[i+2] != "/srv/p/shyntr" || i+3 != len(got) {
				t.Fatalf("`--` is not immediately before the built URL and the destination: %q", got)
			}
		}
		if strings.Contains(a, "@") || strings.Contains(strings.ToLower(a), "token") || strings.Contains(strings.ToLower(a), "password") {
			t.Fatalf("a credential-like argument: %q", a)
		}
	}
	if markers != 1 {
		t.Fatalf("`--` appears %d times in %q", markers, got)
	}
	for _, need := range []string{"transfer.fsckObjects=true", "http.followRedirects=false", "core.hooksPath=/dev/null", "core.fsmonitor=false", "protocol.allow=never", "protocol.https.allow=always"} {
		found := false
		for _, a := range got {
			found = found || a == need
		}
		if !found {
			t.Errorf("%q is missing from the argv", need)
		}
	}
	if !strings.HasPrefix(got[len(got)-2], "https://github.com/") || !strings.HasSuffix(got[len(got)-2], ".git") {
		t.Errorf("the URL is not the built one: %q", got[len(got)-2])
	}
}

// The URL is built from the validated parts, never from the input: a remote typed with another shape reaches argv only as org/repo.
func TestCloneArgvURLIsBuiltFromTheValidatedParts(t *testing.T) {
	rem, err := ParseRemote("github.com/shyntr/shyntr.git", []string{"shyntr"})
	if err != nil {
		t.Fatal(err)
	}
	got := CloneArgv(rem, "", "/srv/p/shyntr")
	if got[len(got)-2] != "https://github.com/shyntr/shyntr.git" {
		t.Fatalf("url %q", got[len(got)-2])
	}
}

// The environment is a closed list: a private HOME and gitconfig, the system config off, no prompt, no LFS filter, PATH and LC_ALL. Nothing is inherited.
func TestCloneEnvIsPrivateAndClosed(t *testing.T) {
	t.Setenv("GIT_DIR", "/evil")
	t.Setenv("GIT_SSH_COMMAND", "evil")
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid:3128")
	t.Setenv("http_proxy", "http://proxy.invalid:3128")
	t.Setenv("SECRET_CANARY", "CANARY-VALUE")
	t.Setenv("CIRAK_PROJECTS_CREDENTIAL_FILE", "/etc/cirak/cred")
	env := CloneEnv("/priv/home", "/priv/home/gitconfig")
	got := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		got[k] = v
	}
	want := map[string]string{"HOME": "/priv/home", "GIT_CONFIG_GLOBAL": "/priv/home/gitconfig", "GIT_CONFIG_NOSYSTEM": "1", "GIT_TERMINAL_PROMPT": "0",
		"GIT_LFS_SKIP_SMUDGE": "1", "LC_ALL": "C"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok && k != "PATH" {
			t.Errorf("an inherited or unexpected variable %s", k)
		}
	}
	for _, kv := range env {
		l := strings.ToLower(kv)
		if strings.Contains(l, "proxy") || strings.Contains(kv, "CANARY") || strings.Contains(kv, "/etc/cirak") || strings.Contains(kv, "evil") {
			t.Errorf("leaked %q", kv)
		}
	}
	if len(env) != len(got) {
		t.Errorf("duplicate variables in %q", env)
	}
}

// ---- config keys ----------------------------------------------------------------------

func baseEnv() map[string]string {
	return map[string]string{EnvRemoteAllow: "shyntr", EnvCloneRoot: "/srv/projects", EnvRegistryDir: "/var/lib/cirak/projects"}
}

func TestCredentialHelperPathIsConstrainedAtConfigLoad(t *testing.T) {
	for name, p := range map[string]string{
		"space":        "/opt/cirak/my helper",
		"semicolon":    "/opt/cirak/h;id",
		"dollar":       "/opt/cirak/h$IFS",
		"backtick":     "/opt/cirak/h`id`",
		"quote":        "/opt/cirak/h'x",
		"double quote": `/opt/cirak/h"x`,
		"ampersand":    "/opt/cirak/h&x",
		"pipe":         "/opt/cirak/h|x",
		"newline":      "/opt/cirak/h\nx",
		"tilde":        "~/h",
		"backslash":    `/opt/cirak/h\x`,
		"glob":         "/opt/cirak/h*",
		"parens":       "/opt/cirak/h(x)",
		"non-ascii":    "/opt/cirak/hé",
		"relative":     "bin/helper",
		"dotdot":       "/opt/cirak/../h",
		"not clean":    "/opt/cirak//h",
		"empty name":   "/",
	} {
		m := baseEnv()
		m[EnvCredentialFile] = "/etc/cirak/token"
		m[EnvCredentialHelper] = p
		if _, err := FromEnv(envOf(m)); err == nil {
			t.Errorf("%s: %q accepted as a credential helper path", name, p)
		}
	}
	m := baseEnv()
	m[EnvCredentialFile] = "/etc/cirak/token"
	m[EnvCredentialHelper] = helperPath
	c, err := FromEnv(envOf(m))
	if err != nil || c.CredentialHelper != helperPath || c.CredentialFile != "/etc/cirak/token" {
		t.Fatalf("a plain helper path: %+v %v", c, err)
	}
}

// A helper reads a token from a file the Claude deny list must name: so a helper needs projects.credential_file. The reverse stays valid (S1 accepted a
// credential file on its own, and an upgrade must not refuse to start); `config check` then warns that clones are anonymous.
func TestAHelperNeedsTheCredentialFileButNotTheReverse(t *testing.T) {
	m := baseEnv()
	m[EnvCredentialHelper] = helperPath
	if _, err := FromEnv(envOf(m)); err == nil || !strings.Contains(err.Error(), EnvCredentialFile) {
		t.Errorf("a helper without a credential file: %v", err)
	}
	m = baseEnv()
	m[EnvCredentialFile] = "/etc/cirak/token"
	if c, err := FromEnv(envOf(m)); err != nil || c.CredentialFile != "/etc/cirak/token" || c.CredentialHelper != "" {
		t.Errorf("a credential file on its own stays valid: %+v %v", c, err)
	}
	if c, err := FromEnv(envOf(baseEnv())); err != nil || c.CredentialHelper != "" || c.CredentialFile != "" {
		t.Errorf("an anonymous configuration (public repositories) is valid: %+v %v", c, err)
	}
}

func TestCloneBoundsAreValidatedWithDefaults(t *testing.T) {
	c, err := FromEnv(envOf(baseEnv()))
	if err != nil || c.CloneMaxBytes != DefaultCloneMaxBytes || c.CloneTimeout != DefaultCloneTimeoutS*time.Second {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	for _, kv := range [][2]string{{EnvCloneMaxBytes, "1024"}, {EnvCloneMaxBytes, "abc"}, {EnvCloneMaxBytes, "-1"}, {EnvCloneTimeoutS, "5"}, {EnvCloneTimeoutS, "99999"}, {EnvCloneTimeoutS, "x"}} {
		m := baseEnv()
		m[kv[0]] = kv[1]
		if _, err := FromEnv(envOf(m)); err == nil {
			t.Errorf("%s=%s accepted", kv[0], kv[1])
		}
	}
	m := baseEnv()
	m[EnvCloneMaxBytes], m[EnvCloneTimeoutS] = "104857600", "120"
	c, err = FromEnv(envOf(m))
	if err != nil || c.CloneMaxBytes != 104857600 || c.CloneTimeout != 120*time.Second {
		t.Fatalf("explicit bounds: %+v %v", c, err)
	}
}

// ---- credential and helper files: Lstat only ------------------------------------------

func credFiles(t *testing.T) (cred, helper string) {
	t.Helper()
	dir := t.TempDir()
	cred = filepath.Join(dir, "token")
	if err := os.WriteFile(cred, []byte("CRED-CANARY-VALUE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	helper = filepath.Join(dir, "helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{cred, helper} {
		if err := os.Chmod(p, map[string]os.FileMode{cred: 0o600, helper: 0o700}[p]); err != nil {
			t.Fatal(err)
		}
	}
	return cred, helper
}

func TestCheckCredentialAcceptsAPrivateFileAndAnExecutableHelper(t *testing.T) {
	cred, helper := credFiles(t)
	if err := CheckCredential(&Config{CredentialFile: cred, CredentialHelper: helper}); err != nil {
		t.Fatal(err)
	}
	if err := CheckCredential(&Config{}); err != nil {
		t.Fatalf("no credential configured is not an error: %v", err)
	}
}

func TestCheckCredentialRefusesUnsafeFiles(t *testing.T) {
	cred, helper := credFiles(t)
	dir := filepath.Dir(cred)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(cred, link); err != nil {
		t.Fatal(err)
	}
	wide := filepath.Join(dir, "wide")
	if err := os.WriteFile(wide, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(wide, 0o644); err != nil {
		t.Fatal(err)
	}
	gw := filepath.Join(dir, "gw-helper")
	if err := os.WriteFile(gw, []byte("#!/bin/sh\n"), 0o770); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(gw, 0o770); err != nil {
		t.Fatal(err)
	}
	noexec := filepath.Join(dir, "noexec")
	if err := os.WriteFile(noexec, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(noexec, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]Config{
		"credential is a symlink":        {CredentialFile: link, CredentialHelper: helper},
		"credential is world readable":   {CredentialFile: wide, CredentialHelper: helper},
		"credential is missing":          {CredentialFile: filepath.Join(dir, "nope"), CredentialHelper: helper},
		"credential is a directory":      {CredentialFile: dir, CredentialHelper: helper},
		"helper is group writable":       {CredentialFile: cred, CredentialHelper: gw},
		"helper is not executable":       {CredentialFile: cred, CredentialHelper: noexec},
		"helper is missing":              {CredentialFile: cred, CredentialHelper: filepath.Join(dir, "nope")},
		"helper is a symlink":            {CredentialFile: cred, CredentialHelper: link},
		"helper is a directory":          {CredentialFile: cred, CredentialHelper: dir},
		"helper without credential file": {CredentialHelper: helper},
	} {
		c := c
		if err := CheckCredential(&c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// the owner check goes through the hook, so a file of another user is refused too
	old := ownerFn
	ownerFn = func(os.FileInfo) (uint32, bool) { return uint32(os.Geteuid()) + 1, true }
	defer func() { ownerFn = old }()
	if err := CheckCredential(&Config{CredentialFile: cred, CredentialHelper: helper}); err == nil {
		t.Error("a credential file owned by another user was accepted")
	}
}

// Cirak never reads the credential file (ADR-033 section 4: "never by Cirak's own code beyond stat"): the checking code has no open or read call.
func TestCredentialCheckNeverOpensTheFile(t *testing.T) {
	b, err := os.ReadFile("credential.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"os.Open(", "os.OpenFile(", "os.ReadFile(", "ioutil.", "OpenRoot(", "bufio."} {
		if strings.Contains(string(b), bad) {
			t.Errorf("credential.go calls %s: the credential file is only ever Lstat-ed", bad)
		}
	}
}

// ---- clone root ------------------------------------------------------------------------

func TestCheckCloneRootIsLstatedAndOwnerChecked(t *testing.T) {
	base := t.TempDir()
	good := filepath.Join(base, "root")
	if err := os.Mkdir(good, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CheckCloneRoot(good); err != nil {
		t.Fatalf("a private real directory: %v", err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	gw := filepath.Join(base, "gw")
	if err := os.Mkdir(gw, 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(gw, 0o775); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	under := filepath.Join(gw, "under")
	if err := os.Mkdir(under, 0o755); err != nil {
		t.Fatal(err)
	}
	viaLink := filepath.Join(link, "x")
	if err := os.Mkdir(filepath.Join(good, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{"symlink": link, "group writable": gw, "a file": file, "missing": filepath.Join(base, "nope"),
		"a group-writable ancestor": under, "relative": "root", "not clean": good + "/"} {
		if err := CheckCloneRoot(p); err == nil {
			t.Errorf("%s: %q accepted as a clone root", name, p)
		}
	}
	old := ownerFn
	defer func() { ownerFn = old }()
	// a symbolic link owned by anybody but root is refused wherever it stands in the ancestors (the tests run as root, so the owner is presented by the hook)
	ownerFn = func(fi os.FileInfo) (uint32, bool) {
		if fi.Mode()&os.ModeSymlink != 0 {
			return uint32(os.Geteuid()) + 1, true
		}
		return old(fi)
	}
	if err := CheckCloneRoot(viaLink); err == nil {
		t.Error("a user-owned symlink in the ancestors was accepted")
	}
	ownerFn = func(os.FileInfo) (uint32, bool) { return uint32(os.Geteuid()) + 1, true }
	if err := CheckCloneRoot(good); err == nil {
		t.Error("a clone root owned by another user was accepted")
	}
}

// The one symlink exception, shared with the credential checks: a ROOT-owned link (a system layout such as /var -> /private/var) whose target text is clean
// and has no ".." element; anything else is refused, and a loop ends at the cap.
func TestAncestorWalkAcceptsOnlyCleanRootOwnedLinks(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(filepath.Join(real, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	ok := filepath.Join(base, "ok")
	dotdot := filepath.Join(base, "dotdot")
	loop := filepath.Join(base, "loop")
	// the dotdot target is a literal string: filepath.Join would clean the .. away
	for link, target := range map[string]string{ok: real, dotdot: real + "/../real", loop: loop} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	old := ownerFn
	defer func() { ownerFn = old }()
	ownerFn = func(fi os.FileInfo) (uint32, bool) {
		if fi.Mode()&os.ModeSymlink != 0 {
			return 0, true // presented as root-owned
		}
		return old(fi)
	}
	if err := checkAncestors(filepath.Join(ok, "sub")); err != nil {
		t.Errorf("a root-owned link to a clean directory: %v", err)
	}
	if err := checkAncestors(filepath.Join(dotdot, "sub")); err == nil {
		t.Error("a link whose target holds .. was accepted (lexical cleaning would hide a nested link)")
	}
	if err := checkAncestors(filepath.Join(loop, "sub")); err == nil {
		t.Error("a link loop was accepted")
	}
}

// ---- measured against git: the helper scope ---------------------------------------------

// ADR-033 section 4 asks for a helper scoped to https://github.com/<org>/. This runs the real `git credential fill` (offline, no network) with the
// config key CloneArgv produces and a fake helper: the helper answers only for the allowlisted organisation.
func TestScopedHelperAnswersOnlyForTheAllowlistedOrganisation(t *testing.T) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Fatal("git is not installed: this test measures git's own URL matching and must not be skipped")
	}
	dir := t.TempDir()
	helper := filepath.Join(dir, "helper.sh")
	script := "#!/bin/sh\ncase \"$1\" in get) cat >/dev/null; echo username=x-access-token; echo password=FAKE-TOKEN-NOT-A-SECRET;; esac\n"
	if err := os.WriteFile(helper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(helper, 0o755); err != nil {
		t.Fatal(err)
	}
	gitconfig := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(gitconfig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	argv := CloneArgv(shyntr(t, "x"), helper, "/unused")
	var cfgArgs []string
	for i := 1; i+1 < len(argv) && argv[i] == "-c"; i += 2 {
		cfgArgs = append(cfgArgs, "-c", argv[i+1])
	}
	run := func(path string) bool {
		cmd := exec.Command(gitBin, append(cfgArgs, "credential", "fill")...)
		cmd.Env = CloneEnv(dir, gitconfig)
		cmd.Stdin = strings.NewReader("protocol=https\nhost=github.com\npath=" + path + "\n\n")
		out, _ := cmd.CombinedOutput()
		return strings.Contains(string(out), "password=FAKE-TOKEN-NOT-A-SECRET")
	}
	if !run("shyntr/shyntr.git") {
		t.Fatal("the helper was not used for the allowlisted organisation: the scoped key does not match")
	}
	for _, other := range []string{"shyntr2/x.git", "other/x.git", "shyntr.evil/x.git", "Shyntr/x.git"} {
		if run(other) {
			t.Errorf("the helper answered for %s", other)
		}
	}
}
