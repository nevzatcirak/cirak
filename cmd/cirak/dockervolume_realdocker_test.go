//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// DOCKER-1b (task #2501, ADR-038 A17 2.2a): volume mode against a REAL daemon that runs as root (the runner's). A workspace container is made THROUGH the volume-mode filter with a mount of
// the state volume at a Subpath of its own part, and it sees exactly that directory (and a single file of it). What the live run is for: a Subpath that is a single FILE works; a symlink inside the
// volume that points OUT of it (to the host's /etc) is not followed; and (FIX-2530, review #2534 P2-1) **a link an agent plants inside a directory it writes can never lead a mount into another
// workspace's part**: the daemon DOES follow a link inside the volume (the run logs it, at a level only the Bridge writes), so the filter admits no Subpath inside work/, claude/, opencode/,
// code/ or cache/ (a link planted there is refused before the daemon is asked: ASSERTED below), and the whole directory, mounted, shows the container a link that cannot leave its mount.
// Like every REAL-DOCKER test it runs only on a GitHub-hosted runner.
func TestRealDockerVolumeModeAWorkspaceSeesOnlyItsSubpathAndASymlinkOutOfTheVolumeIsNotFollowed(t *testing.T) {
	upstream := realDockerSocket(t)
	const vol, id = "cirak-rd-vm-state", "ws_" + "abcdefghijklmnopqrstuvwxyz"
	dockerQuiet("rm", "-f", "cirak-ws-"+id)
	dockerQuiet("volume", "rm", "-f", vol)
	t.Cleanup(func() { dockerQuiet("rm", "-f", "cirak-ws-"+id); dockerQuiet("volume", "rm", "-f", vol) })
	dockerCLI(t, "", "pull", "-q", "alpine:3.20")
	img := strings.TrimSpace(dockerCLI(t, "", "inspect", "--format", "{{index .RepoDigests 0}}", "alpine:3.20"))
	if !strings.Contains(img, "@sha256:") {
		t.Fatalf("no digest for the image: %q", img)
	}
	dockerCLI(t, "", "volume", "create", vol)
	// the volume as the Bridge would leave it: this workspace's part, another's, and links in the first that point out and across
	dockerCLI(t, "", "run", "--rm", "-v", vol+":/v", "alpine:3.20", "sh", "-c",
		"mkdir -p /v/"+id+"/work /v/ws_other/work /v/"+id+"/claude && echo mine > /v/"+id+"/work/f && echo yours > /v/ws_other/work/f && echo cfg > /v/"+id+"/claude/settings.json && "+
			"echo pinned > /v/"+id+"/pinned-settings.json && ln -s /etc /v/"+id+"/out && ln -s ../ws_other/work /v/"+id+"/across && "+
			// what an agent can plant inside the directories it writes: links to another workspace's part
			"ln -s ../../ws_other/work /v/"+id+"/work/plant && ln -s ../../ws_other/claude/settings.json /v/"+id+"/claude/plant.json && mkdir -p /v/ws_other/claude /v/"+id+"/cache && echo other-cfg > /v/ws_other/claude/settings.json && ln -s ../../ws_other/work /v/"+id+"/cache/export-scratch && chmod -R a+rX /v")

	// the filter of volume mode, in this process, in front of the runner's daemon
	dir := t.TempDir()
	fsock := filepath.Join(dir, "filter.sock")
	ln, err := net.Listen("unix", fsock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: docker.NewVolumeFilter(vol, "").Handler(upstream)}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	cl := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return net.Dial("unix", fsock) }}, Timeout: 60 * time.Second}
	call := func(method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, "http://filter"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := cl.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		return resp.StatusCode, string(b)
	}
	name := "cirak-ws-" + id
	create := func(sub, target, cmd string) (int, string) {
		body := map[string]any{"Image": img, "User": "70000", "Cmd": []string{"sh", "-c", cmd}, "Entrypoint": []string{},
			"HostConfig": map[string]any{"NetworkMode": "none", "CapDrop": []string{"ALL"}, "ReadonlyRootfs": true, "Tmpfs": map[string]string{"/tmp": "size=16m"}, "PidsLimit": 64,
				"Memory": 128 << 20, "MemorySwap": 128 << 20, "NanoCpus": 1_000_000_000, "RestartPolicy": map[string]string{"Name": "no"},
				"Mounts": []any{map[string]any{"Type": "volume", "Source": vol, "Target": target, "VolumeOptions": map[string]any{"Subpath": sub}}}}}
		raw, _ := json.Marshal(body)
		return call("POST", "/v1.45/containers/create?name="+name, string(raw))
	}
	run := func(sub, target, cmd string) (created bool, out string) {
		dockerQuiet("rm", "-f", name)
		if st, b := create(sub, target, cmd); st != 201 {
			return false, "create " + http.StatusText(st) + ": " + b
		}
		if st, b := call("POST", "/v1.45/containers/"+name+"/start", ""); st != 204 {
			return true, "start refused: " + b
		}
		dockerQuiet("wait", name)
		return true, dockerQuiet("logs", name)
	}

	// 1. its own directory: the file is there, and nothing of the other workspace
	if ok, out := run(id+"/work", "/work", "cat /work/f; ls /work; ls / | grep -c ws_other || true"); !ok || !strings.Contains(out, "mine") || strings.Contains(out, "yours") {
		t.Errorf("its own subpath: created=%v output %q", ok, out)
	}
	// 2. a single file of the workspace's own directory (the volume mode mounts the pinned settings.json and the git configuration this way)
	if ok, out := run(id+"/pinned-settings.json", "/home/ws/.claude/settings.json", "cat /home/ws/.claude/settings.json"); !ok || !strings.Contains(out, "pinned") {
		t.Errorf("a file as a subpath: created=%v output %q", ok, out)
	}
	// 3. a symlink that points out of the volume to the host's /etc: not followed (the daemon refuses, or the mount is empty), never the host's files
	_, out := run(id+"/out", "/work", "ls /work; cat /work/passwd 2>/dev/null | head -3; cat /work/hostname 2>/dev/null")
	if strings.Contains(out, "root:") { // a line of the host's /etc/passwd
		t.Errorf("a symlink out of the volume was followed: %q", out)
	}
	t.Logf("symlink to /etc, as the daemon answered: %q", out)
	// 4. a symlink to another workspace's directory INSIDE the volume, at a level only the Bridge writes: the daemon follows it (logged: this is why the rule below exists)
	_, across := run(id+"/across", "/work", "cat /work/f 2>&1")
	t.Logf("symlink to another workspace's directory at the Bridge's level, as the daemon answered: %q", across)
	// 4b. FIX-2530: a link an AGENT can plant (inside work/, claude/, cache/) is never the Subpath of a mount: the filter refuses before the daemon is asked
	for what, sub := range map[string]string{"a link in work/": id + "/work/plant", "a link file in claude/": id + "/claude/plant.json", "the scratch link in cache/": id + "/cache/export-scratch", "the settings file inside claude/": id + "/claude/settings.json"} {
		if st, b := create(sub, "/work", "cat /work/f"); st != 403 {
			t.Errorf("%s (%s): the filter answered %d %s, want 403", what, sub, st, b)
		}
	}
	// 4c. the directory itself is mounted whole: the link is in it, and from inside the container it leads nowhere (its target is outside the mount); the other workspace's file is NOT readable
	if ok, out := run(id+"/work", "/work", "ls -l /work; cat /work/plant/f 2>&1; cat /work/f"); !ok || strings.Contains(out, "yours") || !strings.Contains(out, "mine") {
		t.Errorf("the directory mounted whole, with a planted link in it: created=%v output %q", ok, out)
	}
	// 5. what the filter refuses never reaches the daemon: another workspace's subpath, the whole volume, a bind
	for what, c := range map[string][2]string{"another workspace's part": {"ws_other/work", "/work"}, "a dot dot": {id + "/../ws_other/work", "/work"}, "the whole volume": {"", "/work"}} {
		if st, b := create(c[0], c[1], "true"); st != 403 {
			t.Errorf("%s: the filter answered %d %s", what, st, b)
		}
	}
	bind := `{"Image":"` + img + `","User":"70000","HostConfig":{"NetworkMode":"none","CapDrop":["ALL"],"ReadonlyRootfs":true,"Tmpfs":{"/tmp":"size=16m"},"PidsLimit":64,"Memory":134217728,"MemorySwap":134217728,"NanoCpus":1000000000,"RestartPolicy":{"Name":"no"},"Mounts":[{"Type":"bind","Source":"/etc","Target":"/work"}]}}`
	if st, b := call("POST", "/v1.45/containers/create?name="+name, bind); st != 403 {
		t.Errorf("a bind in volume mode: the filter answered %d %s", st, b)
	}
	// 6. the identity says volume mode and a daemon that is not rootless
	if st, b := call("GET", docker.FilterIdentityPath, ""); st != 200 || !bytes.Contains([]byte(b), []byte(`"volume_mode":true`)) || !bytes.Contains([]byte(b), []byte(`"rootless":false`)) {
		t.Errorf("the identity: %d %s", st, b)
	}
}
