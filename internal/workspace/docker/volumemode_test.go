package docker

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// DOCKER-1b / DF-1b (task #2501, ADR-038 A17 2.2a): volume mode, for a daemon that runs as root. The Bridge never names a host path: every bind of the state tree becomes a mount of the one
// state volume with the path inside it as `Subpath`, the parts directory a mount of the parts volume, read-only; and the Engine speaks API v1.45, the first that has `VolumeOptions.Subpath`.

func volumeMode() VolumeMode {
	return VolumeMode{StateDir: state, StateVolume: "cirak-state", AppsDir: "/opt/apps", AppsVolume: "cirak-apps"}
}

func TestVolumeModeTurnsEveryBindOfTheStateTreeIntoASubpathOfTheStateVolume(t *testing.T) {
	body := BuildBody(goTemplate(t), wsA, bridg, state, "10001", state+"/"+string(wsA)+"/opencode.password", "/opt/apps")
	out, err := volumeMode().rewrite(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.HostConfig.Mounts) != len(body.HostConfig.Mounts) {
		t.Fatalf("%d mounts became %d", len(body.HostConfig.Mounts), len(out.HostConfig.Mounts))
	}
	for i, m := range out.HostConfig.Mounts {
		was := body.HostConfig.Mounts[i]
		if m.Type != "volume" || m.Target != was.Target || m.ReadOnly != was.ReadOnly {
			t.Errorf("mount %d: %+v from %+v", i, m, was)
		}
		switch {
		case was.Source == "/opt/apps":
			if m.Source != "cirak-apps" || m.VolumeOptions != nil || !m.ReadOnly {
				t.Errorf("the parts mount: %+v", m)
			}
		default:
			want := strings.TrimPrefix(volumeMode().pinnedPath(was.Source), state+"/") // the two pinned files of claude/ are mounted from the workspace directory's own files (FIX-2530)
			if m.Source != "cirak-state" || m.VolumeOptions == nil || m.VolumeOptions.Subpath != want {
				t.Errorf("mount %d: %+v, want the state volume at %q", i, m, want)
			}
		}
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), state) || strings.Contains(string(raw), `"bind"`) || strings.Contains(string(raw), "/opt/apps") {
		t.Errorf("a host path or a bind is left in the body: %s", raw)
	}
	// the body of before is untouched, and a plain bind mount still has no VolumeOptions key
	b, _ := json.Marshal(body)
	if strings.Contains(string(b), "VolumeOptions") || body.HostConfig.Mounts[0].Type != "bind" {
		t.Errorf("the original body changed or has VolumeOptions: %s", b)
	}
}

func TestVolumeModeRefusesASourceItCannotPutInAVolume(t *testing.T) {
	vm := volumeMode()
	for name, src := range map[string]string{"outside the tree": "/etc", "the tree itself": state, "a dot dot": state + "/ws_x/../../etc", "relative": "ws_x/work", "the apps directory's neighbour": "/opt/apps2", "empty": "", "with a nul": state + "/a\x00b"} {
		body := ContainerBody{HostConfig: hostConfig{Mounts: []mount{{Type: "bind", Source: src, Target: "/work"}}}}
		if _, err := vm.rewrite(body); err == nil {
			t.Errorf("%s: %q was rewritten", name, src)
		}
	}
	if _, err := (VolumeMode{StateDir: state}).rewrite(ContainerBody{HostConfig: hostConfig{Mounts: []mount{{Type: "bind", Source: "/opt/apps", Target: AppsMount, ReadOnly: true}}}}); err == nil {
		t.Error("a parts mount with no parts volume was rewritten")
	}
	// a volume mount of the body is not the Bridge's own doing: never passed through
	if _, err := vm.rewrite(ContainerBody{HostConfig: hostConfig{Mounts: []mount{{Type: "volume", Source: "other", Target: "/x"}}}}); err == nil {
		t.Error("a volume mount of another volume was passed through")
	}
}

// The Engine in volume mode speaks v1.45 and sends the rewritten body; without it, v1.44 and the binds as before.
func TestTheEngineInVolumeModeSendsTheVolumeBodyOnApi145(t *testing.T) {
	var mu sync.Mutex
	var gotPath string
	var gotBody []byte
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotPath, gotBody = r.URL.Path, b
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"Id":"x"}`))
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	body := BuildBody(goTemplate(t), wsA, bridg, state, "10001", "", "/opt/apps")
	name := ContainerName(wsA)
	plain := NewEngine(sock, func(net.Conn) error { return nil })
	if err := plain.CreateContainer(context.Background(), name, body); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if gotPath != "/v1.44/containers/create" || !strings.Contains(string(gotBody), `"Type":"bind"`) || strings.Contains(string(gotBody), "VolumeOptions") {
		t.Errorf("the plain engine: %s %s", gotPath, gotBody)
	}
	mu.Unlock()
	vol := NewEngineVolume(sock, func(net.Conn) error { return nil }, volumeMode())
	if err := vol.CreateContainer(context.Background(), name, body); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotPath != "/v1.45/containers/create" || strings.Contains(string(gotBody), `"bind"`) || !strings.Contains(string(gotBody), `"Subpath":"`+string(wsA)+`/work"`) || !strings.Contains(string(gotBody), `"Source":"cirak-apps"`) {
		t.Errorf("the volume engine: %s %s", gotPath, gotBody)
	}
}

// (the container user's own uid is its host uid on a daemon that does not remap, so the rule of the lowest mapped uid, 65536, is the host's own accounts' bound: a template's user in volume mode is a uid from 65536)
// A provider in volume mode: only through the filter, the daemon of any user (root's: uid 0), v1.45, and a container user that is neither root nor the Bridge.
func volumeStub(t *testing.T, identity string) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "v.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case FilterIdentityPath:
			_, _ = w.Write([]byte(identity))
		case "/v1.45/info":
			_, _ = w.Write([]byte(`{"SecurityOptions":["name=seccomp,profile=builtin"],"SwapLimit":true}`))
		case "/v1.44/info":
			_, _ = w.Write([]byte(`{"SecurityOptions":["name=seccomp,profile=builtin"],"SwapLimit":true}`))
		case "/version":
			_, _ = w.Write([]byte(`{"ApiVersion":"1.45","MinAPIVersion":"1.24"}`))
		default:
			http.NotFound(w, r)
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

func TestAProviderInVolumeModeTakesARootDaemonOnlyThroughAVolumeModeFilter(t *testing.T) {
	root := `{"filter":true,"v":1,"rootless":false,"daemon_uid":0,"volume_mode":true}`
	sock := volumeStub(t, root)
	fs := dfFS(sock, dfFilterUID)
	vm := volumeMode()
	cfg := filteredConfig(t, sock, fs, true, dfFilterUID)
	cfg.Volume = &vm
	p, err := New(cfg)
	if err != nil {
		t.Fatalf("a root daemon behind a volume filter: %v", err)
	}
	if p.DaemonUID() != VolumeDaemonUID {
		t.Errorf("the daemon's uid is %d, want the name the lists use in volume mode (%d)", p.DaemonUID(), VolumeDaemonUID)
	}
	if err := p.verify(context.Background()); err != nil {
		t.Errorf("a daemon that is not rootless is refused in volume mode: %v", err)
	}
	// the bind mode still insists on a rootless daemon
	plain := filteredConfig(t, volumeStub(t, `{"filter":true,"v":1,"rootless":false,"daemon_uid":0,"volume_mode":false}`), fs, true, dfFilterUID)
	plain.Socket = volumeStub(t, `{"filter":true,"v":1,"rootless":false,"daemon_uid":0,"volume_mode":false}`)
	plain.FS = dfFS(plain.Socket, dfFilterUID)
	if _, err := New(plain); err == nil {
		t.Error("the bind mode took a daemon that is not rootless")
	}
	// volume mode without the filter, and with a filter that is in the other mode
	noFilter := filteredConfig(t, sock, fs, false, dfFilterUID)
	noFilter.Volume = &vm
	if _, err := New(noFilter); err == nil {
		t.Error("volume mode without the filter was accepted")
	}
	bind := volumeStub(t, `{"filter":true,"v":1,"rootless":true,"daemon_uid":1005,"volume_mode":false}`)
	other := filteredConfig(t, bind, dfFS(bind, dfFilterUID), true, dfFilterUID)
	other.Volume = &vm
	if _, err := New(other); err == nil {
		t.Error("volume mode against a filter that binds was accepted")
	}
}

func TestTheVolumeUIDMapGivesTheContainerUserItsOwnUIDAndNeverRootOrTheBridge(t *testing.T) {
	m, err := VolumeUIDMap(1000)("/x", 0)
	if err != nil {
		t.Fatal(err)
	}
	for user, want := range map[string]bool{"70000": true, "65536": true, "70000:70000": true, "65535": false, "10001": false, "1001": false, "1000": false, "0": false, "root": false} {
		_, err := ContainerUID(m, user, 1000, 0)
		if (err == nil) != want {
			t.Errorf("user %s: accepted=%v, want %v (%v)", user, err == nil, want, err)
		}
	}
	if got, err := ContainerUID(m, "70000", 1000, 0); err != nil || got != 70000 {
		t.Errorf("the host uid of 70000 is %d %v: the daemon does not remap, so it is its own", got, err)
	}
}

// the three the first run of the mutants found open
func TestVolumeModeRefusesAWritablePartsMountAndAVolumeMountOfThePath(t *testing.T) {
	vm := volumeMode()
	if _, err := vm.rewrite(ContainerBody{HostConfig: hostConfig{Mounts: []mount{{Type: "bind", Source: "/opt/apps", Target: AppsMount}}}}); err == nil {
		t.Error("a writable parts mount was rewritten")
	}
	if _, err := vm.rewrite(ContainerBody{HostConfig: hostConfig{Mounts: []mount{{Type: "volume", Source: state + "/ws_x/work", Target: "/work"}}}}); err == nil {
		t.Error("a volume mount named by a path of the state tree was passed through")
	}
}

func TestTheVolumeUIDMapNeverGivesTheBridgesOwnUIDEvenAboveTheMinimum(t *testing.T) {
	m, _ := VolumeUIDMap(70000)("/x", 0)
	for user, want := range map[string]bool{"69999": true, "70001": true, "70000": false, "65536": true} {
		if _, err := ContainerUID(m, user, 70000, 0); (err == nil) != want {
			t.Errorf("user %s with the Bridge at 70000: accepted=%v, want %v", user, err == nil, want)
		}
	}
}

func TestTheFiltersIdentityAnswerSaysWhichModeItIsIn(t *testing.T) {
	up := volumeStub(t, "") // answers /info with no rootless option, and 404 for the rest
	for name, f := range map[string]*Filter{"volume": NewVolumeFilter("cirak-state", ""), "bind": NewFilter(state, "", "")} {
		fsock := filepath.Join(t.TempDir(), "f.sock")
		serveProofFilter(t, fsock, up, f)
		id, err := NewEngine(fsock, peerCheck(peerIs(dfFilterUID), dfBridgeUID, dfFilterUID)).FilterIdentity(context.Background())
		if err != nil || id.VolumeMode != (name == "volume") || id.Rootless {
			t.Errorf("%s: %+v %v", name, id, err)
		}
	}
}

func TestAProviderInVolumeModeIsRefusedWithoutTheFilterEvenWhenTheSocketWouldPassTheDaemonsOwnCheck(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "d.sock")
	fs := newFakeFS()
	fs.socket(sock, 1005) // the shape of a rootless daemon's own socket, with the Bridge's list
	vm := volumeMode()
	cfg := filteredConfig(t, sock, fs, false, 1005)
	cfg.Peer = peerIs(1005)
	if _, err := New(cfg); err != nil {
		t.Fatalf("the plain mode over the daemon's own socket: %v", err)
	}
	cfg.Volume = &vm
	if _, err := New(cfg); err == nil {
		t.Error("volume mode without the filter was accepted")
	}
}

// FIX-2530 (review #2534 P2-1): in volume mode the provider NEVER mounts a path inside a directory an agent can write. Every builder of a body the provider sends is turned into volume mounts
// here, and each Subpath must be one the filter admits (one segment of the workspace's part, or below profile/). A bind the provider adds later that lies inside work/, claude/, opencode/,
// code/ or cache/ fails this test, and is refused by the rewrite and by the filter at run time.
func TestEveryBodyTheProviderBuildsMountsNothingInsideADirectoryAnAgentWritesInVolumeMode(t *testing.T) {
	vm := volumeMode()
	id := string(wsA)
	tpl := goTemplate(t)
	tpl.Apps.CodeServer = true
	bodies := map[string]ContainerBody{
		"the work container":    BuildBody(tpl, wsA, bridg, state, "10001", state+"/"+id+"/opencode.password", "/opt/apps"),
		"the export":            BuildExportBody(wsA, bridg, state, "x/y@sha256:"+strings.Repeat("a", 64), "10001", "/opt/apps", 1<<20),
		"the bundle":            BuildBundleBody(wsA, bridg, state, "x/y@sha256:"+strings.Repeat("a", 64), "10001", "/opt/apps", "agent1", strings.Repeat("a", 40), 1<<20),
		"the clean of all":      BuildCleanBody(wsA, bridg, state, "x/y@sha256:"+strings.Repeat("a", 64), "10001", "/opt/apps", "all", workDirs),
		"the clean of an agent": BuildAgentCleanBody(wsA, bridg, state, "x/y@sha256:"+strings.Repeat("a", 64), "10001", "/opt/apps", "agent1"),
	}
	profile := BuildBody(tpl, wsA, bridg, state, "10001", "", "/opt/apps")
	profile.HostConfig.Mounts = append(profile.HostConfig.Mounts, profileMounts(state, wsA, []string{gitconfigName, profOpenCodeName, "a_secret", claudeCredsName})...)
	bodies["the profile's files"] = profile
	for name, b := range bodies {
		out, err := vm.rewrite(b)
		if err != nil {
			t.Errorf("%s: the volume mode cannot send it: %v", name, err)
			continue
		}
		for _, m := range out.HostConfig.Mounts {
			if m.Type == "volume" && m.Source == vm.StateVolume && (m.VolumeOptions == nil || !ownSubpath(m.VolumeOptions.Subpath, id)) {
				t.Errorf("%s: a mount of %q that the filter would not admit", name, m.VolumeOptions)
			}
		}
	}
}

// FIX-2530: the two pinned files are mounted from files of the workspace's own directory, and nothing else changes name.
func TestTheTwoPinnedFilesOfClaudeAreMountedFromTheWorkspaceDirectoryInVolumeMode(t *testing.T) {
	vm := volumeMode()
	id := string(wsA)
	for from, want := range map[string]string{
		state + "/" + id + "/claude/settings.json":      state + "/" + id + "/" + pinnedSettingsName,
		state + "/" + id + "/claude/gitconfig":          state + "/" + id + "/" + pinnedGitName,
		state + "/" + id + "/claude":                    state + "/" + id + "/claude",
		state + "/" + id + "/claude/other":              state + "/" + id + "/claude/other",
		state + "/" + id + "/work/claude/settings.json": state + "/" + id + "/work/claude/settings.json",
		"/elsewhere/claude/settings.json":               "/elsewhere/claude/settings.json",
	} {
		if got := vm.pinnedPath(from); got != want {
			t.Errorf("%s -> %s, want %s", from, got, want)
		}
	}
}

// FIX-2530: in volume mode the Bridge writes, checks and mounts the two pinned files at the workspace directory's own names; in the bind mode nothing moves.
func TestTheProviderWritesAndChecksThePinnedFilesWhereTheVolumeModeMountsThem(t *testing.T) {
	id := string(wsA)
	claude := state + "/" + id + "/claude/"
	own := state + "/" + id + "/"
	vol := &Provider{cfg: Config{StateDir: state, Volume: &VolumeMode{StateDir: state, StateVolume: "cirak-state"}}}
	bind := &Provider{cfg: Config{StateDir: state}}
	for from, want := range map[string]string{claude + "settings.json": own + pinnedSettingsName, claude + gitConfigFile: own + pinnedGitName, claude + "other": claude + "other"} {
		if got := vol.pinSrc(from); got != want {
			t.Errorf("volume mode: %s -> %s, want %s", from, got, want)
		}
		if got := bind.pinSrc(from); got != from {
			t.Errorf("bind mode moved %s to %s", from, got)
		}
	}
	// the git configuration is WRITTEN there
	fs := newFakeFS()
	var wrote []string
	vol.cfg.FS = recordingWriter{FS: fs, wrote: &wrote}
	if err := vol.writeGitConfig(wsA); err != nil || len(wrote) != 1 || wrote[0] != own+pinnedGitName {
		t.Errorf("volume mode wrote %v (%v), want %s", wrote, err, own+pinnedGitName)
	}
	wrote = nil
	bind.cfg.FS = recordingWriter{FS: fs, wrote: &wrote}
	if err := bind.writeGitConfig(wsA); err != nil || len(wrote) != 1 || wrote[0] != claude+gitConfigFile {
		t.Errorf("bind mode wrote %v (%v), want %s", wrote, err, claude+gitConfigFile)
	}
}

type recordingWriter struct {
	FS
	wrote *[]string
}

func (r recordingWriter) WriteFile(p string, _ []byte, _ os.FileMode) error {
	*r.wrote = append(*r.wrote, p)
	return nil
}

// FIX-2530: in volume mode the plane's directories also get the two pinned files (the Bridge's, 0640, the container user's read entry), in the workspace's own directory; in the bind mode they are not made.
func TestVolumeModePinsTheTwoFilesOfTheWorkspaceDirectoryAndTheBindModeDoesNot(t *testing.T) {
	root := workID()
	f := newFakeFS()
	if _, err := pinDirsVol(f, state, wsA, tDaemon, tBridge, tCont, true, 0); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{pinnedSettingsName, pinnedGitName} {
		fi, ok := f.files[root+"/"+n]
		if !ok || fi.Mode.Perm() != 0o640 || fi.UID != tBridge || !fi.Access.Equal(FileACL(tCont, false)) {
			t.Errorf("%s: %+v (made %v)", n, fi, ok)
		}
	}
	if _, ok := f.files[root+"/claude/settings.json"]; !ok {
		t.Error("the placeholder in claude/ was not made (the mount point must be there)")
	}
	plain := newFakeFS()
	if err := PinDirs(plain, state, wsA, tDaemon, tBridge, tCont); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{pinnedSettingsName, pinnedGitName} {
		if _, ok := plain.files[root+"/"+n]; ok {
			t.Errorf("the bind mode made %s", n)
		}
	}
	// a pinned file of another shape is refused
	bad := f.files[root+"/"+pinnedSettingsName]
	bad.Mode = 0o666
	f.files[root+"/"+pinnedSettingsName] = bad
	if _, err := pinDirsVol(f, state, wsA, tDaemon, tBridge, tCont, true, 0); err == nil {
		t.Error("a pinned file with another mode was accepted")
	}
}

// FIX-2530-2 (review #2563 P2-1): the dot-segment rule of `ownSubpath`, pinned by a table of its own and on the Bridge's side of the rewrite. `<id>/..` is one segment below the id, so the depth rule
// alone admits it, and it names the WHOLE state volume: only the dot-segment rule refuses it. The Bridge's rewrite refuses each of them for the same reason, and refuses a path inside an
// agent-writable directory by `ownSubpath` itself (the depth rule), which no dot rule of its own catches.
func TestOwnSubpathRefusesEveryDotSegmentAndTheRewriteDoesToo(t *testing.T) {
	id := string(wsA)
	for sub, want := range map[string]bool{
		id + "/work": true, id + "/opencode.password": true, id + "/profile": true, id + "/profile/gitconfig": true, id + "/profile/secrets/x": true,
		id + "/..": false, id + "/.": false, id + "//work": false, id + "/": false, id + "/work/": false, id + "/work/.": false, id + "/profile/..": false, id + "/profile/.": false,
		id + "/profile//x": false, id + "/profile/secrets/../..": false, id + "/../" + id + "/work": false, id: false, "": false, id + "x/work": false, "/" + id + "/work": false,
		id + "/work/agent": false, id + "/claude/settings.json": false, id + "/wo\x00rk": false,
	} {
		if got := ownSubpath(sub, id); got != want {
			t.Errorf("ownSubpath(%q) = %v, want %v", sub, got, want)
		}
	}
	vm := volumeMode()
	for name, src := range map[string]string{
		"the id and a dot dot": state + "/" + id + "/..", "the id and a dot": state + "/" + id + "/.", "an empty segment": state + "/" + id + "//work", "the profile and a dot dot": state + "/" + id + "/profile/..",
		"inside work/ (the depth rule)": state + "/" + id + "/work/agent", "inside cache/ (the depth rule)": state + "/" + id + "/cache/export-scratch", "the id alone": state + "/" + id,
	} {
		if _, err := vm.rewrite(ContainerBody{HostConfig: hostConfig{Mounts: []mount{{Type: "bind", Source: src, Target: "/x"}}}}); err == nil {
			t.Errorf("%s: %q was rewritten", name, src)
		}
	}
}
