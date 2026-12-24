package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/docker/dockerfake"
)

// WIRE-1c (task #1544): the fake Docker daemon is importable from the tests of cmd/cirak, and the real provider talks to it: this is what the end-to-end tests of the create path
// (WIRE-1e) are built on. The smoke test lists a labelled container through the real provider, over the fake's socket, with the provider's own constants given as Paths.

type memStateStore struct{ recs []workspace.Record }

func (m *memStateStore) Records(context.Context) ([]workspace.Record, error) { return m.recs, nil }
func (m *memStateStore) Put(context.Context, workspace.Record) error         { return nil }
func (m *memStateStore) Remove(context.Context, workspace.ID) error          { return nil }

func TestTheProviderListsWhatTheSharedFakeDaemonHolds(t *testing.T) {
	d := dockerfake.New(t, dockerfake.Paths{APIVersion: docker.APIVersion, WrapperPath: docker.WrapperPath, ClaudePath: docker.ClaudePath, AgentPath: docker.AgentPath, AppsMount: docker.AppsMount})
	// the daemon's socket and every directory above it are root's and closed to others, the socket the daemon user's (7.1)
	files := map[string]docker.FileInfo{d.Socket: {Mode: os.ModeSocket | 0o660, UID: 1005, GID: 1005, Access: docker.SocketACL(1000)}}
	files[filepath.Dir(d.Socket)] = docker.FileInfo{Mode: os.ModeDir | 0o710, UID: 1005, GID: 1005, Access: docker.SocketDirACL(1000)} // the daemon user's own directory: the Bridge may search it
	for dir := filepath.Dir(filepath.Dir(d.Socket)); ; dir = filepath.Dir(dir) {
		files[dir] = docker.FileInfo{Mode: os.ModeDir | 0o755}
		if dir == "/" {
			break
		}
	}
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{"go-worker":{"image":"registry.example/cirak-ws-go@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","harnesses":["opencode"],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}}}`))
	if err != nil {
		t.Fatal(err)
	}
	id := workspaceIDFor("bridge-smoke", "/srv/go")
	st := &memStateStore{recs: []workspace.Record{{ID: id, Template: "go-worker", Root: "/srv/go", Status: workspace.StatusStopped}}}
	p, err := docker.New(docker.Config{UIDMap: wp1UIDMap, Socket: d.Socket, BridgeID: "bridge-smoke", StateDir: t.TempDir(), BridgeUID: 1000, Templates: ts,
		Registry: workspace.NewRegistry(st), MaxWorkspaces: 8, FS: cmdFS{files: files}, Peer: func(net.Conn) (uint32, error) { return 1005, nil }})
	if err != nil {
		t.Fatal(err)
	}
	d.Plant("cirak-ws-"+string(id), string(id), "bridge-smoke", "exited")
	d.Plant("cirak-ws-ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", "another-bridge", "running") // another Bridge's: never listed
	list, err := p.List(context.Background())
	if err != nil || len(list) != 1 || list[0].ID != id {
		t.Fatalf("list %+v %v", list, err)
	}
	if n := d.Count("GET", "/containers/json"); n == 0 {
		t.Error("the provider did not ask the fake daemon")
	}
}
