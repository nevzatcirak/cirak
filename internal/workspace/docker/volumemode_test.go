package docker

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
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
			want := strings.TrimPrefix(was.Source, state+"/")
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
