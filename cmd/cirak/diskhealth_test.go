package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// START-SPACE (task #2505): the Health page and the Settings row tell, before a person presses Start, when the disk that holds the workspaces is too full for agents.
func TestTheDiskNoticeTellsWhenTheDiskIsTooFullForAgents(t *testing.T) {
	env := map[string]string{"CIRAK_WORKSPACE_PROVIDER": "docker", "CIRAK_WORKSPACE_TEMPLATES_FILE": "/etc/cirak/t.json", "CIRAK_WORKSPACE_STATE_DIR": "/var/lib/cirak/ws",
		"CIRAK_WORKSPACE_ARTIFACT_DIR": "/var/lib/cirak/art", "CIRAK_WORKSPACE_DOCKER_HOST": "unix:///run/user/1005/docker.sock"}
	get := func(k string) string { return env[k] }
	gib := uint64(1) << 30
	for _, c := range []struct {
		name     string
		freeGiB  float64
		quota    bool
		level    string
		contains []string
	}{
		{"nothing can start", 1, false, "refuse", []string{"1 GiB free", "no workspace can start", "2 GiB", "no workspace can be made", "10 GiB"}},
		{"a start can, a create cannot", 9, false, "warn", []string{"9 GiB free", "a stopped workspace can start", "new workspace", "10 GiB"}},
		{"room enough", 40, false, "ok", []string{"40 GiB free"}},
		{"a project quota is the bound", 1, true, "", nil},
	} {
		now := time.Unix(1_800_000_000, 0)
		f := diskNoticeFuncWith(get, now0(now), func(string) (uint64, error) { return uint64(c.freeGiB * float64(gib)), nil }, func(string) bool { return c.quota })
		got := f()
		if c.level == "" {
			if len(got) != 0 {
				t.Errorf("%s: %+v", c.name, got)
			}
			continue
		}
		if len(got) != 1 || got[0].Label != "Disk for workspaces" || got[0].Level != c.level {
			t.Errorf("%s: %+v, want level %s", c.name, got, c.level)
			continue
		}
		for _, w := range c.contains {
			if !strings.Contains(got[0].Text, w) {
				t.Errorf("%s: %q lacks %q", c.name, got[0].Text, w)
			}
		}
		if strings.ContainsAny(got[0].Text, "/\\") && !strings.Contains(got[0].Text, "n/a") {
			t.Errorf("%s: the text has a path: %q", c.name, got[0].Text)
		}
	}
	// the setting moves the start bound
	env["CIRAK_WORKSPACE_START_MIN_FREE_GIB"] = "5"
	f := diskNoticeFuncWith(get, now0(time.Unix(1_800_000_000, 0)), func(string) (uint64, error) { return 4 * gib, nil }, func(string) bool { return false })
	if got := f(); len(got) != 1 || got[0].Level != "refuse" || !strings.Contains(got[0].Text, "5 GiB") {
		t.Errorf("with the setting at 5: %+v", got)
	}
	// no docker provider, a file system that cannot be read: no notice, and a read error is not a claim
	delete(env, "CIRAK_WORKSPACE_PROVIDER")
	if got := diskNoticeFuncWith(get, now0(time.Now()), func(string) (uint64, error) { return 0, nil }, func(string) bool { return false })(); len(got) != 0 {
		t.Errorf("the host provider: %+v", got)
	}
	env["CIRAK_WORKSPACE_PROVIDER"] = "docker"
	if got := diskNoticeFuncWith(get, now0(time.Now()), func(string) (uint64, error) { return 0, errors.New("x") }, func(string) bool { return false })(); len(got) != 1 || got[0].Level != "unverified" {
		t.Errorf("an unreadable disk: %+v", got)
	}
}

func now0(t time.Time) func() time.Time { return func() time.Time { return t } }

// The notices of the disk join the others, in order, and the Server health word of the Settings row says the disk is too full when a notice says so.
func TestTheDiskNoticeJoinsTheOthersAndTheSettingsWordSaysIt(t *testing.T) {
	a := func() []dashboard.DataNotice { return []dashboard.DataNotice{{Label: "A", Level: "ok", Text: "a"}} }
	b := func() []dashboard.DataNotice {
		return []dashboard.DataNotice{{Label: "Disk for workspaces", Level: "refuse", Text: "b"}}
	}
	got := withDiskNotice(a, b)()
	if len(got) != 2 || got[0].Label != "A" || got[1].Level != "refuse" {
		t.Errorf("joined: %+v", got)
	}
	if got := withDiskNotice(nil, b)(); len(got) != 1 {
		t.Errorf("no first source: %+v", got)
	}
	if got := withDiskNotice(a, nil)(); len(got) != 1 {
		t.Errorf("no disk source: %+v", got)
	}
}
