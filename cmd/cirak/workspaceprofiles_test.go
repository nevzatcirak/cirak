package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/profiles"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/docker/dockerfake"
)

// WIRE-1p (task #1586): the running Docker provider has the harness profile store. The provider here is built as the runtime builds it (workspaceProfilesConfig over the state
// directory), over the shared fake daemon, a real state directory and a real profile store.

const wp1Canary = "CANARY-wp1-9f3a-do-not-leak"

const wp1Image = "registry.example/cirak-ws-go@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func wp1Tpl(profile string) string {
	p := ""
	if profile != "" {
		p = `"profile":"` + profile + `",`
	}
	return `{"image":"` + wp1Image + `",` + p + `"version":1,"harnesses":["claudecode"],"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":1}}`
}

func wp1Templates(t *testing.T) *workspace.Templates {
	t.Helper()
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"plain":` + wp1Tpl("") + `,"ident":` + wp1Tpl("ident") + `,"sec":` + wp1Tpl("secretive") + `,"ghost":` + wp1Tpl("ghost") + `}}`))
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

// osACLFS is the real file system with the two things a test user cannot do: the daemon's user (1005) does not exist on a test machine and the temporary directory may hold no
// access lists, so the lists are kept in memory and shown back by Lstat (the mode's group bits follow the mask, as the kernel does). The daemon's socket and the directories above
// it answer as 7.1 wants them (the daemon user's, the Bridge's entry on the socket and its directory), as dockerfake_use_test does.
type osACLFS struct {
	docker.FS
	sock   string
	bridge uint32
	lists  map[string]*[2]docker.ACL // path -> access, default
	free   *uint64                   // shared by every copy: 0 is a disk with room; a test that wants the watermark sets it
}

const wp1Daemon = 1005

// wp1Container is the container user's mapped host uid (image user 10001 through `1 427680 65536`, CONTAINER-UID #1763).
const wp1Container = 437680

func wp1UIDMap(string, uint32) ([]docker.IDRange, error) {
	return []docker.IDRange{{Inside: 0, Outside: wp1Daemon, Count: 1}, {Inside: 1, Outside: 427680, Count: 65536}}, nil
}

func (f osACLFS) SetACL(p string, def bool, a docker.ACL) error {
	l := f.lists[p]
	if l == nil {
		l = &[2]docker.ACL{}
		f.lists[p] = l
	}
	if def {
		l[1] = a
	} else {
		l[0] = a
	}
	return nil
}

func (osACLFS) ACLSupported(string) error { return nil }

// FreeBytes: the watermark of 7.6 is about the host's disk, which a test machine may have little of; these tests are about the workspace directories, not the disk.
func (f osACLFS) FreeBytes(string) (uint64, error) {
	if f.free != nil && *f.free != 0 {
		return *f.free, nil
	}
	return 200 << 30, nil
}

func (f osACLFS) Lstat(p string) (docker.FileInfo, error) {
	switch {
	case p == f.sock:
		return docker.FileInfo{Mode: os.ModeSocket | 0o660, UID: wp1Daemon, GID: wp1Daemon, Access: docker.SocketACL(f.bridge)}, nil
	case p == filepath.Dir(f.sock):
		return docker.FileInfo{Mode: os.ModeDir | 0o710, UID: wp1Daemon, GID: wp1Daemon, Access: docker.SocketDirACL(f.bridge)}, nil
	case strings.HasPrefix(f.sock, strings.TrimSuffix(p, "/")+"/"):
		return docker.FileInfo{Mode: os.ModeDir | 0o755}, nil
	}
	i, err := f.FS.Lstat(p)
	if l, ok := f.lists[p]; ok && err == nil {
		i.Access, i.Default = l[0], l[1]
		for _, e := range l[0] {
			if e.Tag == docker.ACLMask {
				i.Mode = i.Mode&^0o070 | os.FileMode(e.Perm)<<3
			}
		}
	}
	return i, err
}

// newOSACLFS is osACLFS over the real file system with the state directory as the operator makes it (the runbook's setfacl line): its entry for the daemon.
func newOSACLFS(sock, state string) osACLFS {
	f := osACLFS{FS: docker.OSFS(), sock: sock, bridge: uint32(os.Getuid()), lists: map[string]*[2]docker.ACL{}, free: new(uint64)}
	if state != "" {
		_ = f.SetACL(state, false, docker.TraverseACL(wp1Daemon))
	}
	return f
}

type wp1Rig struct {
	d     *dockerfake.Daemon
	p     *docker.Provider
	state string
	store *profiles.Store
	fs    osACLFS // the file system the provider sees: the lists it set are shown by Lstat
}

func newWP1Rig(t *testing.T, withProfiles bool) *wp1Rig { return newWP1RigGate(t, withProfiles, false) }

func newWP1RigGate(t *testing.T, withProfiles, gateOpen bool) *wp1Rig {
	t.Helper()
	state := filepath.Join(realDir(t), "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	pinState(t, state)
	d := dockerfake.New(t, dockerfake.Paths{APIVersion: docker.APIVersion, WrapperPath: docker.WrapperPath, ClaudePath: docker.ClaudePath, AgentPath: docker.AgentPath, AppsMount: docker.AppsMount})
	st := &memStateStore{}
	fsx := newOSACLFS(d.Socket, state)
	cfg := docker.Config{UIDMap: wp1UIDMap, Socket: d.Socket, BridgeID: "bridge-wp1", StateDir: state, BridgeUID: uint32(os.Getuid()),
		Templates: wp1Templates(t), Registry: workspace.NewRegistry(st), MaxWorkspaces: 8, FS: fsx, Peer: func(net.Conn) (uint32, error) { return 1005, nil },
		CheckRoot: func(context.Context, string) error { return nil }}
	if withProfiles {
		cfg.Profiles = workspaceProfilesConfig(state, gateOpen)
	}
	p, err := docker.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &wp1Rig{d: d, p: p, fs: fsx, state: state, store: &profiles.Store{Dir: filepath.Join(state, "profiles")}}
}

func (r *wp1Rig) mk(t *testing.T, name string, f profiles.Fields) {
	t.Helper()
	if _, err := r.store.SetFields(name, 0, f); err != nil {
		t.Fatal(err)
	}
}

func wp1Reason(err error) string {
	var we *workspace.Error
	if errors.As(err, &we) {
		return we.Reason
	}
	return ""
}

const wp1ID = workspace.ID("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa")

func (r *wp1Rig) create(tpl string) error {
	_, err := r.p.Create(context.Background(), workspace.Spec{ID: wp1ID, Root: "/srv/work/proj", Template: tpl})
	return err
}

func TestAProfileWithoutASecretIsRenderedAtCreateByTheRunningProvider(t *testing.T) {
	r := newWP1Rig(t, true)
	r.mk(t, "ident", profiles.Fields{GitName: "Cirak Worker", GitEmail: "worker@users.noreply.github.com", Model: "claude-sonnet-5-5"})
	if err := r.create("ident"); err != nil {
		t.Fatalf("create: %v", err)
	}
	gc, err := os.ReadFile(filepath.Join(r.state, string(wp1ID), "profile", "gitconfig"))
	if err != nil || !strings.Contains(string(gc), "Cirak Worker") {
		t.Fatalf("the profile's gitconfig was not rendered: %q %v", gc, err)
	}
	// the profile reaches the container as a read-only bind and nowhere else
	bound := false
	for _, q := range r.d.Requests() {
		if q.Method == "POST" && strings.Contains(q.Path, "/containers/create") && strings.Contains(string(q.Body), "/home/ws/.gitconfig") {
			bound = true
		}
	}
	if !bound {
		t.Error("the create body binds no gitconfig")
	}
}

func TestTheSecretsGateStaysClosedAndAProfileWithASecretIsRefusedBeforeAnythingIsMade(t *testing.T) {
	r := newWP1Rig(t, true)
	r.mk(t, "secretive", profiles.Fields{})
	if _, _, err := r.store.PutSecret("secretive", "tok", wp1Canary, false, timeZero); err != nil {
		t.Fatal(err)
	}
	err := r.create("sec")
	if wp1Reason(err) != workspace.ReasonProfileSecrets {
		t.Fatalf("a profile with a secret: %v", err)
	}
	if n := len(r.d.Requests()); n != 0 {
		t.Errorf("the daemon was asked %d time(s) for a refused create", n)
	}
	if _, serr := os.Lstat(filepath.Join(r.state, string(wp1ID))); !os.IsNotExist(serr) {
		t.Errorf("a refused create made the workspace directory: %v", serr)
	}
	// the words name the gate
	w := workspaceReasonWords(err)
	if !strings.Contains(w, "secrets gate") || !strings.Contains(w, "closed") || !strings.Contains(w, "workspace.profile_secrets") || strings.Contains(w, wp1Canary) {
		t.Errorf("words (they name the key): %q", w)
	}
}

func TestATemplateThatNamesAProfileTheStoreDoesNotHaveIsRefusedProfileMissing(t *testing.T) {
	r := newWP1Rig(t, true)
	if err := r.create("ghost"); wp1Reason(err) != workspace.ReasonProfileMissing {
		t.Fatalf("a missing profile: %v", err)
	}
	if n := len(r.d.Requests()); n != 0 {
		t.Errorf("the daemon was asked %d time(s)", n)
	}
}

func TestAWorkspaceOfATemplateWithoutAProfileUsesTheDefaultProfileOfTheStore(t *testing.T) {
	r := newWP1Rig(t, true)
	if err := r.create("plain"); err != nil {
		t.Fatalf("the default profile (empty until changed): %v", err)
	}
}

func TestNoSecretCanaryIsInAnyRequestToTheDaemonOrOnDiskOutsideTheStore(t *testing.T) {
	r := newWP1Rig(t, true)
	r.mk(t, "secretive", profiles.Fields{})
	if _, _, err := r.store.PutSecret("secretive", "tok", wp1Canary, false, timeZero); err != nil {
		t.Fatal(err)
	}
	r.mk(t, "ident", profiles.Fields{GitName: "Cirak Worker", GitEmail: "worker@users.noreply.github.com"})
	_ = r.create("sec")
	if err := r.create("ident"); err != nil {
		t.Fatal(err)
	}
	for _, q := range r.d.Requests() {
		if strings.Contains(q.Path+q.Query+string(q.Body), wp1Canary) {
			t.Errorf("the canary is in a request: %s %s", q.Method, q.Path)
		}
	}
	_ = filepath.Walk(r.state, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || strings.HasPrefix(p, filepath.Join(r.state, "profiles")) {
			return nil
		}
		if b, _ := os.ReadFile(p); strings.Contains(string(b), wp1Canary) {
			t.Errorf("the canary is on disk in %s", p)
		}
		return nil
	})
	for _, kv := range os.Environ() {
		if strings.Contains(kv, wp1Canary) {
			t.Error("the canary is in the process environment")
		}
	}
}

func TestWithoutAProfileStoreATemplateThatNamesAProfileIsRefusedProfileMissing(t *testing.T) {
	r := newWP1Rig(t, false)
	r.mk(t, "ident", profiles.Fields{GitName: "Cirak Worker", GitEmail: "worker@users.noreply.github.com"})
	if err := r.create("ident"); wp1Reason(err) != workspace.ReasonProfileMissing {
		t.Fatalf("no store wired: %v", err)
	}
}

func wp1RuntimeCreate(t *testing.T, key string) (error, *workspaceRuntime, string) {
	d := dockerfake.New(t, dockerfake.Paths{APIVersion: docker.APIVersion, WrapperPath: docker.WrapperPath, ClaudePath: docker.ClaudePath, AgentPath: docker.AgentPath, AppsMount: docker.AppsMount})
	// a template of 1 GiB: the test disk is not the 20 GiB the shared template asks for
	tf := filepath.Join(realDir(t), "templates.json")
	if err := os.WriteFile(tf, []byte(`{"formatVersion":2,"templates":{"go-worker":`+wp1Tpl("")+`}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env, state, _ := wireEnv(t, map[string]string{"CIRAK_WORKSPACE_DOCKER_HOST": "unix://" + d.Socket, "CIRAK_WORKSPACE_TEMPLATES_FILE": tf, "CIRAK_WORKSPACE_PROFILE_SECRETS": key})
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	pinState(t, state)
	deps := workspaceDeps{fs: newOSACLFS(d.Socket, state), procNet: netFor("", ""), uidMap: wp1UIDMap, peer: func(net.Conn) (uint32, error) { return 1005, nil }}
	uid := os.Geteuid()
	s, ts, err := workspaceStartupFull(env, uid, deps)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := openWorkspaceRuntime(env, uid, s, ts, deps)
	if err != nil {
		t.Fatal(err)
	}
	var root string
	for r := range rt.Ensurer().roots {
		root = r
	}
	// the default profile with a secret: through the runtime's own provider the refusal is the gate's (a runtime built without the store says profile_missing for a profile)
	st := &profiles.Store{Dir: filepath.Join(state, "profiles")}
	if _, err := st.SetFields("default", 0, profiles.Fields{Model: "claude-sonnet-5-5"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.PutSecret("default", "tok", wp1Canary, false, timeZero); err != nil {
		t.Fatal(err)
	}
	_, err = rt.Provider().Create(context.Background(), workspace.Spec{ID: wp1ID, Root: root, Template: "go-worker"})
	t.Cleanup(rt.Close)
	return err, rt, root
}

func TestTheRunningRuntimeIsBuiltWithTheProfileStore(t *testing.T) {
	err, rt, root := wp1RuntimeCreate(t, "")
	if wp1Reason(err) != workspace.ReasonProfileSecrets {
		t.Fatalf("the runtime's provider: %v", err)
	}
	// and the ensurer says it in words
	if _, _, err := rt.Ensurer().WorkDir(context.Background(), root, ""); err == nil || !strings.Contains(err.Error(), "secrets gate") || strings.Contains(err.Error(), wp1Canary) {
		t.Errorf("the ensurer's refusal: %v", err)
	}
}

func TestTheKeyOpensTheGateOfTheRunningRuntime(t *testing.T) {
	err, rt, _ := wp1RuntimeCreate(t, "1")
	if err != nil {
		t.Fatalf("with workspace.profile_secrets 1 the default profile's secret is admitted: %v", err)
	}
	if !rt.GateOpen() {
		t.Error("the runtime does not report the gate open")
	}
}

func wp1Check(t *testing.T, state string, ts *workspace.Templates) string {
	return wp1CheckGate(t, state, ts, false)
}

func wp1CheckGate(t *testing.T, state string, ts *workspace.Templates, open bool) string {
	t.Helper()
	var out strings.Builder
	rep := &report{out: &out}
	checkWorkspaceProfiles(rep, func(k string) string {
		if k == "CIRAK_WORKSPACE_STATE_DIR" {
			return state
		}
		return ""
	}, ts, open)
	if rep.refused != 0 {
		t.Errorf("a profile finding refuses the start: %q", out.String())
	}
	return out.String()
}

func TestConfigCheckSaysWhenATemplateNamesAProfileThatDoesNotExist(t *testing.T) {
	r := newWP1Rig(t, true)
	r.mk(t, "ident", profiles.Fields{GitName: "Cirak Worker", GitEmail: "worker@users.noreply.github.com"})
	out := wp1Check(t, r.state, wp1Templates(t))
	if !strings.Contains(out, "warning  workspace template \"ghost\"") || !strings.Contains(out, "does not exist") || !strings.Contains(out, "profile_missing") {
		t.Errorf("the missing profile is not said: %q", out)
	}
	for _, n := range []string{`"plain"`, `"ident"`} {
		if strings.Contains(out, "template "+n) {
			t.Errorf("a finding for %s, whose profile exists: %q", n, out)
		}
	}
}

func TestConfigCheckSaysWhenAProfileWithASecretMeetsTheClosedGate(t *testing.T) {
	r := newWP1Rig(t, true)
	r.mk(t, "secretive", profiles.Fields{})
	if _, _, err := r.store.PutSecret("secretive", "tok", wp1Canary, false, timeZero); err != nil {
		t.Fatal(err)
	}
	out := wp1Check(t, r.state, wp1Templates(t))
	if !strings.Contains(out, "warning  workspace template \"sec\"") || !strings.Contains(out, "secrets gate is closed") || !strings.Contains(out, "workspace.profile_secrets is 0") || !strings.Contains(out, "1 secret") || strings.Contains(out, wp1Canary) {
		t.Errorf("the gate is not named, or a value is shown: %q", out)
	}
}

func TestConfigCheckHasNothingToSayWithoutAStateDirectoryOrTemplates(t *testing.T) {
	// a state directory with no store yet: the profile default exists (empty), a named one does not
	out := wp1Check(t, filepath.Join(realDir(t), "none"), wp1Templates(t))
	if !strings.Contains(out, `"ghost"`) || strings.Contains(out, `"plain"`) {
		t.Errorf("%q", out)
	}
	if out := wp1Check(t, "", wp1Templates(t)); out != "" {
		t.Errorf("no state directory: %q", out)
	}
	if out := wp1Check(t, realDir(t), nil); out != "" {
		t.Errorf("no templates: %q", out)
	}
}

func TestConfigCheckOfADockerProviderRunsTheProfileCheck(t *testing.T) {
	d := dockerfake.New(t, dockerfake.Paths{APIVersion: docker.APIVersion, WrapperPath: docker.WrapperPath, ClaudePath: docker.ClaudePath, AgentPath: docker.AgentPath, AppsMount: docker.AppsMount})
	tf := filepath.Join(realDir(t), "templates.json")
	if err := os.WriteFile(tf, []byte(`{"formatVersion":2,"templates":{"go-worker":`+wp1Tpl("ghost")+`}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env, _, _ := wireEnv(t, map[string]string{"CIRAK_WORKSPACE_DOCKER_HOST": "unix://" + d.Socket, "CIRAK_WORKSPACE_TEMPLATES_FILE": tf})
	var out strings.Builder
	rep := &report{out: &out}
	checkWorkspaceWith(rep, env, os.Geteuid(), workspaceDeps{fs: newOSACLFS(d.Socket, ""), procNet: netFor("", "")})
	if rep.refused != 0 || !strings.Contains(out.String(), `names the profile "ghost", which does not exist`) {
		t.Fatalf("refused %d: %q", rep.refused, out.String())
	}
}

func TestAKeylessOpenCodeBodyIsRenderedWithTheDaemonsReadEntry(t *testing.T) {
	r := newWP1Rig(t, true)
	r.mk(t, "ident", profiles.Fields{})
	body := "{\n  \"agent\": {\n    \"review\": {\n      \"description\": \"Reviews\"\n    }\n  }\n}\n"
	if _, err := r.store.SetOpenCode("ident", 1, []byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := r.create("ident"); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(r.state, string(wp1ID), "profile", "opencode.json")
	fi, err := r.fs.Lstat(f)
	if err != nil || fi.Mode.Perm() != 0o640 || !fi.Access.Equal(docker.FileACL(wp1Container, false)) {
		t.Fatalf("opencode.json: %v %v: the daemon's read entry, 0640, is the plane's", fi, err)
	}
}

func TestTheBridgeHandsTheRuntimeToTheProfilePage(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "psvc.attachWorkspaces(wsrt)") {
		t.Error("main does not hand the runtime's workspace records to the profile page")
	}
}

func TestTheWordsKeepTheErrorForTheCodeAndSayTheGateForAPerson(t *testing.T) {
	err := withReasonWords(&workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonProfileSecrets})
	if wp1Reason(err) != workspace.ReasonProfileSecrets {
		t.Errorf("errors.As lost the reason: %v", err)
	}
	if !strings.Contains(err.Error(), "secrets gate is closed") || !strings.Contains(err.Error(), "ADR-038 W7") {
		t.Errorf("words: %q", err.Error())
	}
	other := &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonQuota}
	if withReasonWords(other) != error(other) {
		t.Error("an error with no words was wrapped")
	}
	plain := errors.New("boom")
	if withReasonWords(plain) != plain || withReasonWords(nil) != nil {
		t.Error("a plain error or nil changed")
	}
}

func TestTheProfilePageGetsTheWorkspaceRecordsOfTheRuntime(t *testing.T) {
	rt, _ := wireRuntime(t)
	defer rt.Close()
	svc := &profilesService{}
	svc.attachWorkspaces(rt)
	if svc.workspaces == nil {
		t.Fatal("the runtime's records are not attached")
	}
	if _, err := svc.workspaces(); err != nil {
		t.Fatal(err)
	}
	(*profilesService)(nil).attachWorkspaces(rt) // safe on nil
	svc2 := &profilesService{}
	svc2.attachWorkspaces(nil)
	if svc2.workspaces != nil {
		t.Error("attached without a runtime")
	}
}

var timeZero time.Time
