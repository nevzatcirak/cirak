package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 A2 HP3 (D92 item 1). Option A: the wrapper in the container reads /run/secrets/claude_oauth_token and sets CLAUDE_CODE_OAUTH_TOKEN in the Claude child's
// environment only. Option B: the profile's `claude_credentials` seeds the workspace's claude directory (0600), removed with the workspace. `default` carries no Claude
// auth until the live checks (SecretsGate stays false as well). Tests against the fake daemon and the real wrapper in this process; no live system.

const claudeTok = "sk-ant-oat01-CANARY0123456789abcdefghij_-NEVER-SEEN"

func claudeTemplates(t *testing.T, pin string) *workspace.Templates {
	t.Helper()
	body := `"version":1,"image":"` + image + `","harnesses":["claudecode"],"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20},"toolchain":{"source":"image"},"apps":{"claude_cli":true,"agent":true,"volume":"` + pin + `"}`
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"claude-ws":{` + body + `,"profile":"claude-p"},"claude-d":{` + body + `},"claude-ctok":{` + body + `,"profile":"cred-p"},"untrusted":{` + body + `,"profile":"claude-p"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

type claudeRig struct {
	*execRig
	src *fakeProfiles
}

func claudeProfile(secrets ...string) workspace.ProfileData {
	d := workspace.ProfileData{Name: "claude-p", Version: 2}
	for _, n := range secrets {
		d.Secrets = append(d.Secrets, workspace.ProfileSecret{Name: n, Expires: time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)})
	}
	return d
}

// newClaudeRig builds the rig; the workspace is not created (create does that), so a test can change the store first.
func newClaudeRig(t *testing.T, mod func(*ProfilesConfig), pre func(*fakeProfiles)) *claudeRig {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the wrapper runs real processes: Linux only")
	}
	src := &fakeProfiles{profiles: map[string]workspace.ProfileData{"default": {Name: "default", Version: 1}, "claude-p": claudeProfile("claude_oauth_token"),
		"cred-p": {Name: "cred-p", Version: 1, Secrets: []workspace.ProfileSecret{{Name: "claude_credentials"}}}},
		values: map[string]string{"claude-p/claude_oauth_token": claudeTok + "\n", "default/claude_oauth_token": claudeTok, "claude-p/claude_credentials": credJSON, "cred-p/claude_credentials": credJSON, "default/claude_credentials": credJSON}}
	if pre != nil {
		pre(src)
	}
	pc := &ProfilesConfig{Source: src, SecretsGate: true}
	if mod != nil {
		mod(pc)
	}
	tree := goodTree()
	dir := t.TempDir()
	r := newRig(t, func(c *Config) {
		c.StateDir = dir
		c.Templates = claudeTemplates(t, digestOf(t, tree))
		c.AppsDir = appsDir
		c.AppsFS = func(string) fs.FS { return tree }
		c.FS.(*fakeFS).dirTree(appsDir, FileInfo{Mode: os.ModeDir | 0o755, UID: 1000, GID: 1000})
		c.ClaudeRunMax = 60 * time.Second
		c.ClaudeReapWitness = func(context.Context, workspace.ID) (bool, error) { return true, nil }
		c.Profiles = pc
		c.Now = func() time.Time { return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC) }
	})
	r.fs.files[dir] = FileInfo{Mode: os.ModeDir | 0o700, UID: 1000, GID: 1000}
	for _, d := range []string{"work/sub", "claude", "profile/secrets"} { // the files of the profile are written for real, so the real wrapper can read them
		if err := os.MkdirAll(filepath.Join(dir, string(wsA), d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return &claudeRig{execRig: &execRig{rig: r, dir: dir}, src: src}
}

const credJSON = `{"claudeAiOauth":{"accessToken":"` + claudeTok + `"}}`

func (c *claudeRig) create(tpl string) error {
	_, err := c.p.Create(context.Background(), workspace.Spec{ID: wsA, Template: tpl, Root: "/srv/work/proj"})
	return err
}

func (c *claudeRig) mustStart(t *testing.T, tpl string) {
	t.Helper()
	if err := c.create(tpl); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := c.p.Start(context.Background(), wsA); err != nil {
		t.Fatalf("start: %v", err)
	}
}

// run runs the helper claude through the spawner and returns the one stream-json line it printed.
func (c *claudeRig) run(t *testing.T) map[string]any {
	t.Helper()
	c.d.ClaudeMode = "claude-token"
	ch, err := c.spawner(t).Start(c.spec())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, _ = ch.WriteStdin([]byte("prompt"))
	_ = ch.CloseStdin()
	out, _ := io.ReadAll(ch.Stdout())
	ch.Wait()
	var m map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(out), &m); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	return m
}

func (c *claudeRig) noValueAnywhere(t *testing.T) {
	t.Helper()
	for _, q := range c.d.Requests() {
		if bytes.Contains(q.Body, []byte(claudeTok)) || strings.Contains(q.Path+q.Query, claudeTok) {
			t.Fatalf("a request to the daemon carries the token: %s %s", q.Method, q.Path)
		}
	}
	raw, _ := json.Marshal(c.d.Containers)
	if bytes.Contains(raw, []byte(claudeTok)) {
		t.Error("a container as the daemon holds it carries the token")
	}
	for _, e := range os.Environ() {
		if strings.Contains(e, claudeTok) {
			t.Fatal("the Bridge's own environment holds the token")
		}
	}
}

// ---- option A --------------------------------------------------------------------------------------------------------------------------------------------

func TestOptionAThePathIsInTheExecBodyAndTheTokenIsInTheClaudeChildOnly(t *testing.T) {
	c := newClaudeRig(t, nil, nil)
	c.mustStart(t, "claude-ws")
	got := c.run(t)
	if got["seen"] != claudeTok || got["n"] != float64(1) { // the file had a trailing newline: one line, trimmed
		t.Fatalf("the child saw %v", got)
	}
	bodies := c.execBodies()
	if len(bodies) != 1 {
		t.Fatalf("%d exec bodies", len(bodies))
	}
	b := bodies[0]
	want := []string{WrapperPath, "run", "--deadline-seconds", "60", "--claude-token-file", "/run/secrets/claude_oauth_token", "--", ClaudePath}
	cmd := strs(b["Cmd"])
	if len(cmd) < len(want) || strings.Join(cmd[:len(want)], " ") != strings.Join(want, " ") {
		t.Errorf("Cmd %v", cmd)
	}
	for _, kv := range strs(b["Env"]) {
		if strings.HasPrefix(kv, "CLAUDE_CODE_OAUTH_TOKEN") {
			t.Errorf("the exec Env carries the variable: %q", kv)
		}
	}
	c.noValueAnywhere(t)
	// the file is bound read-only, and it is the one HP2 rendered (0600, the Bridge's)
	ms := mountsOf(t, c.rig)
	if m := mountAt(ms, "/run/secrets/claude_oauth_token"); m == nil || m["ReadOnly"] != true {
		t.Errorf("mount %v", m)
	}
	if fi, err := os.Stat(filepath.Join(c.dir, string(wsA), "profile", "secrets", "claude_oauth_token")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the token file: %v %v", fi, err)
	}
}

func TestAWorkspaceWithoutATokenGetsTheExecBodyOfToday(t *testing.T) {
	c := newClaudeRig(t, nil, nil)
	c.mustStart(t, "claude-d") // the default profile: no secret
	got := c.run(t)
	if got["seen"] != "" || got["n"] != float64(0) {
		t.Fatalf("the child saw %v", got)
	}
	cmd := strs(c.execBodies()[0]["Cmd"])
	for _, a := range cmd {
		if a == "--claude-token-file" {
			t.Errorf("the flag is in a run that has no token: %v", cmd)
		}
	}
}

func TestTheSpecMayNotCarryTheTokenVariable(t *testing.T) {
	c := newClaudeRig(t, nil, nil)
	c.mustStart(t, "claude-ws")
	_, err := c.spawner(t).Start(c.spec("CLAUDE_CODE_OAUTH_TOKEN=" + claudeTok))
	if err == nil {
		t.Fatal("a Spec with the variable was mapped")
	}
	if n := len(c.execBodies()); n != 0 {
		t.Errorf("%d execs were created", n)
	}
	c.noValueAnywhere(t)
}

func TestARunIsRefusedWhenTheTokenIsExpiredOrGoneAndNothingIsExecuted(t *testing.T) {
	for name, tc := range map[string]struct {
		mod    func(*fakeProfiles)
		reason string
	}{
		"expired": {func(f *fakeProfiles) {
			p := claudeProfile("claude_oauth_token")
			p.Secrets[0].Expires = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
			f.profiles["claude-p"] = p
		}, workspace.ReasonSecretExpired},
		"gone":    {func(f *fakeProfiles) { f.profiles["claude-p"] = claudeProfile() }, workspace.ReasonSecretMissing},
		"profile": {func(f *fakeProfiles) { delete(f.profiles, "claude-p") }, workspace.ReasonProfileMissing},
	} {
		c := newClaudeRig(t, nil, nil)
		c.mustStart(t, "claude-ws")
		tc.mod(c.src)
		_, err := c.p.ClaudeSpawner(wsA)
		var we *workspace.Error
		if !errors.As(err, &we) || we.Reason != tc.reason {
			t.Errorf("%s: %v", name, err)
		}
		if len(c.execBodies()) != 0 {
			t.Errorf("%s: an exec was created", name)
		}
	}
}

// D92 item 1: the default profile carries no Claude authentication until the live checks; the switch is off.
func TestTheDefaultProfileCarriesNoClaudeAuthUntilTheSwitchIsOn(t *testing.T) {
	for _, secret := range []string{"claude_oauth_token", "claude_credentials"} {
		pre := func(f *fakeProfiles) {
			f.profiles["default"] = workspace.ProfileData{Name: "default", Version: 3, Secrets: []workspace.ProfileSecret{{Name: secret}}}
		}
		c := newClaudeRig(t, nil, pre)
		wantErr(t, c.create("claude-d"), workspace.CodeForbidden, workspace.ReasonClaudeAuthDefault)
		if len(c.d.Requests()) != 0 || len(c.st.recs) != 0 {
			t.Errorf("%s: something was made", secret)
		}
		on := newClaudeRig(t, func(pc *ProfilesConfig) { pc.ClaudeAuthDefault = true }, pre)
		if err := on.create("claude-d"); err != nil {
			t.Errorf("%s: with the switch on: %v", secret, err)
		}
		// the switch is not the gate: a closed gate still refuses any secret
		closed := newClaudeRig(t, func(pc *ProfilesConfig) { pc.ClaudeAuthDefault, pc.SecretsGate = true, false }, pre)
		wantErr(t, closed.create("claude-d"), workspace.CodeForbidden, workspace.ReasonProfileSecrets)
	}
}

func TestBothClaudeCredentialsInOneProfileAreRefused(t *testing.T) {
	c := newClaudeRig(t, nil, func(f *fakeProfiles) {
		f.profiles["claude-p"] = claudeProfile("claude_credentials", "claude_oauth_token")
	})
	var we *workspace.Error
	if err := c.create("claude-ws"); !errors.As(err, &we) || we.Reason != workspace.ReasonProfileInvalid {
		t.Errorf("%v", err)
	}
	if len(c.d.Requests()) != 0 {
		t.Error("the daemon was touched")
	}
}

// ---- option B --------------------------------------------------------------------------------------------------------------------------------------------

func TestOptionBSeedsTheClaudeDirectoryAtMode0600AndBindsNothing(t *testing.T) {
	c := newClaudeRig(t, nil, nil)
	c.mustStart(t, "claude-ctok")
	path := filepath.Join(c.dir, string(wsA), "claude", ".credentials.json")
	b, err := os.ReadFile(path)
	if err != nil || string(b) != credJSON {
		t.Fatalf("the seed: %q %v", b, err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	// it lives inside the workspace's own directory, so the removal of `<state>/<id>` at delete (W6, tested in delete_test.go) removes it
	if !strings.HasPrefix(path, filepath.Join(c.dir, string(wsA))+"/") {
		t.Errorf("the seed is outside the workspace directory: %s", path)
	}
	for _, m := range mountsOf(t, c.rig) {
		if tgt, _ := m["Target"].(string); strings.Contains(tgt, "claude_credentials") || strings.Contains(m["Source"].(string), "claude_credentials") {
			t.Errorf("the login is bound as a secret file: %v", m)
		}
	}
	rec := c.st.recs[wsA]
	if rec.Profile != "cred-p" || len(rec.ProfileFiles) != 1 || rec.ProfileFiles[0] != "claude_credentials" {
		t.Errorf("record %+v", rec)
	}
	// a run under option B has no token flag
	c.run(t)
	for _, a := range strs(c.execBodies()[0]["Cmd"]) {
		if a == "--claude-token-file" {
			t.Error("option B run carries the token flag")
		}
	}
	c.noValueAnywhere(t)
}

func TestOptionBWithTheGroupShapeIsGroupWritableAndOtherwiseNot(t *testing.T) {
	c := newClaudeRig(t, func(pc *ProfilesConfig) { pc.SecretGroup = true }, nil)
	c.fs.groups = map[string]uint32{"cirak-wsx": 2000}
	if err := c.create("claude-ctok"); err != nil {
		t.Fatal(err)
	}
	fi := c.fs.files[filepath.Join(c.dir, string(wsA), "claude", ".credentials.json")]
	if fi.Mode.Perm() != 0o660 || fi.GID != 2000 {
		t.Errorf("group shape: %v %d", fi.Mode.Perm(), fi.GID)
	}
}

// The CLI may refresh its login: a restart never writes the seed again over it, but it still refuses an expired or gone login.
func TestOptionBRestartKeepsTheLoginTheCliMayHaveRefreshedAndStillChecksIt(t *testing.T) {
	c := newClaudeRig(t, nil, nil)
	c.mustStart(t, "claude-ctok")
	path := filepath.Join(c.dir, string(wsA), "claude", ".credentials.json")
	if err := os.WriteFile(path, []byte(`{"refreshed":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.p.Start(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != `{"refreshed":true}` {
		t.Errorf("the restart rewrote the login: %q", b)
	}
	c.src.profiles["cred-p"] = workspace.ProfileData{Name: "cred-p", Version: 2, Secrets: []workspace.ProfileSecret{{Name: "claude_credentials", Expires: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}}}
	wantErr(t, c.p.Start(context.Background(), wsA), workspace.CodeForbidden, workspace.ReasonSecretExpired)
	c.src.profiles["cred-p"] = workspace.ProfileData{Name: "cred-p", Version: 3}
	wantErr(t, c.p.Start(context.Background(), wsA), workspace.CodeForbidden, workspace.ReasonSecretMissing)
}

// ---- nothing else reads or logs it ----------------------------------------------------------------------------------------------------------------------------

func TestTheTokenIsReadByTheProviderOnlyInTheRender(t *testing.T) {
	for _, f := range []string{"claude.go", "provider.go"} {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), ".OpenSecret(") {
			t.Errorf("%s reads a secret", f)
		}
	}
}

// A profile that came to hold both Claude credentials after the workspace was made refuses the restart too.
func TestARestartIsRefusedWhenTheProfileNowHoldsBothClaudeCredentials(t *testing.T) {
	c := newClaudeRig(t, nil, nil)
	c.mustStart(t, "claude-ws")
	p := claudeProfile("claude_credentials", "claude_oauth_token")
	p.Version = 3
	c.src.profiles["claude-p"] = p
	var we *workspace.Error
	if err := c.p.Start(context.Background(), wsA); !errors.As(err, &we) || we.Reason != workspace.ReasonProfileInvalid {
		t.Errorf("%v", err)
	}
}

// C P3-3: the seed is made only where no file is: a file (or a link, or a second name of a file) already at the path is refused, never truncated and kept at its old mode or owner.
func TestOptionBRefusesToSeedOverAFileThatIsAlreadyThere(t *testing.T) {
	c := newClaudeRig(t, nil, nil)
	path := filepath.Join(c.dir, string(wsA), "claude", ".credentials.json")
	other := filepath.Join(t.TempDir(), "other")
	if err := os.WriteFile(other, []byte("not-the-seed"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, setup := range map[string]func() error{
		"a file with a loose mode": func() error { return os.WriteFile(path, []byte("old"), 0o644) },
		"a link":                   func() error { return os.Symlink(other, path) },
		"a second name":            func() error { return os.Link(other, path) },
	} {
		_ = os.Remove(path)
		if err := setup(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var we *workspace.Error
		if err := c.create("claude-ctok"); !errors.As(err, &we) {
			t.Errorf("%s: create answered %v", name, err)
		}
		if b, _ := os.ReadFile(other); string(b) != "not-the-seed" {
			t.Errorf("%s: the other name was written: %q", name, b)
		}
		if b, err := os.ReadFile(path); err == nil && strings.Contains(string(b), claudeTok) {
			t.Errorf("%s: the login was written over what was there", name)
		}
		delete(c.st.recs, wsA)
	}
}

// F-RENDERFILES (review #1548 P2-1): with the group shape the seed branch of renderFiles used to return after the seed, so a secret that sorts after claude_credentials was never
// written while its mount was planned. Every file of the profile is rendered, whatever sorts after the seed.
func TestOptionBWithTheGroupShapeStillRendersTheSecretsThatSortAfterTheSeed(t *testing.T) {
	c := newClaudeRig(t, func(pc *ProfilesConfig) { pc.SecretGroup = true }, func(s *fakeProfiles) {
		s.profiles["cred-p"] = workspace.ProfileData{Name: "cred-p", Version: 1, Secrets: []workspace.ProfileSecret{{Name: "claude_credentials"}, {Name: "zz_other"}}}
		s.values["cred-p/zz_other"] = "other-value-12345"
	})
	c.fs.groups = map[string]uint32{"cirak-wsx": 2000}
	if err := c.create("claude-ctok"); err != nil {
		t.Fatal(err)
	}
	seed := filepath.Join(c.dir, string(wsA), "claude", ".credentials.json")
	if fi := c.fs.files[seed]; fi.Mode.Perm() != 0o660 || fi.GID != 2000 {
		t.Errorf("the seed: %v %d", fi.Mode.Perm(), fi.GID)
	}
	later := filepath.Join(c.dir, string(wsA), "profile", "secrets", "zz_other")
	if b, err := os.ReadFile(later); err != nil || string(b) != "other-value-12345" {
		t.Fatalf("the secret after the seed was not rendered: %q %v", b, err)
	}
	if fi := c.fs.files[later]; fi.Mode.Perm() != 0o640 || fi.GID != 2000 {
		t.Errorf("the later secret's shape: %v %d", fi.Mode.Perm(), fi.GID)
	}
	if got := c.st.recs[wsA].ProfileFiles; len(got) != 2 || got[0] != "claude_credentials" || got[1] != "zz_other" {
		t.Errorf("record files %v", got)
	}
}

// Review #1565 P3-1 (task #1568): when the seed of option B cannot be given the workspace group (the CLI in the container could not write it), the create is refused as
// workspace_ownership, closed, and the secrets that sort after the seed are not rendered either; dropping the check would leave a seed the CLI cannot refresh, unseen.
func TestOptionBWithTheGroupShapeRefusesWhenTheSeedCannotBeGivenTheGroup(t *testing.T) {
	c := newClaudeRig(t, func(pc *ProfilesConfig) { pc.SecretGroup = true }, func(s *fakeProfiles) {
		s.profiles["cred-p"] = workspace.ProfileData{Name: "cred-p", Version: 1, Secrets: []workspace.ProfileSecret{{Name: "claude_credentials"}, {Name: "zz_other"}}}
		s.values["cred-p/zz_other"] = "other-value-12345"
	})
	c.fs.groups = map[string]uint32{"cirak-wsx": 2000}
	seed := filepath.Join(c.dir, string(wsA), "claude", ".credentials.json")
	c.fs.chownErr = map[string]error{seed: errors.New("operation not permitted")}
	wantErr(t, c.create("claude-ctok"), workspace.CodeForbidden, workspace.ReasonOwnership)
	if _, err := os.Stat(filepath.Join(c.dir, string(wsA), "profile", "secrets", "zz_other")); err == nil {
		t.Error("a secret after the refused seed was rendered")
	}
	// what the refusal leaves (review #1579 P3-5): the seed written before the chown failed stays in the workspace's own state directory, as the Bridge's, 0600 (never
	// group-readable, since the group was not given), and is removed with the workspace's state by whoever deletes the refused create's directory; it is not sent anywhere.
	b, err := os.ReadFile(seed)
	if err != nil {
		t.Fatalf("the refused seed: %v", err)
	}
	if fi, err := os.Stat(seed); err != nil || fi.Mode().Perm()&0o077 != 0 || c.fs.files[seed].GID == 2000 || len(b) == 0 {
		t.Errorf("the refused seed's shape: %v %v gid %d (%d bytes)", fi, err, c.fs.files[seed].GID, len(b))
	}
	c.noValueAnywhere(t)
}
