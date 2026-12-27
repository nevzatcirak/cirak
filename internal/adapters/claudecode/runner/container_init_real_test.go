package runner

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// HOTFIX-RC23-INIT (task #2006): on rc.22 a run in a container was refused at system/init with IDENTITY_MISMATCH "plugins=4", because only the worker path passed an
// ExtensionPolicy; the machines of a container run passed none, and checkInit then demands no plugin at all. The stand-in CLI of the real-Docker test reported "plugins": [], so CI could
// not see it. The init below is the one the real CLI 2.1.333 printed (the desk's measurement, a dummy token and a local stand-in API, the exact argv of the container create and the
// container work run); the version is the one these tests pin.

// The three version strings of this change, once (FIX-2007, review #2008 P3-2): `2.1.333` is the CLI the desk MEASURED the init on (only the plugin list below comes from it); `2.1.322` is the
// version the runner tests' fakes allow (`AllowedVersions` in every harness here), so the init of these tests carries it; `2.1.325` is the version the real-Docker rig pins and the stand-in CLI
// (`cmd/cirak/testdata/realclaude`) prints. The init's plugin list does not depend on any of them.
const (
	testInitVersion = "2.1.322"
	rigPinVersion   = "2.1.325"
)

const realBuiltinPlugins = `[{"name":"cc-plugin-agents-md","path":"builtin","source":"cc-plugin-agents-md@builtin"},{"name":"cc-plugin-privacy","path":"builtin","source":"cc-plugin-privacy@builtin"},` +
	`{"name":"cc-plugin-plugin-authoring","path":"builtin","source":"cc-plugin-plugin-authoring@builtin"},{"name":"cc-plugin-verbs","path":"builtin","source":"cc-plugin-verbs@builtin"}]`

// realInit is the real init event with the plugins and servers given as JSON lists.
func realInit(uuid, cwd, tools, mcp, plugins string) string {
	return realInitMode(uuid, cwd, tools, mcp, plugins, "dontAsk")
}

func realInitMode(uuid, cwd, tools, mcp, plugins, mode string) string {
	return fmt.Sprintf(`{"type":"system","subtype":"init","session_id":%q,"cwd":%q,"claude_code_version":%q,"tools":%s,"mcp_servers":%s,"plugins":%s,"apiKeySource":"none","permissionMode":%q}`,
		uuid, cwd, testInitVersion, tools, mcp, plugins, mode)
}

const (
	realUIInvalidate = `{"type":"system","subtype":"ui_invalidate"}`
	realRateLimit    = `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1770000000}}`
)

// A create in a workspace's container, read and work rights alike (the bootstrap is toolless either way), accepts the real init: the four builtin plugins are in the baseline.
func TestAContainerCreateAcceptsTheRealInitWithItsFourBuiltinPlugins(t *testing.T) {
	for _, rights := range []string{"read", "work"} {
		h, vs, w := wsCreateHarness(t, newUUID1)
		vs.rights = rights
		dir := filepath.Join(w.work, "proj")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		ch := h.start(dir)
		c := h.sp.child(t, dir)
		c.emit(realUIInvalidate) // create prints this before init
		c.emit(realInit(newUUID1, "/work/proj", `[]`, `[]`, realBuiltinPlugins))
		c.emit(realRateLimit)
		w.wsSession(t, "proj", newUUID1)
		c.emit(bootstrapResult(newUUID1))
		c.finish(Exit{Code: 0})
		o := await(t, ch)
		if o.err != nil || o.res.Outcome != "completed" || !o.res.Admitted || o.res.IdentityMismatch || o.res.ExtensionsUnapproved {
			t.Errorf("%s: the real init of the container create: %+v %v", rights, o.res, o.err)
		}
	}
}

// A run in a container, read (the read tools) and work (the six work tools), accepts the real init.
func TestAContainerRunAcceptsTheRealInitWithItsFourBuiltinPlugins(t *testing.T) {
	for _, rights := range []string{"read", "work"} {
		h, _, w := wsHarness(t, nil)
		tools := `["Read","Glob","Grep"]`
		if rights == "work" {
			fakeRights(h, "work")
			tools = `["Bash","Edit","Glob","Grep","Read","Write"]`
		}
		dir, _ := w.wsSession(t, "sub", rootUUID)
		x, _, err := h.send(rootUUID, "a prompt", "key-realinit-"+rights+"-1")
		if err != nil {
			t.Fatalf("%s: the run was refused: %v", rights, err)
		}
		c := h.sp.child(t, dir)
		mode := "default" // the read run's permission mode; the work run's is bypassPermissions (D153)
		if rights == "work" {
			mode = "bypassPermissions"
		}
		c.emit(realInitMode(rootUUID, "/work/sub", tools, `[]`, realBuiltinPlugins, mode))
		c.emit(realRateLimit)
		c.emit(`{"type":"result","subtype":"success","is_error":false,"num_turns":2,"session_id":"` + rootUUID + `","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
		c.finish(Exit{Code: 0})
		if y := h.wait(x.ID); y.State != "completed" {
			t.Errorf("%s: the real init of the container run: %+v", rights, y)
		}
	}
}

// What stays refused in a container (D81: the baseline is the whole approved set there): a plugin that is not a builtin of the baseline, and any MCP server. The refusal names the
// plugins and says no worker command, because a container run has no worker to approve anything for; it is not a session that works.
func TestAContainerCreateStillRefusesAnUnknownPluginAndAnMCPServerAndSaysWhichOnes(t *testing.T) {
	five := strings.TrimSuffix(realBuiltinPlugins, "]") + `,{"name":"cc-plugin-unknown","path":"builtin","source":"cc-plugin-unknown@builtin"}]`
	for name, init := range map[string]string{
		"a fifth plugin": realInit(newUUID1, "/work/proj", `[]`, `[]`, five),
		"an MCP server":  realInit(newUUID1, "/work/proj", `[]`, `[{"name":"srv","status":"connected"}]`, realBuiltinPlugins),
	} {
		h, _, w := wsCreateHarness(t, newUUID1)
		dir := filepath.Join(w.work, "proj")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		ch := h.start(dir)
		c := h.sp.child(t, dir)
		c.emit(init)
		c.finish(Exit{Code: 0})
		o := await(t, ch)
		if o.res.Outcome == "completed" || o.res.Admitted {
			t.Errorf("%s: accepted: %+v %v", name, o.res, o.err)
			continue
		}
		if !o.res.ExtensionsUnapproved || o.res.Worker != "" || len(o.res.ExtensionNames) == 0 || o.res.IdentityMismatch {
			t.Errorf("%s: not reported as an extension refusal of a container (names, no worker): %+v", name, o.res)
		}
		if name == "a fifth plugin" && (len(o.res.ExtensionNames) != 1 || o.res.ExtensionNames[0] != "cc-plugin-unknown") {
			t.Errorf("%s: the refused names %v", name, o.res.ExtensionNames)
		}
	}
}

// A wrong init that is not an extension keeps the identity word, and the result carries the closed failed check so that the message can name it.
func TestAnIdentityMismatchInAContainerCarriesTheFailedCheck(t *testing.T) {
	h, _, w := wsCreateHarness(t, newUUID1)
	dir := filepath.Join(w.work, "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ch := h.start(dir)
	c := h.sp.child(t, dir)
	c.emit(bootstrapInit(newUUID1, dir)) // names the host path
	c.finish(Exit{Code: 0})
	o := await(t, ch)
	if !o.res.IdentityMismatch || !strings.Contains(o.res.InitDetail, "cwd") {
		t.Errorf("the result does not carry the failed check: %+v", o.res)
	}
}

// The stand-in CLI of the real-Docker test (cmd/cirak/testdata/realclaude) reports the real init: this test builds it, runs it as the container create does, and feeds its output to
// the machine a container create uses and to the machine rc.22 used (no policy). With the stand-in of rc.22 ("plugins": []) both accepted it, which is why CI never saw the refusal.
func TestTheStandInCLIReportsTheRealInitAndOnlyTheContainerPolicyAcceptsIt(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "claude")
	build := exec.Command("go", "build", "-o", bin, "github.com/nevzatcirak/cirak/cmd/cirak/testdata/realclaude")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the stand-in: %v\n%s", err, out)
	}
	if out, err := exec.Command(bin, "--version").Output(); err != nil || !strings.HasPrefix(string(out), rigPinVersion+" ") {
		t.Fatalf("the stand-in's version: %q %v", out, err)
	}
	work := filepath.Join(tmp, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	const uuid = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	cmd := exec.Command(bin, "--session-id", uuid, "--permission-mode", "dontAsk", "-p")
	cmd.Dir, cmd.Stdin = work, strings.NewReader("hello")
	cmd.Env = append(os.Environ(), "CLAUDE_CONFIG_DIR="+filepath.Join(tmp, "cfg"))
	stdout, err := cmd.Output()
	if err != nil {
		t.Fatalf("the stand-in's create: %v\n%s", err, stdout)
	}
	lines := strings.Split(strings.TrimSpace(string(stdout)), "\n")
	if len(lines) < 3 || !strings.Contains(lines[0], `"ui_invalidate"`) || !strings.Contains(lines[1], `"init"`) || !strings.Contains(lines[2], `"rate_limit_event"`) {
		t.Fatalf("the stand-in's create does not print ui_invalidate, init, rate_limit_event in that order: %q", lines)
	}
	if n := strings.Count(lines[1], `@builtin"`); n != 4 {
		t.Fatalf("the stand-in's init lists %d builtin plugins, want 4: %s", n, lines[1])
	}
	versions := []string{rigPinVersion} // the real-Docker rig pins this version; the stand-in must report it
	feed := func(m *claudecode.Machine) claudecode.Verdict {
		for _, l := range lines {
			m.Feed(claudecode.Step{Kind: claudecode.StepLine, Event: claudecode.DecodeLine([]byte(l))})
		}
		return m.Verdict()
	}
	old := feed(claudecode.NewMachine(claudecode.Config{RequestedUUID: uuid, CanonicalRoot: work, AllowedVersions: versions, Tools: []string{}, PermissionMode: "dontAsk",
		FailOnExtensionRefusal: true, ReleaseRefusalByCheck: true}))
	if old.InitDetail != "plugins=4" || old.Reason != "IDENTITY_MISMATCH" {
		t.Errorf("the machine of rc.22 on the real init: %q %q (the stand-in does not reproduce the refusal)", old.Reason, old.InitDetail)
	}
	if v := feed(containerCreateMachine(uuid, work, versions)); v.InitDetail != "" || v.Reason == "IDENTITY_MISMATCH" || v.Reason == "EXTENSIONS_UNAPPROVED" {
		t.Errorf("the container create machine refuses the real init: %q %q", v.Reason, v.InitDetail)
	}
}

// A run (not a create) in a container refused for an extension says which plugin and names no worker command.
func TestAContainerRunRefusedForAnExtensionNamesThePluginAndNoApproveCommand(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	dir, _ := w.wsSession(t, "sub", rootUUID)
	x, _, err := h.send(rootUUID, "a prompt", "key-realinit-refuse-1")
	if err != nil {
		t.Fatal(err)
	}
	c := h.sp.child(t, dir)
	five := strings.TrimSuffix(realBuiltinPlugins, "]") + `,{"name":"cc-plugin-unknown","path":"builtin","source":"cc-plugin-unknown@builtin"}]`
	c.emit(realInitMode(rootUUID, "/work/sub", `["Read","Glob","Grep"]`, `[]`, five, "default"))
	c.finish(Exit{Code: 0})
	y := h.wait(x.ID)
	if y.State == "completed" || !strings.Contains(y.Error, "cc-plugin-unknown") || strings.Contains(y.Error, "cirak claude extensions approve") || strings.Contains(y.Error, "<worker>") {
		t.Errorf("the refused run: state %q error %q", y.State, y.Error)
	}
}

// FIX-2007 (review #2008 P2-1): a container's policy approves no MCP server at all, so an `mcp__<server>__<tool>` in the init's tools is an extra tool there, never exempt: the run is
// refused (the argv's --strict-mcp-config and --disallowedTools mcp__* are what the init proves the CLI obeyed).
func TestAContainerCreateRefusesAnMCPToolInTheInit(t *testing.T) {
	for _, rights := range []string{"read", "work"} {
		h, vs, w := wsCreateHarness(t, newUUID1)
		vs.rights = rights
		dir := filepath.Join(w.work, "proj")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		ch := h.start(dir)
		c := h.sp.child(t, dir)
		c.emit(realInit(newUUID1, "/work/proj", `["mcp__srv__exec"]`, `[]`, realBuiltinPlugins))
		c.emit(bootstrapResult(newUUID1))
		c.finish(Exit{Code: 0})
		o := await(t, ch)
		if o.err != nil || o.res.Outcome == "completed" || o.res.Admitted || !o.res.IdentityMismatch {
			t.Errorf("%s: an mcp__ tool in a container create was accepted: %+v %v", rights, o.res, o.err)
		}
	}
}

func TestAContainerRunRefusesAnMCPToolInTheInit(t *testing.T) {
	for _, rights := range []string{"read", "work"} {
		h, _, w := wsHarness(t, nil)
		tools, mode := `["Read","Glob","Grep","mcp__srv__exec"]`, "default"
		if rights == "work" {
			fakeRights(h, "work")
			tools, mode = `["Bash","Edit","Glob","Grep","Read","Write","mcp__srv__exec"]`, "bypassPermissions"
		}
		dir, _ := w.wsSession(t, "sub", rootUUID)
		x, _, err := h.send(rootUUID, "a prompt", "key-mcptool-"+rights+"-1")
		if err != nil {
			t.Fatalf("%s: the run was refused before it started: %v", rights, err)
		}
		c := h.sp.child(t, dir)
		c.emit(realInitMode(rootUUID, "/work/sub", tools, `[]`, realBuiltinPlugins, mode))
		c.emit(`{"type":"result","subtype":"success","is_error":false,"num_turns":2,"session_id":"` + rootUUID + `","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
		c.finish(Exit{Code: 0})
		if y := h.wait(x.ID); y.State == "completed" {
			t.Errorf("%s: an mcp__ tool in a container run was accepted: %+v", rights, y)
		}
	}
}
