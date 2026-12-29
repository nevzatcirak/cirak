package docker

import (
	"context"
	"strings"
	"testing"
	"time"
)

// DOCKER-1b (task #2501): the filter in volume mode admits a mount of the state volume with a Subpath inside the workspace's own part of it, the parts volume read-only, and NO bind at all.

func volCreate(mounts string) string {
	return `{"Image":"x/y@sha256:` + strings.Repeat("c", 64) + `","User":"70000","HostConfig":{"NetworkMode":"cirak-ws-` + fxWS + `","CapDrop":["ALL"],"ReadonlyRootfs":true,"Tmpfs":{"/tmp":"size=64m"},"PidsLimit":256,"Memory":1073741824,"MemorySwap":1073741824,"NanoCpus":1000000000,"RestartPolicy":{"Name":"no"},"Mounts":[` + mounts + `]}}`
}

func volMount(typ, src, tgt, opts string, ro bool) string {
	m := `{"Type":"` + typ + `","Source":"` + src + `","Target":"` + tgt + `"`
	if ro {
		m += `,"ReadOnly":true`
	}
	if opts != "" {
		m += `,"VolumeOptions":` + opts
	}
	return m + `}`
}

func TestTheVolumeFilterAdmitsASubpathOfTheStateVolumeInsideTheWorkspacesOwnPart(t *testing.T) {
	f := NewVolumeFilter("cirak-state", "cirak-apps")
	q := "name=cirak-ws-" + fxWS
	admit := func(m string) string { return f.Admit("POST", "/v1.45/containers/create", q, []byte(volCreate(m))) }
	good := volMount("volume", "cirak-state", "/work", `{"Subpath":"`+fxWS+`/work"}`, false)
	for name, c := range map[string]struct{ mount, want string }{
		"its own work directory":       {good, ""},
		"its own pinned settings file": {volMount("volume", "cirak-state", "/home/ws/.claude/settings.json", `{"Subpath":"`+fxWS+`/pinned-settings.json"}`, true), ""},
		"its own export scratch":       {volMount("volume", "cirak-state", "/scratch", `{"Subpath":"`+fxWS+`/export-scratch"}`, false), ""},
		"its profile's file":           {volMount("volume", "cirak-state", "/home/ws/.gitconfig", `{"Subpath":"`+fxWS+`/profile/gitconfig"}`, true), ""},
		"its profile's secret":         {volMount("volume", "cirak-state", "/run/secrets/x", `{"Subpath":"`+fxWS+`/profile/secrets/x"}`, true), ""},
		"its cache directory":          {volMount("volume", "cirak-state", "/home/ws/.cache", `{"Subpath":"`+fxWS+`/cache"}`, false), ""},
		// FIX-2530 (review #2534 P2-1): nothing deeper in a directory an agent writes (a link it plants there is followed by the daemon inside the volume)
		"a file inside claude/":     {volMount("volume", "cirak-state", "/home/ws/.claude/settings.json", `{"Subpath":"`+fxWS+`/claude/settings.json"}`, true), "mount-source"},
		"an agent's directory":      {volMount("volume", "cirak-state", "/clean/a", `{"Subpath":"`+fxWS+`/work/agent"}`, false), "mount-source"},
		"the scratch inside cache/": {volMount("volume", "cirak-state", "/scratch", `{"Subpath":"`+fxWS+`/cache/export-scratch"}`, false), "mount-source"},
		"a path inside opencode/":   {volMount("volume", "cirak-state", "/x", `{"Subpath":"`+fxWS+`/opencode/x"}`, false), "mount-source"},
		"a path inside code/":       {volMount("volume", "cirak-state", "/x", `{"Subpath":"`+fxWS+`/code/x"}`, false), "mount-source"},
		// FIX-2530-2 (review #2563 P2-1): the dot-segment rule of ownSubpath, one case each: the ONE-segment `<id>/..` would mount the WHOLE state volume (every workspace's part), and only
		// this rule, not the depth rule, refuses it
		"the id and a dot dot":                   {volMount("volume", "cirak-state", "/work", `{"Subpath":"`+fxWS+`/.."}`, false), "mount-source"},
		"the id and a dot":                       {volMount("volume", "cirak-state", "/work", `{"Subpath":"`+fxWS+`/."}`, false), "mount-source"},
		"the id and an empty segment, then work": {volMount("volume", "cirak-state", "/work", `{"Subpath":"`+fxWS+`//work"}`, false), "mount-source"},
		"the profile and a dot dot":              {volMount("volume", "cirak-state", "/x", `{"Subpath":"`+fxWS+`/profile/.."}`, true), "mount-source"},
		"the profile and a dot":                  {volMount("volume", "cirak-state", "/x", `{"Subpath":"`+fxWS+`/profile/."}`, true), "mount-source"},
		"the profile's secrets and a dot dot":    {volMount("volume", "cirak-state", "/x", `{"Subpath":"`+fxWS+`/profile/secrets/../.."}`, true), "mount-source"},
		"the id and a trailing slash":            {volMount("volume", "cirak-state", "/work", `{"Subpath":"`+fxWS+`/work/"}`, false), "mount-source"},
		"a path inside an unknown directory":     {volMount("volume", "cirak-state", "/x", `{"Subpath":"`+fxWS+`/other/x"}`, false), "mount-source"},
		"the parts, read-only":                   {volMount("volume", "cirak-apps", AppsMount, "", true), ""},
		"the parts, writable":                    {volMount("volume", "cirak-apps", AppsMount, "", false), "mount-source"},
		"the parts at another target":            {volMount("volume", "cirak-apps", "/work", "", true), "mount-target"},
		"the parts with a subpath":               {volMount("volume", "cirak-apps", AppsMount, `{"Subpath":"x"}`, true), "mount-key"},
		"another workspace's part":               {volMount("volume", "cirak-state", "/work", `{"Subpath":"ws_bbbbbbbbbbbbbbbbbbbbbbbbbb/work"}`, false), "mount-source"},
		"the whole state volume":                 {volMount("volume", "cirak-state", "/work", "", false), "mount-source"},
		"a subpath of the state":                 {volMount("volume", "cirak-state", "/work", `{"Subpath":"history"}`, false), "mount-source"},
		"a dot dot":                              {volMount("volume", "cirak-state", "/work", `{"Subpath":"`+fxWS+`/../ws_bbbbbbbbbbbbbbbbbbbbbbbbbb/work"}`, false), "mount-source"},
		"an absolute subpath":                    {volMount("volume", "cirak-state", "/work", `{"Subpath":"/etc"}`, false), "mount-source"},
		"a dot segment":                          {volMount("volume", "cirak-state", "/work", `{"Subpath":"`+fxWS+`/./work"}`, false), "mount-source"},
		"an empty segment":                       {volMount("volume", "cirak-state", "/work", `{"Subpath":"`+fxWS+`//work"}`, false), "mount-source"},
		"the id with no more":                    {volMount("volume", "cirak-state", "/work", `{"Subpath":"`+fxWS+`"}`, false), "mount-source"},
		"a sibling by prefix":                    {volMount("volume", "cirak-state", "/work", `{"Subpath":"`+fxWS+`x/work"}`, false), "mount-source"},
		"another volume":                         {volMount("volume", "host-data", "/work", `{"Subpath":"`+fxWS+`/work"}`, false), "mount-source"},
		"a bind":                                 {volMount("bind", "/var/lib/cirak/ws/"+fxWS+"/work", "/work", "", false), "mount-type"},
		"a bind of the root":                     {volMount("bind", "/", "/work", "", false), "mount-type"},
		"a tmpfs mount":                          {volMount("tmpfs", "", "/x", "", false), "mount-type"},
		"an option beyond the path":              {volMount("volume", "cirak-state", "/work", `{"Subpath":"`+fxWS+`/work","NoCopy":true}`, false), "mount-key"},
		"driver options":                         {volMount("volume", "cirak-state", "/work", `{"Subpath":"`+fxWS+`/work","DriverConfig":{"Name":"local","Options":{"o":"bind","device":"/"}}}`, false), "mount-key"},
		"volume options of a text":               {volMount("volume", "cirak-state", "/work", `"x"`, false), "mount-source"},
		"a mount target of the host":             {volMount("volume", "cirak-state", "/etc", `{"Subpath":"`+fxWS+`/work"}`, false), "mount-target"},
		"a subpath with a nul":                   {volMount("volume", "cirak-state", "/work", `{"Subpath":"`+fxWS+`/wo\u0000rk"}`, false), "mount-source"},
	} {
		if why := admit(c.mount); why != c.want {
			t.Errorf("%s: refused by %q, want %q", name, why, c.want)
		}
	}
	// each rule is the only thing that refuses its case
	for rule, m := range map[string]string{"mount-source": volMount("volume", "cirak-state", "/work", `{"Subpath":"ws_bbbbbbbbbbbbbbbbbbbbbbbbbb/work"}`, false), "mount-type": volMount("bind", "/etc", "/work", "", false)} {
		off := NewVolumeFilter("cirak-state", "cirak-apps")
		off.off = map[string]bool{rule: true}
		if why := off.Admit("POST", "/v1.45/containers/create", q, []byte(volCreate(m))); why == rule {
			t.Errorf("with %s off the case is still refused by it", rule)
		}
	}
	// and the plain (bind) filter still refuses a volume mount: the two modes are not mixed
	plain := NewFilter(state, "", "")
	if why := plain.Admit("POST", "/v1.52/containers/create", q, []byte(volCreate(good))); why != "mount-type" {
		t.Errorf("the bind filter and a volume mount: %q, want mount-type", why)
	}
}

// The identity says which mode the filter is in, and the Bridge's check takes a root daemon only in volume mode on both sides.
func TestTheIdentityAnswerSaysVolumeModeAndARootDaemonIsTakenOnlyThere(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for name, c := range map[string]struct {
		answer string
		volume bool
		want   bool // accepted
	}{
		"a rootless daemon, bind mode":            {`{"filter":true,"v":1,"rootless":true,"daemon_uid":1005,"volume_mode":false}`, false, true},
		"a rootless daemon, volume mode":          {`{"filter":true,"v":1,"rootless":true,"daemon_uid":1005,"volume_mode":true}`, true, true},
		"a root daemon, volume mode":              {`{"filter":true,"v":1,"rootless":false,"daemon_uid":0,"volume_mode":true}`, true, true},
		"a root daemon, bind mode":                {`{"filter":true,"v":1,"rootless":false,"daemon_uid":0,"volume_mode":false}`, false, false},
		"a root daemon, the filter binds":         {`{"filter":true,"v":1,"rootless":false,"daemon_uid":0,"volume_mode":false}`, true, false},
		"a root daemon, the Bridge binds":         {`{"filter":true,"v":1,"rootless":false,"daemon_uid":0,"volume_mode":true}`, false, false},
		"a rootless filter in volume, Bridge not": {`{"filter":true,"v":1,"rootless":true,"daemon_uid":1005,"volume_mode":true}`, false, false},
		"a root daemon with a non-root uid":       {`{"filter":true,"v":1,"rootless":false,"daemon_uid":1005,"volume_mode":true}`, true, false},
		"a root daemon, the Bridge's uid":         {`{"filter":true,"v":1,"rootless":false,"daemon_uid":1000,"volume_mode":true}`, true, false},
	} {
		sock := fixedAnswer(t, c.answer)
		daemon, _, err := ResolveFilteredDaemonMode(ctx, dfFS(sock, dfFilterUID), sock, dfBridgeUID, 1005, peerIs(dfFilterUID), c.volume)
		if (err == nil) != c.want {
			t.Errorf("%s: accepted=%v, want %v (%v)", name, err == nil, c.want, err)
		}
		if err == nil && c.answer != "" && strings.Contains(c.answer, `"rootless":false`) && daemon != 0 {
			t.Errorf("%s: the daemon's uid is %d, want 0", name, daemon)
		}
	}
}
