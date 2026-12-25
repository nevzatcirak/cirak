package docker

// ADR-038 A1 slice VP1 (task #1377): Cirak's parts come from a read-only volume. The volume is a directory built by the operator and pinned by digest in the template
// (`apps.volume`); the provider checks the tree against the pin at create and at start, mounts it read-only at /opt/cirak in every workspace, runs the wrapper and the
// Claude CLI from it (W4's image-supplied paths are superseded), and refuses at start an app that cannot run from it in the workspace's image. Fakes only: an in-memory
// tree (fstest.MapFS), the fake file system and the fake daemon; no real daemon, no image.

import (
	"context"
	"encoding/json"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

const appsDir = "/srv/cirak-apps"

func mf(data string, mode fs.FileMode) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte(data), Mode: mode}
}

// goodTree is a clean volume: the wrapper and the three apps, executable, nothing writable by group or others.
func goodTree() fstest.MapFS {
	return fstest.MapFS{
		"bin":                  {Mode: fs.ModeDir | 0o755},
		"bin/cirak-ws-run":     mf("w", 0o755),
		"bin/claude":           mf("c", 0o755),
		"bin/cirak-ws-agent":   mf("a", 0o755),
		"bin/code-server":      mf("s", 0o755),
		"lib/code-server/x.js": mf("js", 0o644),
	}
}

func digestOf(t *testing.T, fsys fs.FS) string {
	t.Helper()
	d, err := VolumeDigest(fsys)
	if err != nil {
		t.Fatalf("VolumeDigest: %v", err)
	}
	return d
}

var digestForm = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// The digest is pinned by a computed number (the algorithm of apps.go, reproduced independently): the sorted listing of the tree, a line per directory (path, permission
// bits) and per file (path, permission bits, size, content hash), hashed.
func TestVolumeDigestIsPinnedByAComputedNumber(t *testing.T) {
	small := fstest.MapFS{"bin": {Mode: fs.ModeDir | 0o755}, "bin/cirak-ws-run": mf("w", 0o755), "bin/claude": mf("c", 0o755)}
	const want = "sha256:dcc52ac0e59b77a167bb515e5fadf99874b90b506fda303f76f412b7617f75bd"
	if got := digestOf(t, small); got != want {
		t.Errorf("digest = %s, want %s", got, want)
	}
	if !digestForm.MatchString(digestOf(t, goodTree())) {
		t.Error("the digest is not sha256:<64 hex>")
	}
}

func TestVolumeDigestIsDeterministicAndCoversContentModePathAndEntries(t *testing.T) {
	base := digestOf(t, goodTree())
	if again := digestOf(t, goodTree()); again != base {
		t.Fatal("the same tree gave two digests")
	}
	for name, mod := range map[string]func(fstest.MapFS){
		"content":      func(m fstest.MapFS) { m["bin/claude"] = mf("C", 0o755) },
		"mode":         func(m fstest.MapFS) { m["bin/claude"] = mf("c", 0o555) },
		"renamed":      func(m fstest.MapFS) { m["bin/claude2"] = m["bin/claude"]; delete(m, "bin/claude") },
		"extra file":   func(m fstest.MapFS) { m["bin/extra"] = mf("", 0o644) },
		"extra dir":    func(m fstest.MapFS) { m["empty"] = &fstest.MapFile{Mode: fs.ModeDir | 0o755} },
		"dir mode":     func(m fstest.MapFS) { m["bin"] = &fstest.MapFile{Mode: fs.ModeDir | 0o555} },
		"file removed": func(m fstest.MapFS) { delete(m, "lib/code-server/x.js") },
	} {
		m := goodTree()
		mod(m)
		if got := digestOf(t, m); got == base {
			t.Errorf("%s: the digest did not change", name)
		}
	}
}

func allApps() workspace.Apps { return workspace.Apps{CodeServer: true, Agent: true, ClaudeCLI: true} }

func TestAVolumeTreeThatIsNotCleanIsRefused(t *testing.T) {
	if err := CheckVolume(goodTree(), allApps(), digestOf(t, goodTree())); err != nil {
		t.Fatalf("a clean tree was refused: %v", err)
	}
	cases := map[string]func(fstest.MapFS){
		"symlink": func(m fstest.MapFS) {
			m["bin/link"] = &fstest.MapFile{Mode: fs.ModeSymlink | 0o777, Data: []byte("claude")}
		},
		"setuid":               func(m fstest.MapFS) { m["bin/su"] = mf("x", 0o755|fs.ModeSetuid) },
		"setgid":               func(m fstest.MapFS) { m["bin/sg"] = mf("x", 0o755|fs.ModeSetgid) },
		"sticky dir":           func(m fstest.MapFS) { m["t"] = &fstest.MapFile{Mode: fs.ModeDir | fs.ModeSticky | 0o755} },
		"group writable file":  func(m fstest.MapFS) { m["lib/code-server/x.js"] = mf("js", 0o664) },
		"world writable file":  func(m fstest.MapFS) { m["lib/code-server/x.js"] = mf("js", 0o646) },
		"group writable dir":   func(m fstest.MapFS) { m["bin"] = &fstest.MapFile{Mode: fs.ModeDir | 0o775} },
		"world writable dir":   func(m fstest.MapFS) { m["lib"] = &fstest.MapFile{Mode: fs.ModeDir | 0o757} },
		"device":               func(m fstest.MapFS) { m["dev"] = &fstest.MapFile{Mode: fs.ModeDevice | 0o644} },
		"named pipe":           func(m fstest.MapFS) { m["fifo"] = &fstest.MapFile{Mode: fs.ModeNamedPipe | 0o644} },
		"socket":               func(m fstest.MapFS) { m["sock"] = &fstest.MapFile{Mode: fs.ModeSocket | 0o644} },
		"wrapper missing":      func(m fstest.MapFS) { delete(m, "bin/cirak-ws-run") },
		"wrapper not exec":     func(m fstest.MapFS) { m["bin/cirak-ws-run"] = mf("w", 0o644) },
		"claude missing":       func(m fstest.MapFS) { delete(m, "bin/claude") },
		"claude not exec":      func(m fstest.MapFS) { m["bin/claude"] = mf("c", 0o644) },
		"agent missing":        func(m fstest.MapFS) { delete(m, "bin/cirak-ws-agent") },
		"code-server missing":  func(m fstest.MapFS) { delete(m, "bin/code-server") },
		"entry is a directory": func(m fstest.MapFS) { delete(m, "bin/claude"); m["bin/claude/x"] = mf("x", 0o755) },
		"empty":                func(m fstest.MapFS) { clear(m) },
	}
	for name, mod := range cases {
		m := goodTree()
		mod(m)
		pin, derr := VolumeDigest(m)
		if derr != nil {
			continue // the digest itself refuses the tree: the check cannot be reached with a pin
		}
		if err := CheckVolume(m, allApps(), pin); err == nil {
			t.Errorf("%s: a tree that is not clean was accepted", name)
		}
	}
}

func TestAnAppThatIsNotEnabledNeedsNoEntrypoint(t *testing.T) {
	m := goodTree()
	delete(m, "bin/cirak-ws-agent")
	delete(m, "bin/code-server")
	if err := CheckVolume(m, workspace.Apps{ClaudeCLI: true}, digestOf(t, m)); err != nil {
		t.Errorf("claude only: %v", err)
	}
	if err := CheckVolume(m, workspace.Apps{Agent: true}, digestOf(t, m)); err == nil {
		t.Error("the agent is enabled and has no entrypoint")
	}
}

func TestAPinThatIsNotTheTreesDigestIsRefused(t *testing.T) {
	for name, pin := range map[string]string{"another tree": digestOf(t, fstest.MapFS{"bin/cirak-ws-run": mf("w", 0o755)}), "empty": "", "no prefix": strings.TrimPrefix(digestOf(t, goodTree()), "sha256:"), "upper": strings.ToUpper(digestOf(t, goodTree()))} {
		if err := CheckVolume(goodTree(), allApps(), pin); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestAVolumeBeyondTheBoundsIsRefused(t *testing.T) {
	m := goodTree()
	for i := 0; i <= maxVolumeEntries; i++ {
		m["many/"+strings.Repeat("a", 3)+string(rune('a'+i%26))+string(rune('a'+(i/26)%26))+string(rune('a'+(i/676)%26))+string(rune('a'+(i/17576)%26))] = mf("", 0o644)
	}
	if _, err := VolumeDigest(m); err == nil {
		t.Error("a tree with more than the bound of entries was accepted")
	}
}

// ---- the rig ---------------------------------------------------------------------------------------------------------------------------------------------------

// appsTemplates is a format 2 file with two templates: `claude-ws` (all three apps, the volume pinned) and `plain` (no apps).
func appsTemplates(t *testing.T, pin string, apps string) *workspace.Templates {
	t.Helper()
	vol := ""
	if pin != "" {
		vol = `,"volume":"` + pin + `"`
	}
	body := func(extra string) string {
		return `"version":1,"image":"` + image + `","harnesses":["claudecode"],"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}` + extra
	}
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"claude-ws":{` + body(`,"toolchain":{"source":"image"},"apps":{`+apps+vol+`}`) + `},"plain":{` + body("") + `}}}`))
	if err != nil {
		t.Fatalf("templates: %v", err)
	}
	return ts
}

const allAppsJSON = `"code_server":true,"agent":true,"claude_cli":true`

type appsRig struct {
	*rig
	tree fstest.MapFS
}

// newAppsRig is a rig whose provider has the volume directory (owned by the Bridge's uid, 0755), the in-memory tree behind it and the `claude-ws` template pinned to it.
func newAppsRig(t *testing.T, apps string, mod func(*Config)) *appsRig {
	t.Helper()
	tree := goodTree()
	pin := digestOf(t, tree)
	ar := &appsRig{tree: tree}
	r := newRig(t, func(c *Config) {
		c.Templates = appsTemplates(t, pin, apps)
		c.AppsDir = appsDir
		c.AppsFS = func(string) fs.FS { return ar.tree }
		c.FS.(*fakeFS).dirTree(appsDir, FileInfo{Mode: os.ModeDir | 0o755, UID: 1000, GID: 1000})
		if mod != nil {
			mod(c)
		}
	})
	ar.rig = r
	r.d.ImageStays = false // a Debian image: its own command (`bash`) ends at once, so only a body that names its main process stays up (IDLE-MAIN)
	return ar
}

var claudeSpec = workspace.Spec{ID: wsA, Root: "/srv/work/proj", Template: "claude-ws"}

func containerMounts(t *testing.T, r *rig) []map[string]any {
	t.Helper()
	r.d.Mu.Lock()
	defer r.d.Mu.Unlock()
	c := r.d.Containers[ContainerName(wsA)]
	if c == nil {
		t.Fatal("no container was created")
	}
	hc, _ := c.Body["HostConfig"].(map[string]any)
	var out []map[string]any
	for _, m := range hc["Mounts"].([]any) {
		out = append(out, m.(map[string]any))
	}
	return out
}

// ---- the mount (read-only in every generated spec) ----------------------------------------------------------------------------------------------------------

func TestTheVolumeIsMountedReadOnlyAtItsFixedPath(t *testing.T) {
	r := newAppsRig(t, allAppsJSON, nil)
	if _, err := r.p.Create(context.Background(), claudeSpec); err != nil {
		t.Fatal(err)
	}
	var found []map[string]any
	for _, m := range containerMounts(t, r.rig) {
		if m["Target"] == AppsMount {
			found = append(found, m)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d mounts at %s, want exactly 1", len(found), AppsMount)
	}
	m := found[0]
	if m["Type"] != "bind" || m["Source"] != appsDir || m["ReadOnly"] != true {
		t.Errorf("the volume mount is %v, want a read-only bind of %s", m, appsDir)
	}
}

// BuildBody is the one place a mount is made: for every template shape, with and without a secret, every mount that carries the volume (by target or by source) is
// read-only, and a body without a volume has none.
func TestEveryGeneratedBodyMountsTheVolumeReadOnly(t *testing.T) {
	tpl := goTemplate(t)
	for _, secret := range []string{"", state + "/" + string(wsA) + "/opencode.password"} {
		for _, dir := range []string{"", appsDir} {
			b := BuildBody(tpl, wsA, bridg, state, "10001", secret, dir)
			raw, _ := json.Marshal(b)
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			n := 0
			for _, x := range m["HostConfig"].(map[string]any)["Mounts"].([]any) {
				mm := x.(map[string]any)
				carries := strings.HasPrefix(mm["Target"].(string), AppsMount) || (dir != "" && strings.HasPrefix(mm["Source"].(string), dir))
				if carries {
					n++
					if mm["ReadOnly"] != true {
						t.Errorf("secret=%q dir=%q: the volume is mounted writable: %v", secret, dir, mm)
					}
				}
			}
			if (dir != "") != (n == 1) {
				t.Errorf("secret=%q dir=%q: %d volume mounts", secret, dir, n)
			}
		}
	}
}

func TestATemplateWithoutAppsGetsNoVolumeMount(t *testing.T) {
	r := newAppsRig(t, allAppsJSON, nil)
	if _, err := r.p.Create(context.Background(), workspace.Spec{ID: wsA, Root: "/srv/work/proj", Template: "plain"}); err != nil {
		t.Fatal(err)
	}
	for _, m := range containerMounts(t, r.rig) {
		if strings.HasPrefix(m["Target"].(string), AppsMount) || m["Source"] == appsDir {
			t.Errorf("a template without apps got the volume: %v", m)
		}
	}
}

// ---- the configuration -----------------------------------------------------------------------------------------------------------------------------------------

func TestTheProviderRefusesAnUnsafeVolumeDirectoryAtStart(t *testing.T) {
	d := FileInfo{Mode: os.ModeDir | 0o755, UID: 1000, GID: 1000}
	cases := map[string]struct {
		dir  string
		info *FileInfo // nil: the path does not exist
	}{
		"relative":           {"srv/apps", &d},
		"not clean":          {"/srv/apps/../apps", &d},
		"root":               {"/", &d},
		"missing":            {"/srv/none", nil},
		"inside the state":   {state + "/apps", &d},
		"is the state":       {state, &d},
		"contains the state": {"/var/lib/cirak", &d},
		"a symlink":          {"/srv/apps", &FileInfo{Mode: os.ModeSymlink | 0o777, UID: 1000}},
		"a file":             {"/srv/apps", &FileInfo{Mode: 0o755, UID: 1000}},
		"not the bridge's":   {"/srv/apps", &FileInfo{Mode: os.ModeDir | 0o755, UID: 1234, GID: 1000}},
		"root's":             {"/srv/apps", &FileInfo{Mode: os.ModeDir | 0o755, UID: 0, GID: 0}},
		"group writable":     {"/srv/apps", &FileInfo{Mode: os.ModeDir | 0o775, UID: 1000, GID: 1000}},
		"world writable":     {"/srv/apps", &FileInfo{Mode: os.ModeDir | 0o757, UID: 1000, GID: 1000}},
		"setgid":             {"/srv/apps", &FileInfo{Mode: os.ModeDir | os.ModeSetgid | 0o755, UID: 1000, GID: 1000}},
	}
	for name, c := range cases {
		d := newFakeDaemon(t)
		fsx := newFakeFS()
		fsx.socket(d.Socket, 1005)
		if c.info != nil {
			fsx.dirTree(c.dir, *c.info)
		}
		st := &memState{}
		_, err := New(Config{Socket: d.Socket, BridgeID: bridg, StateDir: state, BridgeUID: 1000, Templates: appsTemplates(t, digestOf(t, goodTree()), allAppsJSON),
			Registry: workspace.NewRegistry(st), MaxWorkspaces: 8, FS: fsx, Peer: func(net.Conn) (uint32, error) { return 1005, nil }, AppsDir: c.dir})
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonAppsVolume)
		_ = name
	}
}

func TestACleanVolumeDirectoryIsAccepted(t *testing.T) {
	newAppsRig(t, allAppsJSON, nil) // New succeeds (t.Fatal otherwise)
}

// ---- the pin -----------------------------------------------------------------------------------------------------------------------------------------------------

func TestCreateRefusesATemplateWithAppsAndNoPinOrNoVolume(t *testing.T) {
	for name, mod := range map[string]func(*Config){
		"no pin":        func(c *Config) { c.Templates = appsTemplates(t, "", allAppsJSON) },
		"no volume dir": func(c *Config) { c.AppsDir = "" },
		"wrong pin": func(c *Config) {
			c.Templates = appsTemplates(t, digestOf(t, fstest.MapFS{"bin/cirak-ws-run": mf("w", 0o755)}), allAppsJSON)
		},
	} {
		r := newAppsRig(t, allAppsJSON, mod)
		_, err := r.p.Create(context.Background(), claudeSpec)
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonAppsVolume)
		if r.d.HasContainer(ContainerName(wsA)) {
			t.Errorf("%s: a container was created", name)
		}
		_ = name
	}
}

func TestStartRefusesAVolumeThatChangedSinceItWasPinned(t *testing.T) {
	r := newAppsRig(t, allAppsJSON, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, claudeSpec); err != nil {
		t.Fatal(err)
	}
	r.tree["bin/claude"] = mf("evil", 0o755) // the operator's directory changed under the pin
	err := r.p.Start(ctx, wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonAppsVolume)
	if r.d.Started(ContainerName(wsA)) {
		t.Error("the container was started on a volume that is not the pinned one")
	}
}

// ---- the start-time refusal of an app that cannot run ----------------------------------------------------------------------------------------------------------

var probeOrder = [][]string{
	{WrapperPath, "version"},
	{ClaudePath, "--version"},
	{AgentPath, "--version"},
	{CodeServerPath, "--version"},
}

func TestStartRunsEveryEnabledAppFromTheVolumeAndOnlyThose(t *testing.T) {
	for name, c := range map[string]struct {
		apps string
		want [][]string
	}{
		"all":         {allAppsJSON, probeOrder},
		"claude only": {`"claude_cli":true`, [][]string{probeOrder[0], probeOrder[1]}},
		"agent only":  {`"agent":true`, [][]string{probeOrder[0], probeOrder[2]}},
		"code-server": {`"code_server":true`, [][]string{probeOrder[0], probeOrder[3]}},
	} {
		r := newAppsRig(t, c.apps, nil)
		ctx := context.Background()
		if _, err := r.p.Create(ctx, claudeSpec); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := r.p.Start(ctx, wsA); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var got [][]string
		for _, b := range r.d.ExecCmds() {
			got = append(got, b)
		}
		if len(got) != len(c.want) {
			t.Fatalf("%s: probes %v, want %v", name, got, c.want)
		}
		for i := range got {
			if strings.Join(got[i], " ") != strings.Join(c.want[i], " ") {
				t.Errorf("%s: probe %d = %v, want %v", name, i, got[i], c.want[i])
			}
		}
		if s, _ := r.p.Status(ctx, wsA); s != workspace.StatusRunning {
			t.Errorf("%s: status %v", name, s)
		}
	}
}

func TestAnAppThatCannotRunRefusesTheStartWithTheReasonAndStopsTheContainer(t *testing.T) {
	for _, bad := range []string{WrapperPath, ClaudePath, AgentPath, CodeServerPath} {
		r := newAppsRig(t, allAppsJSON, nil)
		ctx := context.Background()
		if _, err := r.p.Create(ctx, claudeSpec); err != nil {
			t.Fatal(err)
		}
		r.d.Mu.Lock()
		r.d.AppExit = map[string]int{bad: 127}
		r.d.Mu.Unlock()
		err := r.p.Start(ctx, wsA)
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonAppCannotRun)
		if strings.Contains(err.Error(), "DAEMONSECRET") || strings.Contains(err.Error(), bad) {
			t.Errorf("%s: the refusal carries the program's output or a path: %v", bad, err)
		}
		if r.d.Running(ContainerName(wsA)) {
			t.Errorf("%s: the container still runs after the refusal", bad)
		}
		if s, _ := r.p.Status(ctx, wsA); s == workspace.StatusRunning {
			t.Errorf("%s: the workspace is reported running", bad)
		}
		// the image cannot run this app: nothing is installed into it, and a second start asks again
		r.d.Mu.Lock()
		r.d.AppExit = nil
		r.d.Mu.Unlock()
		if err := r.p.Start(ctx, wsA); err != nil {
			t.Errorf("%s: a start after the app runs again failed: %v", bad, err)
		}
	}
}

func TestAnAppProbeThatTheDaemonCannotRunIsUnavailableNotTheAppsFault(t *testing.T) {
	r := newAppsRig(t, allAppsJSON, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, claudeSpec); err != nil {
		t.Fatal(err)
	}
	r.d.Mu.Lock()
	r.d.FailExecStart = true
	r.d.Mu.Unlock()
	err := r.p.Start(ctx, wsA)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	if r.d.Running(ContainerName(wsA)) {
		t.Error("the container still runs after a failed probe")
	}
}

func TestATemplateWithoutAppsIsStartedWithoutAProbe(t *testing.T) {
	r := newAppsRig(t, allAppsJSON, nil)
	r.d.ImageStays = true // the template names no main process of ours: only an image whose own command stays up keeps it running (IDLE-MAIN)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, workspace.Spec{ID: wsA, Root: "/srv/work/proj", Template: "plain"}); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if c := r.d.ExecCmds(); len(c) != 0 {
		t.Errorf("a template without apps ran probes: %v", c)
	}
}

// ---- the wrapper and the Claude CLI come from the volume (W4's image paths are superseded) ------------------------------------------------------------------------

func TestTheWrapperAndTheClaudeCLIRunFromTheVolumeNeverFromTheImage(t *testing.T) {
	r := newExecRig(t, nil)
	c, err := r.spawner(t).Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	_ = c.CloseStdin()
	waitExit(t, c, 20*time.Second)
	b := r.execBodies()
	if len(b) != 1 {
		t.Fatalf("%d run execs, want 1", len(b))
	}
	cmd := strs(b[0]["Cmd"])
	if cmd[0] != "/opt/cirak/bin/cirak-ws-run" || cmd[5] != "/opt/cirak/bin/claude" {
		t.Errorf("the run is %v: the wrapper and claude must be the volume's", cmd[:6])
	}
	for _, q := range r.d.ExecCmds() {
		for _, a := range q[:1] {
			if strings.HasPrefix(a, "/usr/") {
				t.Errorf("an exec runs %s from the image", a)
			}
		}
	}
}

func TestTheSpawnerNeedsTheClaudeAppFromTheVolumeAndNeverFallsBackToTheImage(t *testing.T) {
	for name, c := range map[string]struct{ apps, template string }{
		"agent only":       {`"agent":true`, "claude-ws"},
		"claude, no agent": {`"claude_cli":true`, "claude-ws"}, // AG1: Claude in a workspace does not ship without the agent's scan
		"code-server only": {`"code_server":true`, "claude-ws"},
		"no apps":          {allAppsJSON, "plain"},
	} {
		r := newAppsRig(t, c.apps, func(cfg *Config) { cfg.ClaudeRunMax = time.Second })
		if _, err := r.p.Create(context.Background(), workspace.Spec{ID: wsA, Root: "/srv/work/proj", Template: c.template}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_, err := r.p.ClaudeSpawner(wsA)
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonAppsVolume)
		_ = name
	}
}

func TestTheSpawnerIsRefusedWhenTheVolumeNoLongerMatchesItsPin(t *testing.T) {
	r := newAppsRig(t, `"claude_cli":true`, func(cfg *Config) { cfg.ClaudeRunMax = time.Second })
	if _, err := r.p.Create(context.Background(), claudeSpec); err != nil {
		t.Fatal(err)
	}
	r.tree["bin/claude"] = mf("evil", 0o755)
	_, err := r.p.ClaudeSpawner(wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonAppsVolume)
}

// dirTree puts a path in the fake tree with the given info and root's 0755 directories above it, as on a host.
func (f *fakeFS) dirTree(path string, leaf FileInfo) {
	f.files[path] = leaf
	for d := filepath.Dir(path); ; d = filepath.Dir(d) {
		if _, ok := f.files[d]; !ok {
			f.files[d] = FileInfo{Mode: os.ModeDir | 0o755}
		}
		if d == "/" || d == "." {
			break
		}
	}
}

// Every ancestor of the volume directory is root's or the Bridge's, a real directory, and not writable by group or others: whoever could write one could swap the volume.
func TestTheProviderRefusesAVolumeDirectoryWithAnUnsafeAncestor(t *testing.T) {
	for name, anc := range map[string]FileInfo{
		"group writable": {Mode: os.ModeDir | 0o775},
		"world writable": {Mode: os.ModeDir | 0o757},
		"someone else's": {Mode: os.ModeDir | 0o755, UID: 1234, GID: 1234},
		"a symlink":      {Mode: os.ModeSymlink | 0o777},
		"not a dir":      {Mode: 0o755},
	} {
		d := newFakeDaemon(t)
		fsx := newFakeFS()
		fsx.socket(d.Socket, 1005)
		fsx.dirTree("/srv/apps/vol", FileInfo{Mode: os.ModeDir | 0o755, UID: 1000, GID: 1000})
		fsx.files["/srv/apps"] = anc
		_, err := New(Config{Socket: d.Socket, BridgeID: bridg, StateDir: state, BridgeUID: 1000, Templates: appsTemplates(t, digestOf(t, goodTree()), allAppsJSON),
			Registry: workspace.NewRegistry(&memState{}), MaxWorkspaces: 8, FS: fsx, Peer: func(net.Conn) (uint32, error) { return 1005, nil }, AppsDir: "/srv/apps/vol"})
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonAppsVolume)
		_ = name
	}
	// the Bridge's own directory above is fine
	d := newFakeDaemon(t)
	fsx := newFakeFS()
	fsx.socket(d.Socket, 1005)
	fsx.dirTree("/srv/apps/vol", FileInfo{Mode: os.ModeDir | 0o755, UID: 1000, GID: 1000})
	fsx.files["/srv/apps"] = FileInfo{Mode: os.ModeDir | 0o755, UID: 1000, GID: 1000}
	if _, err := New(Config{Socket: d.Socket, BridgeID: bridg, StateDir: state, BridgeUID: 1000, Templates: appsTemplates(t, digestOf(t, goodTree()), allAppsJSON),
		Registry: workspace.NewRegistry(&memState{}), MaxWorkspaces: 8, FS: fsx, Peer: func(net.Conn) (uint32, error) { return 1005, nil }, AppsDir: "/srv/apps/vol"}); err != nil {
		t.Errorf("an ancestor of the Bridge's own was refused: %v", err)
	}
}

// An app whose probe prints more than the bound is refused like one that fails: the page of output is never read in full, and never reaches an error.
func TestAnAppProbeThatPrintsTooMuchCannotRun(t *testing.T) {
	r := newAppsRig(t, allAppsJSON, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, claudeSpec); err != nil {
		t.Fatal(err)
	}
	r.d.Mu.Lock()
	r.d.AppBig = map[string]bool{ClaudePath: true}
	r.d.Mu.Unlock()
	wantErr(t, r.p.Start(ctx, wsA), workspace.CodeForbidden, workspace.ReasonAppCannotRun)
	if r.d.Running(ContainerName(wsA)) {
		t.Error("the container still runs")
	}
}
