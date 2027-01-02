package main

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// TRIAL-FIX-4 (#3106): what the person reads when the filter could not ask the daemon, and when the state directory's access list is not the expected one.

func TestTheStartupSentenceOfAFilterThatCouldNotAskNamesTheSocketAndIsNotNotRootless(t *testing.T) {
	serve := func(body string) (string, func()) {
		sock := filepath.Join(t.TempDir(), "f.sock")
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })}
		go func() { _ = srv.Serve(ln) }()
		return sock, func() { srv.Close() }
	}
	for name, c := range map[string]struct {
		body string
		want []string
		not  []string
	}{
		"could not ask": {`{"filter":true,"v":1,"rootless":false,"unreachable":true,"daemon_uid":0}`, []string{"daemon_unreachable", "could not ask the daemon behind it", "the socket's group", "f.sock"}, []string{"daemon_not_rootless"}},
		"not rootless":  {`{"filter":true,"v":1,"rootless":false,"daemon_uid":1005}`, []string{"daemon_not_rootless"}, []string{"daemon_unreachable", "could not ask"}},
	} {
		sock, stop := serve(c.body)
		d := workspaceDeps{fs: filterFS{FS: docker.OSFS(), sock: sock}, peer: func(net.Conn) (uint32, error) { return 1007, nil }}
		s := workspace.Settings{Provider: "docker", DockerHost: "unix://" + sock, DockerMode: workspace.DockerModeFiltered, DockerDaemonUID: 1005}
		_, err := daemonOf(d, s, 1000)
		stop()
		if err == nil {
			t.Fatalf("%s: accepted", name)
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q lacks %q", name, err, w)
			}
		}
		for _, w := range c.not {
			if strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q holds %q", name, err, w)
			}
		}
	}
}

// the runbook's old line (install -m 0710 and setfacl -m u:D:x) left group::--x; the refusal says so and says the line that mends it
func TestTheStateDirectoryRefusalNamesTheEntryThatDiffersAtTheStartAndInTheRuntime(t *testing.T) {
	state, fs, _, env := realPinnedState(t)
	deps := workspaceDeps{fs: fs, procNet: netFor("", ""), uidMap: wp1UIDMap, peer: func(net.Conn) (uint32, error) { return wp1Daemon, nil }}
	uid := os.Geteuid()
	s, ts, err := workspaceStartupFull(env, uid, deps)
	if err != nil {
		t.Fatalf("the pinned directory: %v", err)
	}
	withGroup := docker.ACL{{Tag: docker.ACLUserObj, Perm: docker.PermR | docker.PermW | docker.PermX}, {Tag: docker.ACLUser, Perm: docker.PermX, ID: wp1Daemon}, {Tag: docker.ACLGroupObj, Perm: docker.PermX}, {Tag: docker.ACLMask, Perm: docker.PermX}, {Tag: docker.ACLOther}}
	if err := fs.SetACL(state, false, withGroup); err != nil {
		t.Skipf("this process cannot set the list: %v", err)
	}
	want := []string{"group:: is --x, wanted ---", "setfacl -m u:" + strconv.FormatUint(uint64(wp1Daemon), 10) + ":x,g::--- "}
	_, _, err = workspaceStartupFull(env, uid, deps)
	if err == nil {
		t.Fatal("the start accepted a directory whose group entry is --x")
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("start: %q lacks %q", err, w)
		}
	}
	if rt, err := openWorkspaceRuntime(env, uid, s, ts, deps); err == nil {
		rt.Close()
		t.Fatal("the runtime opened on a directory whose group entry is --x")
	} else {
		for _, w := range want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("runtime: %q lacks %q", err, w)
			}
		}
	}
}
