package claudecode

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// WIRE-1e-2 (task #1621, D101 item 2 = DQ-13 of #1587, #1584 DQ-10): the argv of a run in a Docker workspace's container. The resume value is the admitted transcript as the
// container sees it (under /home/ws/.claude, never the host's HOME), the settings document is the single-user one rendered from the container's own paths (its root under
// /work, the core deny set of the container's home), and the pre-exec check accepts exactly that shape; the host checks never accept a container argv and the reverse.

const (
	cHostClaude = "/var/lib/cirak/ws/ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/claude"
	cUUID       = "11111111-1111-4111-8111-111111111111"
)

func TestTheContainerTranscriptIsTheAdmittedOneUnderTheContainersClaudeDirectory(t *testing.T) {
	got, ok := ContainerTranscript(cHostClaude, cHostClaude+"/projects/-work-sub/"+cUUID+".jsonl")
	if !ok || got != "/home/ws/.claude/projects/-work-sub/"+cUUID+".jsonl" {
		t.Fatalf("%q %v", got, ok)
	}
	for _, bad := range []string{
		"/home/u/.claude/projects/-work-sub/" + cUUID + ".jsonl",                                 // the host's own store
		"/var/lib/cirak/ws/ws_bbbbbbbbbbbbbbbbbbbbbbbbbb/claude/projects/-w/" + cUUID + ".jsonl", // another workspace's
		cHostClaude + "/other/-work-sub/" + cUUID + ".jsonl",                                     // not under projects
		cHostClaude + "/projects/../projects/-w/" + cUUID + ".jsonl",                             // unclean
		cHostClaude + "/projects/-work-sub/x/" + cUUID + ".jsonl",                                // too deep
		cHostClaude + "/projects/-work-sub/not-a-uuid.jsonl",
		cHostClaude + "x/projects/-w/" + cUUID + ".jsonl", // a sibling whose name starts like it
	} {
		if got, ok := ContainerTranscript(cHostClaude, bad); ok {
			t.Errorf("%s: mapped to %q", bad, got)
		}
	}
	if _, ok := ContainerTranscript("relative/claude", "relative/claude/projects/-w/"+cUUID+".jsonl"); ok {
		t.Error("a relative claude directory")
	}
}

func TestTheContainerArgvIsTheSingleUserShapeWithTheContainersPaths(t *testing.T) {
	tr := "/home/ws/.claude/projects/-work-sub/" + cUUID + ".jsonl"
	argv, err := BuildContainerArgv(ContainerArgvConfig{UUID: cUUID, Model: "claude-sonnet-5-5", MaxTurns: 20, Root: "/work/sub", Tools: []string{"Read", "Glob", "Grep"}, Transcript: tr})
	if err != nil {
		t.Fatal(err)
	}
	want, err := BuildArgv(ArgvConfig{UUID: cUUID, Model: "claude-sonnet-5-5", MaxTurns: 20, Root: "/work/sub", Tools: []string{"Read", "Glob", "Grep"},
		SingleUser: &SingleUser{Home: ContainerHome, Transcript: tr}})
	if err != nil || !slices.Equal(argv, want) {
		t.Fatalf("%q\n%q %v", argv, want, err)
	}
	if err := CheckArgvContainer(argv); err != nil {
		t.Fatalf("the container check refuses its own argv: %v", err)
	}
	// the settings document: the root is the container's, the deny set is the container home's core set, reads outside the cwd blocked
	var doc singleSettingsDoc
	for i, a := range argv {
		if a == "--settings" {
			if err := json.Unmarshal([]byte(argv[i+1]), &doc); err != nil {
				t.Fatal(err)
			}
		}
	}
	if doc.ClaudeMdExcludes[0] != "/work/sub/CLAUDE.md" || !doc.Permissions.BlockReadsOutsideWorkingDirectories || !doc.DisableAllHooks {
		t.Errorf("settings %+v", doc)
	}
	for _, p := range []string{"/home/ws/.claude", "/home/ws/.config/anthropic", "/proc", "/sys"} {
		if !slices.Contains(doc.Permissions.Deny, "Read(/"+p+"/**)") {
			t.Errorf("the deny list lacks %s: %q", p, doc.Permissions.Deny)
		}
	}
	for _, r := range doc.Permissions.Deny {
		if strings.Contains(r, "/var/lib") || strings.Contains(r, "/home/u") {
			t.Errorf("a host path in the container's deny list: %s", r)
		}
	}
	// the host checks never accept it
	if err := CheckArgvSingleUser(argv, "/home/u", nil); err == nil {
		t.Error("the host single-user check accepted a container argv")
	}
	if err := CheckArgv(argv); err == nil {
		t.Error("the two-user check accepted a container argv")
	}
}

func TestTheContainerArgvRefusesWhatIsNotTheContainers(t *testing.T) {
	tr := "/home/ws/.claude/projects/-work-sub/" + cUUID + ".jsonl"
	base := ContainerArgvConfig{UUID: cUUID, MaxTurns: 20, Root: "/work/sub", Tools: []string{"Read", "Glob", "Grep"}, Transcript: tr}
	for name, mod := range map[string]func(*ContainerArgvConfig){
		"a root outside /work": func(c *ContainerArgvConfig) { c.Root = "/srv/app" },
		"a lookalike of /work": func(c *ContainerArgvConfig) { c.Root = "/workx" },
		"an unclean root":      func(c *ContainerArgvConfig) { c.Root = "/work/../etc" },
		"a host transcript":    func(c *ContainerArgvConfig) { c.Transcript = "/home/u/.claude/projects/-work-sub/" + cUUID + ".jsonl" },
		"a transcript of another uuid": func(c *ContainerArgvConfig) {
			c.Transcript = "/home/ws/.claude/projects/-w/22222222-2222-4222-8222-222222222222.jsonl"
		},
		"a bad uuid": func(c *ContainerArgvConfig) { c.UUID = "x" },
	} {
		c := base
		mod(&c)
		if argv, err := BuildContainerArgv(c); err == nil {
			t.Errorf("%s: built %q", name, argv)
		}
	}
	// the check refuses a host single-user argv and a container argv whose root is not under /work
	host, err := BuildArgv(ArgvConfig{UUID: cUUID, MaxTurns: 20, Root: "/srv/app", Tools: []string{"Read"}, SingleUser: &SingleUser{Home: "/home/u", Transcript: "/home/u/.claude/projects/-srv-app/" + cUUID + ".jsonl"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckArgvContainer(host); err == nil {
		t.Error("the container check accepted a host argv")
	}
	outside, err := BuildArgv(ArgvConfig{UUID: cUUID, MaxTurns: 20, Root: "/srv/app", Tools: []string{"Read"}, SingleUser: &SingleUser{Home: ContainerHome, Transcript: tr}})
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckArgvContainer(outside); err == nil {
		t.Error("the container check accepted a root outside /work")
	}
	// a container argv with a host deny path added is not the pinned document
	extra, err := BuildArgv(ArgvConfig{UUID: cUUID, MaxTurns: 20, Root: "/work", Tools: []string{"Read"}, SingleUser: &SingleUser{Home: ContainerHome, Transcript: tr, Deny: []string{"/data"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckArgvContainer(extra); err == nil {
		t.Error("the container check accepted a deny list that is not the container's")
	}
}

func TestTheContainerCreateArgvIsTheCreateShapeWithTheContainersPaths(t *testing.T) {
	argv, err := BuildContainerCreateArgv(CreateArgvConfig{UUID: cUUID, Root: "/work/sub"})
	if err != nil {
		t.Fatal(err)
	}
	want, err := BuildCreateArgv(CreateArgvConfig{UUID: cUUID, Root: "/work/sub", Home: ContainerHome})
	if err != nil || !slices.Equal(argv, want) {
		t.Fatalf("%q\n%q %v", argv, want, err)
	}
	if err := CheckArgvContainerCreate(argv); err != nil {
		t.Fatal(err)
	}
	if err := CheckArgvCreate(argv, "/home/u", nil); err == nil {
		t.Error("the host create check accepted a container create argv")
	}
	// the host's Home or Deny given to the container builder are not used: it renders the container's own
	if a2, err := BuildContainerCreateArgv(CreateArgvConfig{UUID: cUUID, Root: "/work/sub", Home: "/home/u", Deny: []string{"/data"}}); err != nil || !slices.Equal(a2, want) {
		t.Errorf("the host's paths reached the container's create argv: %q %v", a2, err)
	}
	for _, root := range []string{"/srv/app", "/workx", "/work/../etc", ""} {
		if a, err := BuildContainerCreateArgv(CreateArgvConfig{UUID: cUUID, Root: root}); err == nil {
			t.Errorf("%q: built %q", root, a)
		}
	}
	host, err := BuildCreateArgv(CreateArgvConfig{UUID: cUUID, Root: "/srv/app", Home: "/home/u"})
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckArgvContainerCreate(host); err == nil {
		t.Error("the container create check accepted a host create argv")
	}
	outside, err := BuildCreateArgv(CreateArgvConfig{UUID: cUUID, Root: "/srv/app", Home: ContainerHome})
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckArgvContainerCreate(outside); err == nil {
		t.Error("the container create check accepted a root outside /work")
	}
}

func TestContainerDirOf(t *testing.T) {
	for in, want := range map[string]string{"/work": "/work", "/work/a": "/work/a", "/work/a/b": "/work/a/b"} {
		if !ContainerWorkDir(in) || want != in {
			t.Errorf("%s", in)
		}
	}
	for _, bad := range []string{"", "/", "/workx", "/work/", "/work/../x", "/w", "work"} {
		if ContainerWorkDir(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
