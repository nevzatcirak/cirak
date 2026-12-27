package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker/dockerfake"
)

// WS-WRITE (task #1858, D119, ADR-038 A8): the work rights of a workspace are decided from its record and its inspected container, before an exec exists, with a closed word per
// refusal. The body of a work template carries the rights label and no-new-privileges; nothing of that is in the body of any other template.

func workTemplates(t *testing.T, rights string) *workspace.Templates {
	t.Helper()
	extra := ""
	if rights != "" {
		extra = `,"rights":"` + rights + `"`
	}
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"claude-ws":{"version":1,"image":"` + image + `","harnesses":["claudecode"],` +
		`"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20},"toolchain":{"source":"image"},"apps":{"claude_cli":true,"agent":true,"volume":"` + digestOf(t, goodTree()) + `"}` + extra + `}}}`))
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

// newWorkRig is an exec rig whose workspace was created from a template with the given rights, with an egress proxy.
func newWorkRig(t *testing.T, rights string) *execRig {
	t.Helper()
	return newExecRig(t, func(c *Config) {
		c.Templates = workTemplates(t, rights)
		c.Egress = &EgressConfig{ProxyImage: proxyImage}
	})
}

func workArgv(t *testing.T) []string {
	t.Helper()
	argv, err := claudecode.BuildContainerWorkArgv(claudecode.ContainerWorkArgvConfig{UUID: uuidT, MaxTurns: 5, Root: "/work/sub",
		Transcript: claudecode.ContainerClaude + "/projects/-work-sub/" + uuidT + ".jsonl"})
	if err != nil {
		t.Fatal(err)
	}
	return argv
}

func (r *execRig) container() *dockerfake.Container { return r.d.Containers[ContainerName(wsA)] }

func hostCfg(c *dockerfake.Container) map[string]any { return c.Body["HostConfig"].(map[string]any) }

func TestOnlyAWorkTemplatesBodyCarriesTheRightsLabelAndNoNewPrivileges(t *testing.T) {
	tpl := func(rights string) workspace.Template {
		x, _ := workTemplates(t, rights).Lookup("claude-ws")
		return x
	}
	for _, rights := range []string{"", "read"} {
		b := BuildBody(tpl(rights), wsA, "br", state, "10001", "", "")
		if _, ok := b.Labels[LabelRights]; ok || len(b.HostConfig.SecurityOpt) != 0 {
			t.Errorf("rights %q: label %v security %v", rights, b.Labels, b.HostConfig.SecurityOpt)
		}
	}
	b := BuildBody(tpl("work"), wsA, "br", state, "10001", "", "")
	if b.Labels[LabelRights] != "work" || !reflect.DeepEqual(b.HostConfig.SecurityOpt, []string{"no-new-privileges"}) || !reflect.DeepEqual(b.HostConfig.CapDrop, []string{"ALL"}) || !b.HostConfig.ReadonlyRootfs {
		t.Errorf("work body: %v %+v", b.Labels, b.HostConfig)
	}
}

func TestAWorkWorkspaceMayRunTheWorkArgvWithNoSandboxProbe(t *testing.T) {
	r := newWorkRig(t, "work")
	r.d.ProbeMode = "false" // bubblewrap cannot work here: the work shape must not ask for it
	sp := r.spawner(t)
	if w, ok := sp.(interface{ Rights() string }); !ok || w.Rights() != "work" {
		t.Fatalf("rights: %v", sp)
	}
	s := r.spec()
	s.Argv = workArgv(t)
	// D123: a Spec that carries the subprocess scrub, with any value, is refused as an unknown variable, before any exec: the variable would make every Bash command of the run ask
	// for bubblewrap, which the container cannot give
	for _, v := range []string{"1", "0", ""} {
		bad := s
		bad.Env = append(append([]string(nil), s.Env...), "CLAUDE_CODE_SUBPROCESS_ENV_SCRUB="+v)
		if _, err := sp.Start(bad); err == nil {
			t.Fatalf("a Spec with CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=%q was accepted", v)
		}
	}
	for _, b := range r.execBodies() {
		if strs(b["Cmd"])[1] == "run" {
			t.Fatalf("a run exec was made for a refused Spec: %v", b)
		}
	}
	c, err := sp.Start(s)
	if err != nil {
		t.Fatalf("a work run was refused: %v", err)
	}
	_ = c.CloseStdin()
	waitExit(t, c, 20*time.Second)
	if b := r.execBodies(); len(b) != 1 || strs(b[0]["Cmd"])[1] != "run" {
		t.Fatalf("execs %v", b)
	}
	// the read-only profile (its argv says --permission-mode default once) is still the same run
	ro := r.spec()
	if c, err := sp.Start(ro); err != nil {
		t.Fatalf("a read-only run in a work workspace: %v", err)
	} else {
		_ = c.CloseStdin()
		waitExit(t, c, 20*time.Second)
	}
}

func TestEveryRefusalOfTheWorkRightsHasItsClosedWordBeforeAnExec(t *testing.T) {
	type tc struct {
		name string
		rig  func(t *testing.T) *execRig
		mut  func(r *execRig)
		want string
	}
	pinned := func(t *testing.T) *execRig { return newWorkRig(t, "work") }
	cases := []tc{
		{"a privileged container", pinned, func(r *execRig) { hostCfg(r.container())["Privileged"] = true }, workspace.ReasonWorkBody},
		{"a capability added", pinned, func(r *execRig) { hostCfg(r.container())["CapAdd"] = []any{"SYS_ADMIN"} }, workspace.ReasonWorkBody},
		{"capabilities not dropped", pinned, func(r *execRig) { hostCfg(r.container())["CapDrop"] = []any{"NET_RAW"} }, workspace.ReasonWorkBody},
		{"no capability list", pinned, func(r *execRig) { delete(hostCfg(r.container()), "CapDrop") }, workspace.ReasonWorkBody},
		{"no-new-privileges missing", pinned, func(r *execRig) { delete(hostCfg(r.container()), "SecurityOpt") }, workspace.ReasonWorkBody},
		{"seccomp unconfined beside it", pinned, func(r *execRig) {
			hostCfg(r.container())["SecurityOpt"] = []any{"no-new-privileges", "seccomp=unconfined"}
		}, workspace.ReasonWorkBody},
		{"seccomp unconfined alone", pinned, func(r *execRig) { hostCfg(r.container())["SecurityOpt"] = []any{"seccomp=unconfined"} }, workspace.ReasonWorkBody},
		{"a writable root", pinned, func(r *execRig) { hostCfg(r.container())["ReadonlyRootfs"] = false }, workspace.ReasonWorkBody},
		{"the host network", pinned, func(r *execRig) { hostCfg(r.container())["NetworkMode"] = "host" }, workspace.ReasonWorkBody},
		{"another network", pinned, func(r *execRig) { hostCfg(r.container())["NetworkMode"] = "bridge" }, workspace.ReasonWorkBody},
		{"the host pid namespace", pinned, func(r *execRig) { hostCfg(r.container())["PidMode"] = "host" }, workspace.ReasonWorkBody},
		{"the host ipc namespace", pinned, func(r *execRig) { hostCfg(r.container())["IpcMode"] = "host" }, workspace.ReasonWorkBody},
		{"the host user namespace", pinned, func(r *execRig) { hostCfg(r.container())["UsernsMode"] = "host" }, workspace.ReasonWorkBody},
		{"a device", pinned, func(r *execRig) { hostCfg(r.container())["Devices"] = []any{map[string]any{"PathOnHost": "/dev/kvm"}} }, workspace.ReasonWorkBody},
		{"no git configuration mount (D133)", pinned, func(r *execRig) { dropMount(r, GitConfigPath) }, workspace.ReasonWorkOld},
		{"the git configuration of another workspace (D133)", pinned, func(r *execRig) { setMountSource(r, GitConfigPath, state+"/"+string(wsB)+"/claude/gitconfig") }, workspace.ReasonWorkBody},
		{"the git configuration writable (D133)", pinned, func(r *execRig) { setMountRW(r, GitConfigPath, true) }, workspace.ReasonWorkBody},
		{"a noexec /tmp (D127 item 2)", pinned, func(r *execRig) {
			hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "rw,noexec,nosuid,nodev,size=1g"}
		}, workspace.ReasonWorkOld},
		{"the old /tmp with no exec word", pinned, func(r *execRig) { hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "size=1g"} }, workspace.ReasonWorkOld},
		{"suid beside nosuid (a later option wins)", pinned, func(r *execRig) {
			hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "rw,exec,nosuid,nodev,suid,size=1g"}
		}, workspace.ReasonWorkBody},
		{"dev beside nodev", pinned, func(r *execRig) {
			hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "rw,exec,nosuid,nodev,dev,size=1g"}
		}, workspace.ReasonWorkBody},
		{"mode= widening", pinned, func(r *execRig) {
			hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "rw,exec,nosuid,nodev,size=1g,mode=1777"}
		}, workspace.ReasonWorkBody},
		{"noexec beside exec", pinned, func(r *execRig) {
			hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "rw,exec,noexec,nosuid,nodev,size=1g"}
		}, workspace.ReasonWorkBody},
		{"a repeated word", pinned, func(r *execRig) {
			hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "rw,exec,exec,nosuid,nodev,size=1g"}
		}, workspace.ReasonWorkBody},
		{"a /tmp that does not say exec", pinned, func(r *execRig) { hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "rw,nosuid,nodev,size=1g"} }, workspace.ReasonWorkBody},
		{"a /tmp that does not say nodev", pinned, func(r *execRig) { hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "rw,exec,nosuid,size=1g"} }, workspace.ReasonWorkBody},
		{"a /tmp that does not say nosuid", pinned, func(r *execRig) { hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "rw,exec,nodev,size=1g"} }, workspace.ReasonWorkBody},
		{"a /tmp with suid", pinned, func(r *execRig) {
			hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "rw,exec,suid,nodev,size=1g"}
		}, workspace.ReasonWorkBody},
		{"a /tmp with dev", pinned, func(r *execRig) {
			hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "rw,exec,nosuid,dev,size=1g"}
		}, workspace.ReasonWorkBody},
		{"a /tmp with an option of its own", pinned, func(r *execRig) {
			hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "rw,exec,nosuid,nodev,mode=1777,size=1g"}
		}, workspace.ReasonWorkBody},
		{"another tmpfs beside /tmp", pinned, func(r *execRig) {
			hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": WorkTmpfsOptions, "/run": "rw,exec,nosuid,nodev"}
		}, workspace.ReasonWorkBody},
		{"no tmpfs", pinned, func(r *execRig) { delete(hostCfg(r.container()), "Tmpfs") }, workspace.ReasonWorkBody},
		{"a bind list", pinned, func(r *execRig) { hostCfg(r.container())["Binds"] = []any{"/:/host"} }, workspace.ReasonWorkBody},
		{"the opencode secret mount (D121: a work workspace has none)", pinned, func(r *execRig) {
			addMount(r, state+"/"+string(wsA)+"/opencode-secret", "/run/secrets/opencode", false)
		}, workspace.ReasonWorkBody},
		{"another main process", pinned, func(r *execRig) { r.container().Body["Cmd"] = []string{"/bin/bash"} }, workspace.ReasonWorkBody},
		{"the idle command with an argument", pinned, func(r *execRig) { r.container().Body["Cmd"] = []string{WrapperPath, "idle", "x"} }, workspace.ReasonWorkBody},
		{"no main process of ours", pinned, func(r *execRig) { delete(r.container().Body, "Cmd") }, workspace.ReasonWorkBody},
		{"an image entrypoint", pinned, func(r *execRig) { r.container().Body["Entrypoint"] = []string{"/entry.sh"} }, workspace.ReasonWorkBody},
		{"root", pinned, func(r *execRig) { r.container().Body["User"] = "0" }, workspace.ReasonWorkBody},
		{"root with a group", pinned, func(r *execRig) { r.container().Body["User"] = "0:0" }, workspace.ReasonWorkBody},
		{"no user", pinned, func(r *execRig) { r.container().Body["User"] = "" }, workspace.ReasonWorkBody},
		{"a user by name", pinned, func(r *execRig) { r.container().Body["User"] = "ws" }, workspace.ReasonWorkBody},
		{"a mount of the host", pinned, func(r *execRig) { addMount(r, "/host", "/", false) }, workspace.ReasonWorkBody},
		{"the docker socket", pinned, func(r *execRig) { addMount(r, "/var/run/docker.sock", "/run/cirak-ws-sock", true) }, workspace.ReasonWorkBody},
		{"another workspace's work", pinned, func(r *execRig) { setMountSource(r, "/work", state+"/"+string(wsB)+"/work") }, workspace.ReasonWorkBody},
		{"a writable settings.json (the existing settings check refuses it first)", pinned, func(r *execRig) { setMountRW(r, "/home/ws/.claude/settings.json", true) }, workspace.ReasonOwnership},
		{"a read-only work", pinned, func(r *execRig) { setMountRW(r, "/work", false) }, workspace.ReasonWorkBody},
		{"a volume for work", pinned, func(r *execRig) { setMountType(r, "/work", "volume") }, workspace.ReasonWorkBody},
		{"a secret of the profile", pinned, func(r *execRig) {
			addMount(r, state+"/"+string(wsA)+"/profile/secrets/gh_token", "/run/secrets/gh_token", false)
		}, workspace.ReasonWorkBody},
		{"the provider keys of OpenCode", pinned, func(r *execRig) {
			addMount(r, state+"/"+string(wsA)+"/profile/opencode.json", "/home/ws/.config/opencode/opencode.json", false)
		}, workspace.ReasonWorkBody},
		{"the claude token from elsewhere", pinned, func(r *execRig) { addMount(r, "/etc/shadow", "/run/secrets/claude_oauth_token", false) }, workspace.ReasonWorkBody},
		{"the same destination twice", pinned, func(r *execRig) { dupMount(r, "/work") }, workspace.ReasonWorkBody},
		{"no work mount", pinned, func(r *execRig) { dropMount(r, "/work") }, workspace.ReasonWorkBody},
		// LIMITS-1 (D139 DQ-8): the limits and the swap the container carries are the recorded ones
		{"memory raised by someone", pinned, func(r *execRig) { hostCfg(r.container())["Memory"] = float64(int64(8192) << 20) }, workspace.ReasonWorkBody},
		// the daemon's default swap, 2 x Memory, is what rc.22 left (it set no MemorySwap): a difference of an earlier release, not somebody's change (P1-1 of #2043, task #2051)
		{"swap above memory (the daemon's default: 2 x memory)", pinned, func(r *execRig) { hostCfg(r.container())["MemorySwap"] = float64(int64(8192) << 20) }, reasonOld},
		{"swap above memory (3 x memory)", pinned, func(r *execRig) { hostCfg(r.container())["MemorySwap"] = float64(int64(12288) << 20) }, workspace.ReasonWorkBody},
		{"no swap value (a container made before D139)", pinned, func(r *execRig) { delete(hostCfg(r.container()), "MemorySwap") }, workspace.ReasonWorkBody},
		{"cpus changed", pinned, func(r *execRig) { hostCfg(r.container())["NanoCpus"] = float64(7_000_000_000) }, workspace.ReasonWorkBody},
		{"pids changed", pinned, func(r *execRig) { hostCfg(r.container())["PidsLimit"] = float64(4000) }, workspace.ReasonWorkBody},
		{"no pids limit", pinned, func(r *execRig) { delete(hostCfg(r.container()), "PidsLimit") }, workspace.ReasonWorkBody},
		{"the record says less memory than the container has", pinned, func(r *execRig) {
			rec := r.st.recs[wsA]
			rec.Limits = workspace.Limits{MemoryMiB: 2048, CPUs: 2, PIDs: 1024, DiskGiB: 20}
			r.st.recs[wsA] = rec
		}, workspace.ReasonWorkBody},
		{"no proxy configured", func(t *testing.T) *execRig {
			return newExecRig(t, func(c *Config) { c.Templates = workTemplates(t, "work") })
		}, nil, workspace.ReasonWorkProxy},
		{"the proxy removed (the existing proxy check refuses it first)", pinned, func(r *execRig) { delete(r.d.Containers, ProxyName(wsA)) }, workspace.ReasonUnavailable},
		{"the proxy of another workspace", pinned, func(r *execRig) {
			r.container().Labels["x"] = "y"
			r.d.Containers[ProxyName(wsA)].Labels["cirak.workspace"] = string(wsB)
		}, workspace.ReasonWorkProxy},
	}
	for _, c := range cases {
		r := c.rig(t)
		if c.mut != nil {
			c.mut(r)
		}
		_, err := r.p.ClaudeSpawner(wsA)
		var we *workspace.Error
		if !errors.As(err, &we) || we.Reason != c.want {
			t.Errorf("%s: %v, want %s", c.name, err, c.want)
		}
		if n := len(r.execBodies()); n != 0 {
			t.Errorf("%s: %d execs", c.name, n)
		}
	}
}

// The rights are on the container: a workspace made without them never gets them, whatever its template says later; a template narrowed later takes them away at once.
func TestTheWorkRightsOnlyNarrowAfterTheCreation(t *testing.T) {
	// a workspace made read-only under a template that now says work stays read-only (no silent widening), and a work argv is refused in it
	r := newWorkRig(t, "")
	r.p.cfg.Templates = workTemplates(t, "work")
	sp := r.spawner(t)
	if sp.(interface{ Rights() string }).Rights() != "read" {
		t.Fatal("a workspace made read-only got the work rights from its template")
	}
	s := r.spec()
	s.Argv = workArgv(t)
	if _, err := sp.Start(s); !isReason(err, workspace.ReasonWorkOff) {
		t.Fatalf("a work argv in a read-only workspace: %v", err)
	}
	if n := len(r.execBodies()); n != 0 {
		t.Fatalf("%d execs", n)
	}
	// a workspace made with the rights under a template that now says read (or says nothing) has the read rights
	for _, rights := range []string{"read", ""} {
		w := newWorkRig(t, "work")
		w.p.cfg.Templates = workTemplates(t, rights)
		sp := w.spawner(t)
		if sp.(interface{ Rights() string }).Rights() != "read" {
			t.Errorf("template narrowed to %q: still work", rights)
		}
		s := w.spec()
		s.Argv = workArgv(t)
		if _, err := sp.Start(s); !isReason(err, workspace.ReasonWorkOff) {
			t.Errorf("template narrowed to %q: %v", rights, err)
		}
	}
	// the label is exactly "work": any other value is the read rights
	for _, v := range []string{"", "read", "Work", "work "} {
		w := newWorkRig(t, "work")
		w.container().Labels[LabelRights] = v
		if sp := w.spawner(t); sp.(interface{ Rights() string }).Rights() != "read" {
			t.Errorf("label %q gives the work rights", v)
		}
	}
}

func isReason(err error, reason string) bool {
	var we *workspace.Error
	return errors.As(err, &we) && we.Reason == reason
}

// helpers on the fake daemon's record of the create body (what the daemon reports back)
func mounts(r *execRig) []any { return hostCfg(r.container())["Mounts"].([]any) }

// dupMount reports a second mount identical to the one the container has at dst (same source, same mode): only a repeated destination is wrong with it.
func dupMount(r *execRig, dst string) {
	eachMount(r, dst, func(m map[string]any) {
		c := map[string]any{}
		for k, v := range m {
			c[k] = v
		}
		hostCfg(r.container())["Mounts"] = append(mounts(r), c)
	})
}

func addMount(r *execRig, src, dst string, rw bool) {
	m := map[string]any{"Type": "bind", "Source": src, "Target": dst}
	if !rw {
		m["ReadOnly"] = true
	}
	hostCfg(r.container())["Mounts"] = append(mounts(r), m)
}

func eachMount(r *execRig, dst string, f func(m map[string]any)) {
	for _, x := range mounts(r) {
		if m := x.(map[string]any); m["Target"] == dst {
			f(m)
		}
	}
}

func setMountSource(r *execRig, dst, src string) {
	eachMount(r, dst, func(m map[string]any) { m["Source"] = src })
}
func setMountType(r *execRig, dst, typ string) {
	eachMount(r, dst, func(m map[string]any) { m["Type"] = typ })
}
func setMountRW(r *execRig, dst string, rw bool) {
	eachMount(r, dst, func(m map[string]any) {
		if rw {
			delete(m, "ReadOnly")
		} else {
			m["ReadOnly"] = true
		}
	})
}
func dropMount(r *execRig, dst string) {
	var keep []any
	for _, x := range mounts(r) {
		if x.(map[string]any)["Target"] != dst {
			keep = append(keep, x)
		}
	}
	hostCfg(r.container())["Mounts"] = keep
}

// M1868-2 (task #1879): the workspace of a bound project (ADR-022 A1, a Binding on its record) gets its rights from its template like any other: a work template gives work, a read or
// absent key gives read, and the binding changes nothing about it either way.
func TestABoundProjectsWorkspaceGetsItsRightsFromItsTemplateLikeAnyOther(t *testing.T) {
	for _, c := range []struct{ rights, want string }{{"work", "work"}, {"read", "read"}, {"", "read"}} {
		rights := c.rights
		r := newExecRig(t, func(cf *Config) {
			cf.Templates = workTemplates(t, rights)
			cf.Egress = &EgressConfig{ProxyImage: proxyImage}
			cf.CheckRoot = func(_ context.Context, root string) error { // the rig's own root and the bound project's clone root
				if root == "/srv/work/proj" || root == "/srv/clones/api" {
					return nil
				}
				return errors.New("no")
			}
		})
		for _, d := range []string{"work/sub", "claude"} {
			if err := os.MkdirAll(filepath.Join(r.dir, string(wsB), d), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		ctx := context.Background()
		if _, err := r.p.Create(ctx, workspace.Spec{ID: wsB, Template: "claude-ws", Root: "/srv/clones/api", Binding: workspace.Binding{Project: "api", Remote: "acme/api", Dev: 7, Ino: 99}}); err != nil {
			t.Fatalf("%q: %v", c.rights, err)
		}
		if err := r.p.Start(ctx, wsB); err != nil {
			t.Fatalf("%q: %v", c.rights, err)
		}
		sp, err := r.p.ClaudeSpawner(wsB)
		if err != nil {
			t.Fatalf("%q: a bound project's workspace is refused: %v", c.rights, err)
		}
		if got := sp.(interface{ Rights() string }).Rights(); got != c.want {
			t.Errorf("template rights %q: the bound workspace says %q, want %q", c.rights, got, c.want)
		}
		if _, has := r.d.Containers[ContainerName(wsB)].Labels[LabelRights]; has != (c.want == "work") {
			t.Errorf("template rights %q: the label is there %v", c.rights, has)
		}
	}
}

// R1868-C P3-2: a work argv a spawner has no rights for is refused before any exec with the closed word, as a StartRefusal (the runner reads the word from it, as for every other refusal of Start).
func TestAWorkArgvInAReadSpawnerIsAStartRefusalWithTheClosedWord(t *testing.T) {
	r := newWorkRig(t, "read")
	sp := r.spawner(t)
	s := r.spec()
	s.Argv = workArgv(t)
	_, err := sp.Start(s)
	var sr interface{ StartRefusedWord() string }
	if !errors.As(err, &sr) || sr.StartRefusedWord() != workspace.ReasonWorkOff {
		t.Fatalf("the refusal is %T %v, want a StartRefusal with %s", err, err, workspace.ReasonWorkOff)
	}
	for _, b := range r.execBodies() {
		if strs(b["Cmd"])[1] == "run" {
			t.Fatalf("a run exec was made: %v", b)
		}
	}
}

// R1868-B P3-1 and R1868-C P3-1: the body check itself (not the earlier ownership check of the spawner) refuses a writable settings.json and an opencode secret mount.
func TestThePinnedWorkBodyRefusesAWritableSettingsFileAndAnOpenCodeSecretOnItsOwn(t *testing.T) {
	r := newWorkRig(t, "work")
	tpl, _ := r.p.cfg.Templates.Lookup("claude-ws")
	good, err := r.p.eng.InspectContainer(context.Background(), ContainerName(wsA))
	if err != nil {
		t.Fatal(err)
	}
	if !r.p.pinnedWorkBody(wsA, tpl, workspace.TemplateLimits(tpl), good) {
		t.Fatal("the rig's own container is not the pinned work body")
	}
	rw := good
	rw.Mounts = append([]mountPoint(nil), good.Mounts...)
	for i := range rw.Mounts {
		if rw.Mounts[i].Destination == containerClaude+"/settings.json" {
			rw.Mounts[i].RW = true
		}
	}
	if r.p.pinnedWorkBody(wsA, tpl, workspace.TemplateLimits(tpl), rw) {
		t.Error("a writable settings.json passes the body check")
	}
	oc := good
	oc.Mounts = append(append([]mountPoint(nil), good.Mounts...), mountPoint{Type: "bind", Source: filepath.Join(r.p.cfg.StateDir, string(wsA), "opencode-secret"), Destination: "/run/secrets/opencode"})
	if r.p.pinnedWorkBody(wsA, tpl, workspace.TemplateLimits(tpl), oc) {
		t.Error("an opencode secret mount passes the body check")
	}
}

// D127 item 2 (HOTFIX #1930 part C): /tmp of a workspace is mounted with exec (Docker's default is noexec: Maven's jansi, go test, go run, netty and sqlite natives need it); nosuid and nodev stay.
func TestAWorkspacesTmpHasExecAndKeepsNosuidAndNodev(t *testing.T) {
	for _, rights := range []string{"", "read", "work"} {
		b := BuildBody(func() workspace.Template { x, _ := workTemplates(t, rights).Lookup("claude-ws"); return x }(), wsA, "br", state, "10001", "", "")
		got := b.HostConfig.Tmpfs["/tmp"]
		parts := strings.Split(got, ",")
		if len(b.HostConfig.Tmpfs) != 1 || !slices.Contains(parts, "exec") || slices.Contains(parts, "noexec") || !slices.Contains(parts, "nosuid") || !slices.Contains(parts, "nodev") || !slices.Contains(parts, "size=1g") {
			t.Errorf("rights %q: tmpfs %v", rights, b.HostConfig.Tmpfs)
		}
	}
}

// FIX-1945 (review #1952 P3): the pin accepts the Bridge's own form in any order and nothing wider.
func TestPinnedTmpfsAcceptsTheBodyFormInAnyOrderAndNothingWider(t *testing.T) {
	for _, ok := range []string{WorkTmpfsOptions, "size=1g,nodev,nosuid,exec,rw", "exec,nosuid,nodev,size=512m"} {
		if !pinnedTmpfs(map[string]string{"/tmp": ok}) {
			t.Errorf("%q is refused", ok)
		}
	}
	for _, bad := range []string{"size=1g", "rw,noexec,nosuid,nodev,size=1g", "rw,exec,suid,nodev", "rw,exec,nosuid,dev", "rw,exec,nosuid,nodev,suid", "rw,exec,nosuid,nodev,dev", "rw,exec,nosuid,nodev,mode=1777",
		"rw,exec,exec,nosuid,nodev", "rw,exec,nosuid,nodev,size=1g,size=2g", "rw,exec,nosuid,nodev,noexec", "", "rw,exec,nosuid,nodev,uid=0"} {
		if pinnedTmpfs(map[string]string{"/tmp": bad}) {
			t.Errorf("%q is accepted", bad)
		}
	}
	if pinnedTmpfs(nil) || pinnedTmpfs(map[string]string{"/run": WorkTmpfsOptions}) || pinnedTmpfs(map[string]string{"/tmp": WorkTmpfsOptions, "/run": WorkTmpfsOptions}) {
		t.Error("another tmpfs set is accepted")
	}
}

// FIX-2022-2: the pinned swap is what the daemon records, and it is read from the daemon (GET /info SwapLimit), not assumed.
func TestTheSwapPinnedIsWhatTheDaemonRecordsForItsKernel(t *testing.T) {
	noSwapHost := func(r *execRig) { // the kernel of this host has no swap accounting: the container it made carries -1
		r.d.NoSwapLimit = true
		r.p.mu.Lock()
		r.p.ok = false // the daemon is asked again
		r.p.mu.Unlock()
	}
	for _, c := range []struct {
		name string
		mut  func(*execRig)
		want string // "" = accepted
	}{
		{"no swap accounting and -1 (what the daemon stores)", func(r *execRig) { noSwapHost(r); hostCfg(r.container())["MemorySwap"] = float64(-1) }, ""},
		{"no swap accounting and swap = memory (not what that daemon stores)", func(r *execRig) { noSwapHost(r) }, workspace.ReasonWorkBody},
		{"no swap accounting and no value", func(r *execRig) { noSwapHost(r); delete(hostCfg(r.container()), "MemorySwap") }, workspace.ReasonWorkBody},
		{"swap accounting and -1 (unlimited swap)", func(r *execRig) { hostCfg(r.container())["MemorySwap"] = float64(-1) }, workspace.ReasonWorkBody},
		{"swap accounting and swap = memory", func(r *execRig) {}, ""},
	} {
		r := newWorkRig(t, "work")
		c.mut(r)
		_, err := r.p.ClaudeSpawner(wsA)
		if c.want == "" && err != nil || c.want != "" && !isReason(err, c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}
