package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 A2 HP2 (D90, D92): the profile render against the fake daemon. The acceptance of A2 section 5: the daemon sees only read-only binds and no value in Env, Cmd or
// Labels; a missing profile and an expired secret are closed refusals; a render with no secret changes nothing; untrusted + secret is refused (D92.3).

const canarySecret = "CANARY-ghp_0123456789abcdefghij-NEVER-SEEN"

type fakeProfiles struct {
	mu       sync.Mutex
	profiles map[string]workspace.ProfileData
	values   map[string]string // "profile/secret"
	opens    []string
	err      error
}

func (f *fakeProfiles) Profile(_ context.Context, name string) (workspace.ProfileData, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return workspace.ProfileData{}, f.err
	}
	p, ok := f.profiles[name]
	if !ok {
		return workspace.ProfileData{}, workspace.ErrProfileNotFound
	}
	return p, nil
}

func (f *fakeProfiles) OpenSecret(_ context.Context, profile, secret string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opens = append(f.opens, profile+"/"+secret)
	v, ok := f.values[profile+"/"+secret]
	if !ok {
		return nil, errors.New("no such secret")
	}
	return io.NopCloser(strings.NewReader(v)), nil
}

type wrote struct {
	data []byte
	perm os.FileMode
}

// sink is the fake of WriteFile and ReadFile: it records what was written and tells the fake file system a file exists, as a real write would.
type sink struct {
	mu    sync.Mutex
	files map[string]wrote
	fs    *fakeFS
	fail  string // a path suffix whose write fails
}

func (s *sink) write(path string, data []byte, perm os.FileMode) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != "" && strings.HasSuffix(path, s.fail) {
		return errors.New("disk full")
	}
	s.files[path] = wrote{append([]byte(nil), data...), perm}
	s.fs.files[path] = FileInfo{Mode: perm, UID: 1000, GID: 1000, Nlink: 1}
	return nil
}

func (s *sink) read(path string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w, ok := s.files[path]; ok {
		return append([]byte(nil), w.data...), nil
	}
	if _, ok := s.fs.files[path]; ok {
		return nil, nil // an empty file the provider made
	}
	return nil, os.ErrNotExist
}

const tplHead = `"version":1,"image":"` + image + `","harnesses":["claudecode"],"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}`

var profTemplates = `{"formatVersion":2,"templates":{
"dev":{` + tplHead + `,"profile":"team-a"},
"plain":{` + tplHead + `},
"untrusted":{` + tplHead + `,"profile":"team-a"},
"ghost":{` + tplHead + `,"profile":"nope"},
"nosecret":{` + tplHead + `,"profile":"ident"},
"emptyp":{` + tplHead + `,"profile":"empty-p"},
"ocdev":{` + tplHead + `,"profile":"oc"},
"ocnokey":{` + tplHead + `,"profile":"oc-nokey"},
"ocbad":{` + tplHead + `,"profile":"oc-bad"},
"ocmissing":{` + tplHead + `,"profile":"oc-missing"}}}`

type profRig struct {
	*rig
	src  *fakeProfiles
	sink *sink
	pc   *ProfilesConfig
}

func teamA() workspace.ProfileData {
	return workspace.ProfileData{Name: "team-a", Version: 4, Model: "claude-opus-5-5", GitName: "Cirak Worker", GitEmail: "worker@users.noreply.github.com",
		Secrets: []workspace.ProfileSecret{{Name: "github_token", Expires: time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)}, {Name: "other_key"}}}
}

func newProfRig(t *testing.T, mod func(*ProfilesConfig)) *profRig {
	t.Helper()
	src := &fakeProfiles{profiles: map[string]workspace.ProfileData{
		"default":    {Name: "default", Version: 1},
		"team-a":     teamA(),
		"ident":      {Name: "ident", Version: 2, GitName: "Cirak Worker", GitEmail: "worker@users.noreply.github.com"},
		"empty-p":    {Name: "empty-p", Version: 1},
		"oc":         ocProfile(),
		"oc-nokey":   {Name: "oc-nokey", Version: 3, OpenCode: ocBodyNoKey},
		"oc-bad":     {Name: "oc-bad", Version: 2, OpenCode: `{"permission":{"bash":"allow"}}`},
		"oc-missing": {Name: "oc-missing", Version: 2, OpenCode: ocBodyWithKey, Secrets: []workspace.ProfileSecret{{Name: "other_key"}}},
	}, values: map[string]string{"team-a/github_token": canarySecret, "team-a/other_key": "second-value-777", "oc/acme_key": ocKey, "oc-missing/other_key": "x-1"}}
	pr := &profRig{src: src}
	pr.pc = &ProfilesConfig{Source: src, SecretsGate: true}
	if mod != nil {
		mod(pr.pc)
	}
	r := newRig(t, func(c *Config) {
		ts, err := workspace.ParseTemplates([]byte(profTemplates))
		if err != nil {
			t.Fatal(err)
		}
		c.Templates = ts
		c.Now = func() time.Time { return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC) }
		pr.pc.WriteFile, pr.pc.ReadFile = nil, nil // set below once the file system exists
		c.Profiles = pr.pc
	})
	pr.rig = r
	pr.sink = &sink{files: map[string]wrote{}, fs: r.fs}
	r.p.cfg.Profiles.WriteFile, r.p.cfg.Profiles.ReadFile = pr.sink.write, pr.sink.read
	return pr
}

func (pr *profRig) create(t *testing.T, tpl string) (workspace.Workspace, error) {
	t.Helper()
	return pr.p.Create(context.Background(), workspace.Spec{ID: wsA, Root: "/srv/work/proj", Template: tpl})
}

func mountsOf(t *testing.T, r *rig) []map[string]any {
	t.Helper()
	c := r.d.Containers["cirak-ws-"+string(wsA)]
	if c == nil {
		t.Fatal("no container")
	}
	hc, _ := c.Body["HostConfig"].(map[string]any)
	var out []map[string]any
	for _, m := range hc["Mounts"].([]any) {
		out = append(out, m.(map[string]any))
	}
	return out
}

func mountAt(ms []map[string]any, target string) map[string]any {
	for _, m := range ms {
		if m["Target"] == target {
			return m
		}
	}
	return nil
}

// ---- the render -----------------------------------------------------------------------------------------------------------------------------------------------

func TestAProfileWithSecretsIsBoundReadOnlyAndNeverReachesTheDaemonAsAValue(t *testing.T) {
	pr := newProfRig(t, nil)
	if _, err := pr.create(t, "dev"); err != nil {
		t.Fatal(err)
	}
	dir := state + "/" + string(wsA) + "/profile"
	ms := mountsOf(t, pr.rig)
	for _, name := range []string{"github_token", "other_key"} {
		m := mountAt(ms, "/run/secrets/"+name)
		if m == nil || m["Type"] != "bind" || m["ReadOnly"] != true || m["Source"] != dir+"/secrets/"+name {
			t.Errorf("secret %s: %v", name, m)
		}
	}
	if g := mountAt(ms, "/home/ws/.gitconfig"); g == nil || g["ReadOnly"] != true || g["Source"] != dir+"/gitconfig" {
		t.Errorf("gitconfig mount: %v", g)
	}
	// every mount that is new is read-only, and every source is inside the workspace's own directory and not in work/ or claude/
	for _, m := range ms {
		tgt, _ := m["Target"].(string)
		if strings.HasPrefix(tgt, "/run/secrets/") || tgt == "/home/ws/.gitconfig" {
			if m["ReadOnly"] != true {
				t.Errorf("a profile mount is writable: %v", m)
			}
			if !SecretInside(state, wsA, m["Source"].(string)) {
				t.Errorf("a profile mount source is outside the workspace directory: %v", m)
			}
		}
	}
	// the value is in the workspace's private file and nowhere else the Bridge sent
	if w := pr.sink.files[dir+"/secrets/github_token"]; string(w.data) != canarySecret || w.perm != 0o600 {
		t.Errorf("the secret file: %q %v", w.data, w.perm)
	}
	for _, q := range pr.d.Requests() {
		if bytes.Contains(q.Body, []byte(canarySecret)) || strings.Contains(q.Path+q.Query, canarySecret) || bytes.Contains(q.Body, []byte("second-value-777")) {
			t.Fatalf("a request to the daemon carries a value: %s %s", q.Method, q.Path)
		}
	}
	c := pr.d.Containers["cirak-ws-"+string(wsA)]
	raw, _ := json.Marshal(c)
	if bytes.Contains(raw, []byte(canarySecret)) {
		t.Error("the container as the daemon holds it carries a value")
	}
	// no Env, no Cmd, no secret in a label, and the Bridge's own environment holds none
	if !reflect.DeepEqual(strs(c.Body["Env"]), CacheEnv()) { // HOME-CACHE: the closed cache list, never a value of a secret or of the host
		t.Errorf("the create body's Env is not the cache list: %v", c.Body["Env"])
	}
	if _, has := c.Body["Cmd"]; has {
		t.Errorf("the create body has a Cmd: %v", c.Body["Cmd"])
	}
	for k, v := range c.Labels {
		if strings.Contains(k+v, "ghp_") {
			t.Errorf("label %s", k)
		}
	}
	for _, e := range os.Environ() {
		if strings.Contains(e, canarySecret) {
			t.Fatal("the Bridge's environment holds a value")
		}
	}
	if pr.d.Count("POST", "/exec") != 0 {
		t.Error("an exec was created at create")
	}
}

func TestTheGitIdentityIsARenderedReadOnlyFileOfTheDedicatedGroup(t *testing.T) {
	pr := newProfRig(t, nil)
	if _, err := pr.create(t, "dev"); err != nil {
		t.Fatal(err)
	}
	p := state + "/" + string(wsA) + "/profile/gitconfig"
	w, ok := pr.sink.files[p]
	if !ok || !strings.Contains(string(w.data), "name = \"Cirak Worker\"") || !strings.Contains(string(w.data), "email = \"worker@users.noreply.github.com\"") || strings.Contains(string(w.data), canarySecret) {
		t.Fatalf("gitconfig: %q", w.data)
	}
	fi := pr.fs.files[p]
	if fi.Mode.Perm() != 0o640 || !fi.Access.Equal(FileACL(tCont, false)) {
		t.Errorf("gitconfig mode %v list %+v", fi.Mode.Perm(), fi.Access)
	}
	if !strings.HasPrefix(string(w.data), "[user]\n") {
		t.Errorf("a gitconfig that is only the user section: %q", w.data)
	}
}

func TestTheSecretFilesHaveTheShapeTheConfigurationNamesAndNeitherIsAssumed(t *testing.T) {
	for _, group := range []bool{false, true} {
		pr := newProfRig(t, func(c *ProfilesConfig) { c.SecretGroup = group })
		if _, err := pr.create(t, "dev"); err != nil {
			t.Fatal(err)
		}
		p := state + "/" + string(wsA) + "/profile/secrets/github_token"
		fi := pr.fs.files[p]
		if group && (fi.Mode.Perm() != 0o640 || !fi.Access.Equal(FileACL(tCont, false))) {
			t.Errorf("daemon shape: %v %+v", fi.Mode.Perm(), fi.Access)
		}
		if !group && (fi.Mode.Perm() != 0o600 || len(fi.Access) != 0) {
			t.Errorf("plain shape: %v %+v", fi.Mode.Perm(), fi.Access)
		}
		// the directory that holds them is the Bridge's own, which the daemon may only search (0710, exactly its --x entry), never a group's
		d := pr.fs.files[state+"/"+string(wsA)+"/profile/secrets"]
		if d.Mode.Perm() != 0o710 || !d.Access.Equal(TraverseACL(1005)) {
			t.Errorf("secrets directory %v %+v", d.Mode.Perm(), d.Access)
		}
	}
}

func TestTheModelIsWrittenIntoThePinnedSettingsAndAPinnedKeyWins(t *testing.T) {
	pr := newProfRig(t, nil)
	if _, err := pr.create(t, "dev"); err != nil {
		t.Fatal(err)
	}
	p := state + "/" + string(wsA) + "/claude/settings.json"
	var doc map[string]any
	if err := json.Unmarshal(pr.sink.files[p].data, &doc); err != nil || doc["model"] != "claude-opus-5-5" || len(doc) != 1 {
		t.Fatalf("settings %q %v", pr.sink.files[p].data, err)
	}
	if fi := pr.fs.files[p]; fi.Mode.Perm() != 0o640 || !fi.Access.Equal(FileACL(tCont, false)) {
		t.Errorf("the pinned file changed shape: %v %+v", fi.Mode.Perm(), fi.Access)
	}
	// a pinned value stays, and a pinned document is never widened (no other key is added, none removed)
	pr2 := newProfRig(t, nil)
	pr2.sink.files[state+"/"+string(wsA)+"/claude/settings.json"] = wrote{[]byte(`{"model":"pinned-model","permissions":{"deny":["Bash"]}}`), 0o640}
	pr2.fs.files[state+"/"+string(wsA)+"/claude/settings.json"] = FileInfo{Mode: 0o640, UID: 1000, GID: 1000, Nlink: 1, Access: FileACL(tCont, false)}
	if _, err := pr2.create(t, "dev"); err != nil {
		t.Fatal(err)
	}
	var doc2 map[string]any
	_ = json.Unmarshal(pr2.sink.files[state+"/"+string(wsA)+"/claude/settings.json"].data, &doc2)
	if doc2["model"] != "pinned-model" || doc2["permissions"] == nil || len(doc2) != 2 {
		t.Errorf("the pinned document changed: %v", doc2)
	}
	// a pinned file that is not a JSON object is not touched: the create is refused as a bad profile render
	pr3 := newProfRig(t, nil)
	pr3.sink.files[state+"/"+string(wsA)+"/claude/settings.json"] = wrote{[]byte(`[1,2]`), 0o640}
	pr3.fs.files[state+"/"+string(wsA)+"/claude/settings.json"] = FileInfo{Mode: 0o640, UID: 1000, GID: 1000, Nlink: 1, Access: FileACL(tCont, false)}
	if _, err := pr3.create(t, "dev"); err == nil {
		t.Error("a pinned file that is not an object was written over")
	}
}

func TestTheRecordHoldsTheProfileTheVersionAndTheBoundNamesAndNoValue(t *testing.T) {
	pr := newProfRig(t, nil)
	if _, err := pr.create(t, "dev"); err != nil {
		t.Fatal(err)
	}
	rec := pr.st.recs[wsA]
	if rec.Profile != "team-a" || rec.ProfileVersion != 4 || !reflect.DeepEqual(rec.ProfileFiles, []string{"gitconfig", "github_token", "other_key"}) {
		t.Errorf("record %+v", rec)
	}
	raw, _ := json.Marshal(rec)
	if bytes.Contains(raw, []byte(canarySecret)) {
		t.Error("the record holds a value")
	}
}

// ---- refusals (all before the daemon is touched) -----------------------------------------------------------------------------------------------------------

func TestAnUntrustedTemplateIsRefusedAProfileWithASecret(t *testing.T) {
	pr := newProfRig(t, nil)
	_, err := pr.create(t, "untrusted")
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonProfileUntrusted)
	if n := len(pr.d.Requests()); n != 0 {
		t.Errorf("the daemon was touched %d times", n)
	}
	if len(pr.st.recs) != 0 || len(pr.sink.files) != 0 || len(pr.src.opens) != 0 {
		t.Errorf("something was made: %v %v %v", pr.st.recs, pr.sink.files, pr.src.opens)
	}
	// the same profile without a secret is allowed for it
	pr2 := newProfRig(t, func(c *ProfilesConfig) {})
	pr2.src.profiles["team-a"] = workspace.ProfileData{Name: "team-a", Version: 2, Model: "claude-opus-5-5"}
	if _, err := pr2.create(t, "untrusted"); err != nil {
		t.Errorf("untrusted with a profile that holds no secret: %v", err)
	}
	// and a template that is not named untrusted is not the untrusted one
	if _, err := newProfRig(t, nil).create(t, "dev"); err != nil {
		t.Errorf("dev: %v", err)
	}
}

func TestAMissingProfileIsAClosedRefusalBeforeTheDaemon(t *testing.T) {
	pr := newProfRig(t, nil)
	_, err := pr.create(t, "ghost")
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonProfileMissing)
	if len(pr.d.Requests()) != 0 || len(pr.st.recs) != 0 {
		t.Error("a half-start")
	}
	// no profile store at all: a named profile cannot exist
	r := newRig(t, func(c *Config) {
		ts, _ := workspace.ParseTemplates([]byte(profTemplates))
		c.Templates = ts
	})
	_, err = r.p.Create(context.Background(), workspace.Spec{ID: wsA, Root: "/srv/work/proj", Template: "dev"})
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonProfileMissing)
	if len(r.d.Requests()) != 0 {
		t.Error("the daemon was touched")
	}
}

func TestAnExpiredSecretIsAClosedRefusal(t *testing.T) {
	pr := newProfRig(t, nil)
	p := teamA()
	p.Secrets[0].Expires = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC) // the moment of the clock: not after it
	pr.src.profiles["team-a"] = p
	_, err := pr.create(t, "dev")
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonSecretExpired)
	if len(pr.d.Requests()) != 0 || len(pr.sink.files) != 0 {
		t.Error("something was made")
	}
	p.Secrets[0].Expires = time.Date(2026, 12, 21, 12, 0, 1, 0, time.UTC)
	pr.src.profiles["team-a"] = p
	if _, err := pr.create(t, "dev"); err != nil {
		t.Errorf("a secret that has a second left: %v", err)
	}
}

func TestAProfileWithASecretIsRefusedWhileTheGateOfTheRecordIsClosed(t *testing.T) {
	pr := newProfRig(t, func(c *ProfilesConfig) { c.SecretsGate = false })
	_, err := pr.create(t, "dev")
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonProfileSecrets)
	if len(pr.d.Requests()) != 0 || len(pr.src.opens) != 0 {
		t.Error("something was made or read")
	}
	// a profile with no secret is unaffected by the gate
	pr2 := newProfRig(t, func(c *ProfilesConfig) { c.SecretsGate = false })
	if _, err := pr2.create(t, "nosecret"); err != nil {
		t.Errorf("a profile with no secret: %v", err)
	}
}

func TestWhatTheRenderDoesNotAcceptIsRefusedBeforeTheDaemon(t *testing.T) {
	bad := map[string]func(p *workspace.ProfileData){
		"model with a quote":     func(p *workspace.ProfileData) { p.Model = `x"y` },
		"model with a newline":   func(p *workspace.ProfileData) { p.Model = "a\nb" },
		"name with a quote":      func(p *workspace.ProfileData) { p.GitName = `A "B"` },
		"name with a newline":    func(p *workspace.ProfileData) { p.GitName = "A\n[credential]\n\thelper = x" },
		"name with a backslash":  func(p *workspace.ProfileData) { p.GitName = `A\B` },
		"email with a newline":   func(p *workspace.ProfileData) { p.GitEmail = "a@b.example\n[x]" },
		"email without an at":    func(p *workspace.ProfileData) { p.GitEmail = "nobody" },
		"secret path":            func(p *workspace.ProfileData) { p.Secrets[0].Name = "../x" },
		"secret upper":           func(p *workspace.ProfileData) { p.Secrets[0].Name = "Token" },
		"secret named opencode":  func(p *workspace.ProfileData) { p.Secrets[0].Name = "opencode"; p.Secrets[1].Name = "zzz" },
		"secret named gitconfig": func(p *workspace.ProfileData) { p.Secrets[0].Name = "gitconfig" },
		"duplicate secret":       func(p *workspace.ProfileData) { p.Secrets[1].Name = p.Secrets[0].Name },
		"unsorted secrets":       func(p *workspace.ProfileData) { p.Secrets[0].Name, p.Secrets[1].Name = "zz", "aa" },
		"17 secrets":             func(p *workspace.ProfileData) { p.Secrets = manySecrets(17) },
		"version zero":           func(p *workspace.ProfileData) { p.Version = 0 },
	}
	for name, mod := range bad {
		pr := newProfRig(t, nil)
		p := teamA()
		mod(&p)
		pr.src.profiles["team-a"] = p
		_, err := pr.create(t, "dev")
		var we *workspace.Error
		if !errors.As(err, &we) || we.Reason != workspace.ReasonProfileInvalid {
			t.Errorf("%s: %v", name, err)
		}
		if len(pr.d.Requests()) != 0 || len(pr.sink.files) != 0 {
			t.Errorf("%s: something was made", name)
		}
	}
}

func manySecrets(n int) []workspace.ProfileSecret {
	var out []workspace.ProfileSecret
	for i := 0; i < n; i++ {
		out = append(out, workspace.ProfileSecret{Name: "k" + string(rune('a'+i))})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func TestAFailedWriteLeavesAFailedRecordAndNoMount(t *testing.T) {
	pr := newProfRig(t, nil)
	pr.sink.fail = "other_key"
	if _, err := pr.create(t, "dev"); err == nil {
		t.Fatal("a failed write was ignored")
	}
	if rec := pr.st.recs[wsA]; rec.Status != workspace.StatusFailed {
		t.Errorf("record %+v", rec)
	}
	if pr.d.Count("POST", "/containers/create") != 0 {
		t.Error("a container was made from a half render")
	}
}

// ---- nothing changes without a profile ---------------------------------------------------------------------------------------------------------------------

func TestARenderWithNoSecretIsByteIdenticalToToday(t *testing.T) {
	plain := newRig(t, func(c *Config) {
		ts, _ := workspace.ParseTemplates([]byte(profTemplates))
		c.Templates = ts
	})
	if _, err := plain.p.Create(context.Background(), workspace.Spec{ID: wsA, Root: "/srv/work/proj", Template: "plain"}); err != nil {
		t.Fatal(err)
	}
	for _, tpl := range []string{"plain", "emptyp"} {
		pr := newProfRig(t, nil)
		if _, err := pr.create(t, tpl); err != nil {
			t.Fatalf("%s: %v", tpl, err)
		}
		a, _ := json.Marshal(plain.d.Containers["cirak-ws-"+string(wsA)].Body)
		b, _ := json.Marshal(pr.d.Containers["cirak-ws-"+string(wsA)].Body)
		if !bytes.Equal(a, b) {
			t.Errorf("%s: the create body changed:\n%s\n%s", tpl, a, b)
		}
		var sa, sb []string
		for _, q := range plain.d.Requests() {
			sa = append(sa, q.Method+" "+q.Path)
		}
		for _, q := range pr.d.Requests() {
			sb = append(sb, q.Method+" "+q.Path)
		}
		if !reflect.DeepEqual(sa, sb) {
			t.Errorf("%s: the requests changed:\n%v\n%v", tpl, sa, sb)
		}
		if len(pr.sink.files) != 0 {
			t.Errorf("%s: files were written for an empty profile: %v", tpl, pr.sink.files)
		}
	}
	// a format 1 file has no profile at all: nothing is recorded
	r := newRig(t, nil)
	if _, err := r.p.Create(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if rec := r.st.recs[wsA]; rec.Profile != "" || rec.ProfileVersion != 0 || len(rec.ProfileFiles) != 0 {
		t.Errorf("a format 1 workspace records a profile: %+v", rec)
	}
}

func TestAnEmptyProfileStillRecordsItsNameAndVersionForTheStaleMarker(t *testing.T) {
	pr := newProfRig(t, nil)
	if _, err := pr.create(t, "plain"); err != nil {
		t.Fatal(err)
	}
	if rec := pr.st.recs[wsA]; rec.Profile != "default" || rec.ProfileVersion != 1 || len(rec.ProfileFiles) != 0 {
		t.Errorf("record %+v", rec)
	}
	// a store that has no `default` yet is the empty default
	pr2 := newProfRig(t, nil)
	delete(pr2.src.profiles, "default")
	if _, err := pr2.create(t, "plain"); err != nil {
		t.Fatalf("no default in the store: %v", err)
	}
}

// ---- restart: the render again, the stale marker ---------------------------------------------------------------------------------------------------------

func TestARestartRendersTheCurrentValuesAndClearsTheStaleMarker(t *testing.T) {
	ctx := context.Background()
	pr := newProfRig(t, nil)
	if _, err := pr.create(t, "dev"); err != nil {
		t.Fatal(err)
	}
	p := teamA()
	p.Version = 5
	pr.src.profiles["team-a"] = p
	pr.src.values["team-a/github_token"] = "REPLACED-" + canarySecret
	if rec := pr.st.recs[wsA]; !workspace.ProfileStale(rec.ProfileVersion, 5) {
		t.Fatal("a raised version is not stale")
	}
	if err := pr.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	f := pr.sink.files[state+"/"+string(wsA)+"/profile/secrets/github_token"]
	if string(f.data) != "REPLACED-"+canarySecret {
		t.Errorf("the secret was not re-rendered: %q", f.data)
	}
	if rec := pr.st.recs[wsA]; rec.ProfileVersion != 5 || workspace.ProfileStale(rec.ProfileVersion, 5) {
		t.Errorf("record after the restart %+v", rec)
	}
	for _, q := range pr.d.Requests() {
		if bytes.Contains(q.Body, []byte(canarySecret)) {
			t.Fatalf("a request holds a value: %s %s", q.Method, q.Path)
		}
	}
}

func TestARestartThatNeedsANewMountKeepsTheWorkspaceStale(t *testing.T) {
	ctx := context.Background()
	pr := newProfRig(t, nil)
	if _, err := pr.create(t, "dev"); err != nil {
		t.Fatal(err)
	}
	p := teamA()
	p.Version = 5
	p.Secrets = append(p.Secrets, workspace.ProfileSecret{Name: "zz_new"})
	pr.src.profiles["team-a"] = p
	pr.src.values["team-a/zz_new"] = "new-value-1"
	if err := pr.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if rec := pr.st.recs[wsA]; rec.ProfileVersion != 4 || !workspace.ProfileStale(rec.ProfileVersion, 5) {
		t.Errorf("a workspace that cannot hold the new file is no longer stale: %+v", rec)
	}
	if _, ok := pr.sink.files[state+"/"+string(wsA)+"/profile/secrets/zz_new"]; ok {
		t.Error("a file was rendered that no mount holds")
	}
	// a model the pinned settings do not have (a pinned value wins) also keeps it stale
	pr2 := newProfRig(t, nil)
	if _, err := pr2.create(t, "dev"); err != nil {
		t.Fatal(err)
	}
	q := teamA()
	q.Version, q.Model = 5, "claude-sonnet-5-5"
	pr2.src.profiles["team-a"] = q
	if err := pr2.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if rec := pr2.st.recs[wsA]; rec.ProfileVersion != 4 {
		t.Errorf("a model change that cannot be applied cleared the marker: %+v", rec)
	}
}

func TestARestartIsRefusedWhenASecretItNeedsIsExpiredOrGone(t *testing.T) {
	ctx := context.Background()
	for name, mod := range map[string]func(p *workspace.ProfileData){
		"expired": func(p *workspace.ProfileData) { p.Secrets[0].Expires = time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC) },
		"deleted": func(p *workspace.ProfileData) { p.Secrets = p.Secrets[1:] },
	} {
		pr := newProfRig(t, nil)
		if _, err := pr.create(t, "dev"); err != nil {
			t.Fatal(err)
		}
		p := teamA()
		p.Version = 5
		mod(&p)
		pr.src.profiles["team-a"] = p
		starts := pr.d.Count("POST", "/start")
		err := pr.p.Start(ctx, wsA)
		var we *workspace.Error
		if !errors.As(err, &we) || (we.Reason != workspace.ReasonSecretExpired && we.Reason != workspace.ReasonSecretMissing) {
			t.Errorf("%s: %v", name, err)
		}
		if pr.d.Count("POST", "/start") != starts {
			t.Errorf("%s: the container was started", name)
		}
		if rec := pr.st.recs[wsA]; rec.Status == workspace.StatusRunning {
			t.Errorf("%s: the record says running", name)
		}
	}
	// a profile that was deleted: closed refusal as well
	pr := newProfRig(t, nil)
	if _, err := pr.create(t, "dev"); err != nil {
		t.Fatal(err)
	}
	delete(pr.src.profiles, "team-a")
	wantErr(t, pr.p.Start(ctx, wsA), workspace.CodeForbidden, workspace.ReasonProfileMissing)
}

func TestAStartOfAWorkspaceWithoutAProfileAsksNothingOfTheStore(t *testing.T) {
	ctx := context.Background()
	pr := newProfRig(t, nil)
	r := newRig(t, nil) // format 1, no profile
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	_ = pr
	pr3 := newProfRig(t, nil)
	if _, err := pr3.create(t, "plain"); err != nil {
		t.Fatal(err)
	}
	if err := pr3.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if len(pr3.src.opens) != 0 {
		t.Errorf("an empty profile opened secrets: %v", pr3.src.opens)
	}
}

// ---- the package has no other way to the value ----------------------------------------------------------------------------------------------------------------

func TestNoCodeOfThePackageHandsAValueToTheDaemonOrTheLog(t *testing.T) {
	// the provider reads a value in exactly one place and writes it in exactly one: the render
	src, err := os.ReadFile("profile.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if strings.Count(s, ".OpenSecret(") != 1 {
		t.Errorf("OpenSecret is called %d times", strings.Count(s, ".OpenSecret("))
	}
	for _, bad := range []string{"slog.", "log.Print", "fmt.Print", "fmt.Errorf", "Env:", ".Env", "Labels[", "Cmd:", ".Cmd"} {
		if strings.Contains(s, bad) {
			t.Errorf("profile.go has %q", bad)
		}
	}
}

// The render's own directory is the Bridge's: one that exists with a wide mode, another owner or as a link is refused, never repaired.
func TestAProfileDirectoryThatIsNotThePrivateOneOfTheBridgeIsRefused(t *testing.T) {
	dir := state + "/" + string(wsA) + "/profile"
	for name, fi := range map[string]FileInfo{
		"wide":       {Mode: os.ModeDir | 0o755, UID: 1000, GID: 1000},
		"group":      {Mode: os.ModeDir | 0o770, UID: 1000, GID: 2000},
		"other user": {Mode: os.ModeDir | 0o700, UID: 1234, GID: 1000},
		"link":       {Mode: os.ModeSymlink | 0o700, UID: 1000, GID: 1000},
		"a file":     {Mode: 0o600, UID: 1000, GID: 1000},
	} {
		pr := newProfRig(t, nil)
		pr.fs.files[dir] = fi
		_, err := pr.create(t, "dev")
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonOwnership)
		if len(pr.sink.files) != 0 {
			t.Errorf("%s: a file was written into it", name)
		}
		if pr.d.Count("POST", "/containers/create") != 0 {
			t.Errorf("%s: a container was made", name)
		}
	}
}

// A profile that gains a secret after an untrusted workspace was made is refused at the restart too (D92.3 is not only a rule of create).
func TestARestartOfAnUntrustedWorkspaceWhoseProfileGainedASecretIsRefused(t *testing.T) {
	ctx := context.Background()
	pr := newProfRig(t, nil)
	pr.src.profiles["team-a"] = workspace.ProfileData{Name: "team-a", Version: 2, Model: "claude-opus-5-5"}
	if _, err := pr.create(t, "untrusted"); err != nil {
		t.Fatal(err)
	}
	starts := pr.d.Count("POST", "/start")
	p := teamA()
	p.Version = 3
	pr.src.profiles["team-a"] = p
	wantErr(t, pr.p.Start(ctx, wsA), workspace.CodeForbidden, workspace.ReasonProfileUntrusted)
	if pr.d.Count("POST", "/start") != starts {
		t.Error("the container was started")
	}
}

// ---- review #1505 (B) ----------------------------------------------------------------------------------------------------------------------------------------

const format1Templates = `{"formatVersion":1,"templates":{"go-worker":{"image":"` + image + `","harnesses":["opencode"],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}}}`

// P2-1: a format 1 template has no profile at all, even when the provider has a profile store whose `default` holds a secret and an identity. The create is byte-identical to
// one made by a provider with no store.
func TestAFormat1TemplateGetsNoProfileEvenWithAConfiguredStore(t *testing.T) {
	ts1, err := workspace.ParseTemplates([]byte(format1Templates))
	if err != nil {
		t.Fatal(err)
	}
	ref := newRig(t, nil)
	if _, err := ref.p.Create(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	pr := newProfRig(t, nil)
	pr.src.profiles["default"] = workspace.ProfileData{Name: "default", Version: 3, Model: "claude-opus-5-5", GitName: "Cirak Worker", GitEmail: "w@users.noreply.github.com",
		Secrets: []workspace.ProfileSecret{{Name: "github_token"}}}
	pr.src.values["default/github_token"] = canarySecret
	pr.p.cfg.Templates = ts1
	if _, err := pr.p.Create(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	rec := pr.st.recs[wsA]
	if rec.Profile != "" || rec.ProfileVersion != 0 || len(rec.ProfileFiles) != 0 {
		t.Errorf("a format 1 workspace records a profile: %+v", rec)
	}
	if len(pr.sink.files) != 0 || len(pr.src.opens) != 0 {
		t.Errorf("something was rendered or read: %v %v", pr.sink.files, pr.src.opens)
	}
	a, _ := json.Marshal(ref.d.Containers["cirak-ws-"+string(wsA)].Body)
	b, _ := json.Marshal(pr.d.Containers["cirak-ws-"+string(wsA)].Body)
	if !bytes.Equal(a, b) {
		t.Errorf("the create body changed:\n%s\n%s", a, b)
	}
	// and its restart asks the store for nothing
	if err := pr.p.Start(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if len(pr.src.opens) != 0 {
		t.Error("a restart opened a secret")
	}
	// a format 1 file that cannot hold a profile does not turn an untrusted rule on or off either: the profile is simply absent
	if _, err := ref.p.Create(context.Background(), workspace.Spec{ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Root: "/srv/work/proj", Template: "go-worker"}); err != nil {
		t.Fatal(err)
	}
}

// P3-2: the identity is written as quoted values, so git keeps `;`, `#` and the spaces at either end.
func TestTheGitIdentityIsQuotedSoACommentCharacterAndSpacesSurvive(t *testing.T) {
	for _, name := range []string{"Op Name ; trailing # x", " leading and trailing ", "a;b", "#hash", "plain"} {
		pr := newProfRig(t, nil)
		p := teamA()
		p.GitName = name
		pr.src.profiles["team-a"] = p
		if _, err := pr.create(t, "dev"); err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		got := string(pr.sink.files[state+"/"+string(wsA)+"/profile/gitconfig"].data)
		if want := "\tname = \"" + name + "\"\n"; !strings.Contains(got, want) {
			t.Errorf("%q: %q lacks %q", name, got, want)
		}
		if !strings.Contains(got, "\temail = \"worker@users.noreply.github.com\"\n") {
			t.Errorf("%q: the email is not quoted: %q", name, got)
		}
	}
}

// P3-5: a restart of a workspace whose profile lost its identity rewrites the bound gitconfig as an empty file (the mount exists); it is not skipped.
func TestARestartWritesAnEmptyGitconfigWhenTheIdentityWasRemoved(t *testing.T) {
	pr := newProfRig(t, nil)
	if _, err := pr.create(t, "dev"); err != nil {
		t.Fatal(err)
	}
	p := teamA()
	p.Version, p.GitName, p.GitEmail = 5, "", ""
	pr.src.profiles["team-a"] = p
	if err := pr.p.Start(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	w, ok := pr.sink.files[state+"/"+string(wsA)+"/profile/gitconfig"]
	if !ok || len(w.data) != 0 {
		t.Errorf("gitconfig %q %v", w.data, ok)
	}
	if rec := pr.st.recs[wsA]; rec.ProfileVersion != 4 {
		t.Errorf("a changed file set cleared the marker: %+v", rec)
	}
}
