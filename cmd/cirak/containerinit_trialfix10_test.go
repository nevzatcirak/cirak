package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// TRIAL-FIX-10 (#3171): an installation made before D256 has no statement of the daemon's map; the upgrade states it in the one key, judged with the Bridge's rules, and nothing else of the file changes.

func setUIDArgs(c *ci, m string) []string {
	return []string{"--config", filepath.Join(c.dir, "config.json"), "--set-uid-map", m}
}

func TestSetUIDMapStatesTheMapInAConfigurationMadeBeforeAndChangesNothingElse(t *testing.T) {
	c := newCI(t)
	tpl := tfTemplates(t, c, "claudecode")
	if code, _, errb := c.run(tfClaudeArgs(c, tpl)); code != 0 { // made with no statement: an earlier release's configuration
		t.Fatalf("exit %d: %s", code, errb)
	}
	before, _ := os.ReadFile(filepath.Join(c.dir, "config.json"))
	const m = "0 1005 1;1 100000 65536"
	if code, _, errb := c.run(setUIDArgs(c, m)); code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	raw, _ := os.ReadFile(filepath.Join(c.dir, "config.json"))
	f, err := config.Parse(raw)
	if err != nil || f.Values["workspace.docker.uid_map"].Str != m {
		t.Fatalf("the key: %v %v", f.Values["workspace.docker.uid_map"].Str, err)
	}
	a, _ := config.Parse(before)
	for k, v := range a.Values {
		if f.Values[k].Str != v.Str {
			t.Errorf("%s changed: %q -> %q", k, v.Str, f.Values[k].Str)
		}
	}
	if len(f.Values) != len(a.Values)+1 {
		t.Errorf("%d keys before, %d after: exactly one is new", len(a.Values), len(f.Values))
	}
	// the same statement again changes nothing, another one replaces it
	if code, out, _ := c.run(setUIDArgs(c, m)); code != 0 || !strings.Contains(out, "nothing is changed") {
		t.Errorf("the same again: %d %s", code, out)
	}
	if code, _, _ := c.run(setUIDArgs(c, "0 1005 1;1 200000 65536")); code != 0 {
		t.Errorf("a new statement was refused")
	}
}

func TestSetUIDMapRefusesWhatTheBridgeWouldAndLeavesTheFileAsItWas(t *testing.T) {
	for name, m := range map[string]string{"a word": "0 1005 x", "id 0 of another user": "0 1006 1;1 100000 65536", "no id 0": "1 100000 65536", "empty": "", "a payload": "0 1005 1\"}"} {
		c := newCI(t)
		if code, _, errb := c.run(tfClaudeArgs(c, tfTemplates(t, c, "claudecode"))); code != 0 {
			t.Fatalf("exit %d: %s", code, errb)
		}
		before, _ := os.ReadFile(filepath.Join(c.dir, "config.json"))
		if code, _, errb := c.run(setUIDArgs(c, m)); code == 0 || !strings.Contains(errb, "--set-uid-map") {
			t.Errorf("%s: exit %d %q", name, code, errb)
		}
		after, _ := os.ReadFile(filepath.Join(c.dir, "config.json"))
		if string(before) != string(after) {
			t.Errorf("%s: the file changed", name)
		}
	}
	c := newCI(t) // no configuration there
	if code, _, errb := c.run(setUIDArgs(c, "0 1005 1")); code == 0 || !strings.Contains(errb, "first start was not done") {
		t.Errorf("no file: %d %q", code, errb)
	}
	c = newCI(t) // no other flag is taken with it
	if code, _, _ := c.run(append(setUIDArgs(c, "0 1005 1"), "--renew-cert")); code == 0 {
		t.Error("another flag was taken with --set-uid-map")
	}
}

// the Bridge starts on a state directory an earlier release made (the daemon's entry only), and takes a list that names neither of them or names a stranger
func TestTheStateDirectoryOfAnEarlierReleaseIsTakenWithTheFilterAndNothingElseIs(t *testing.T) {
	old, now := docker.TraverseACL(1005), docker.TraverseACL(1005, 65533)
	for name, c := range map[string]struct {
		acl    docker.ACL
		filter []uint32
		want   bool
	}{
		"this release's list":       {now, []uint32{65533}, true},
		"an earlier release's list": {old, []uint32{65533}, true},
		"no filter: the new list":   {now, nil, false},
		"no filter: the old list":   {old, nil, true},
		"a stranger's entry":        {append(docker.ACL(nil), append(old, docker.ACLEntry{Tag: docker.ACLUser, Perm: docker.PermX, ID: 4242})...), []uint32{65533}, false},
		"the filter with write":     {append(docker.ACL(nil), append(old, docker.ACLEntry{Tag: docker.ACLUser, Perm: docker.PermX | docker.PermW, ID: 65533})...), []uint32{65533}, false},
		"another filter's entry":    {docker.TraverseACL(1005, 65534), []uint32{65533}, false},
	} {
		if got := stateDirListOK(c.acl, 1005, c.filter); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

type oneDirFS struct {
	docker.FS
	info docker.FileInfo
}

func (f oneDirFS) Lstat(string) (docker.FileInfo, error) { return f.info, nil }

func TestTheStartupCheckWarnsAndStartsOnAStateDirectoryOfAnEarlierRelease(t *testing.T) {
	mk := func(a docker.ACL) oneDirFS {
		return oneDirFS{info: docker.FileInfo{Mode: os.ModeDir | 0o710, UID: 1000, Access: a}}
	}
	warn, err := checkStateDirFor(mk(docker.TraverseACL(1005)), "/var/lib/x", 1005, 1000, 65533)
	if err != nil || !strings.Contains(warn, "no access-list entry for the filter's user 65533") || !strings.Contains(warn, "setfacl -m u:1005:x,u:65533:x,g::--- /var/lib/x") {
		t.Errorf("an earlier release's list: %q %v", warn, err)
	}
	if warn, err := checkStateDirFor(mk(docker.TraverseACL(1005, 65533)), "/var/lib/x", 1005, 1000, 65533); warn != "" || err != nil {
		t.Errorf("this release's list: %q %v", warn, err)
	}
	for name, a := range map[string]docker.ACL{"a stranger": append(append(docker.ACL(nil), docker.TraverseACL(1005)...), docker.ACLEntry{Tag: docker.ACLUser, Perm: docker.PermX, ID: 4242}), "no entry of the daemon's": docker.TraverseACL(1006)} {
		if warn, err := checkStateDirFor(mk(a), "/var/lib/x", 1005, 1000, 65533); err == nil || warn != "" {
			t.Errorf("%s: %q %v", name, warn, err)
		}
	}
	if _, err := checkStateDirFor(mk(docker.TraverseACL(1005)), "/var/lib/x", 1005, 1000, 0); err != nil { // the rootless mode: as before
		t.Errorf("no filter: %v", err)
	}
}
