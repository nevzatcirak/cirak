package claudecode

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// WS-WRITE (task #1858, D119): the argv of a run that may write files and run commands in a workspace's container. A closed shape of its own: the resume argv of the container with
// the worker's tool set, bypassPermissions (D153: the CLI's questions are lifted; the deny rules stay), an allow list that is the closed function of the run's directory, hooks and MCP off.

const cwUUID = "0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f"

func cwConfig() ContainerWorkArgvConfig {
	return ContainerWorkArgvConfig{UUID: cwUUID, MaxTurns: 40, Root: "/work/proj", Transcript: ContainerClaude + "/projects/-work-proj/" + cwUUID + ".jsonl"}
}

func cwBuild(t *testing.T) []string {
	t.Helper()
	argv, err := BuildContainerWorkArgv(cwConfig())
	if err != nil {
		t.Fatal(err)
	}
	return argv
}

func TestTheContainerWorkArgvShapeIsPinned(t *testing.T) {
	argv := cwBuild(t)
	entries, err := containerWorkEntries()
	if err != nil {
		t.Fatal(err)
	}
	settings, err := renderSettingsDoc("/work/proj", entries, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-p", "--resume", cwConfig().Transcript, "--output-format", "stream-json", "--verbose", "--permission-mode", "bypassPermissions", "--permission-prompts", "none",
		"--setting-sources", "user", "--strict-mcp-config", "--settings", settings, "--tools", "Read,Glob,Grep,Edit,Write,Bash",
		"--allowedTools", "Read,Glob,Grep,Bash,Edit(//work/proj/**),Write(//work/proj/**)", "--disallowedTools", "mcp__*", "--max-turns", "40"}
	if !slices.Equal(argv, want) {
		t.Fatalf("argv\n got %q\nwant %q", argv, want)
	}
	if err := CheckArgvContainerWork(argv); err != nil || !IsWorkArgv(argv) {
		t.Fatalf("the built argv fails its own check: %v", err)
	}
	c := cwConfig()
	c.Model, c.MaxBudgetUSD = "claude-sonnet-5-5", "2.50"
	full, err := BuildContainerWorkArgv(c)
	if err != nil || CheckArgvContainerWork(full) != nil || !slices.Contains(full, "--model") || full[len(full)-2] != "--max-budget-usd" {
		t.Fatalf("with a model and a budget: %q %v", full, err)
	}
	c.Root = "/work"
	if a, err := BuildContainerWorkArgv(c); err != nil || !strings.Contains(strings.Join(a, " "), "Edit(//work/**),Write(//work/**)") {
		t.Fatalf("the root /work: %q %v", a, err)
	}
	// nothing else of this package accepts it and it accepts nothing else
	if CheckArgvContainer(argv) == nil || CheckArgvSingleUser(argv, ContainerHome, nil) == nil || CheckArgvCreate(argv, ContainerHome, nil) == nil {
		t.Fatal("another shape's check accepts the work argv")
	}
	ro, err := BuildContainerArgv(ContainerArgvConfig{UUID: cwUUID, MaxTurns: 3, Root: "/work/proj", Tools: []string{"Read"}, Transcript: cwConfig().Transcript})
	if err != nil || IsWorkArgv(ro) || CheckArgvContainerWork(ro) == nil {
		t.Fatal("the read-only resume argv passes as the work argv")
	}
}

func TestTheContainerWorkArgvRefusesWhatIsNotThatShape(t *testing.T) {
	canon := cwBuild(t)
	at := func(w string) int {
		for i, a := range canon {
			if a == w {
				return i
			}
		}
		t.Fatalf("no %q", w)
		return -1
	}
	set := func(i int, v string) func([]string) []string { return func(a []string) []string { a[i] = v; return a } }
	cases := map[string]func([]string) []string{
		"default mode":                   set(at("--permission-mode")+1, "default"),
		"acceptEdits":                    set(at("--permission-mode")+1, "acceptEdits"),
		"dontAsk (the mode before D153)": set(at("--permission-mode")+1, "dontAsk"),
		"prompts asked":                  set(at("--permission-prompts")+1, "stdio"),
		"a tool more":                    set(at("--tools")+1, "Read,Glob,Grep,Edit,Write,Bash,WebFetch"),
		"a tool less":                    set(at("--tools")+1, "Read,Glob,Grep,Edit,Write"),
		"another order":                  set(at("--tools")+1, "Bash,Read,Glob,Grep,Edit,Write"),
		"web search":                     set(at("--tools")+1, "Read,Glob,Grep,Edit,Write,Bash,WebSearch"),
		"allow everything":               set(at("--allowedTools")+1, "Read,Glob,Grep,Bash,Edit,Write"),
		"allow another dir":              set(at("--allowedTools")+1, "Read,Glob,Grep,Bash,Edit(//work/**),Write(//work/**)"),
		"allow the host":                 set(at("--allowedTools")+1, "Read,Glob,Grep,Bash,Edit(//**),Write(//**)"),
		"allow a web tool":               set(at("--allowedTools")+1, "Read,Glob,Grep,Bash,Edit(//work/proj/**),Write(//work/proj/**),WebFetch"),
		"mcp not disallowed":             set(at("--disallowedTools")+1, "none"),
		"project settings":               set(at("--setting-sources")+1, "user,project"),
		"turns zero":                     set(at("--max-turns")+1, "0"),
		"turns word":                     set(at("--max-turns")+1, "many"),
		"turns past the limit":           set(at("--max-turns")+1, "100000"),
		"a host transcript":              set(at("--resume")+1, "/home/u/.claude/projects/-work-proj/"+cwUUID+".jsonl"),
		"transcript not .jsonl":          set(at("--resume")+1, ContainerClaude+"/projects/-work-proj/"+cwUUID),
		"an extra flag":                  func(a []string) []string { return append(a, "--dangerously-skip-permissions") },
		"a second allowed list":          func(a []string) []string { return append(a, "--allowedTools", "WebFetch") },
		"a trailing word":                func(a []string) []string { return append(a, "x") },
		"a bad budget":                   func(a []string) []string { return append(a, "--max-budget-usd", "lots") },
		"a word after a budget":          func(a []string) []string { return append(a, "--max-budget-usd", "2.50", "x") },
		"a second budget":                func(a []string) []string { return append(a, "--max-budget-usd", "2.50", "--max-budget-usd", "3") },
		"a bad model": func(a []string) []string {
			i := at("--verbose") + 1
			return append(append(append([]string{}, a[:i]...), "--model", "x y"), a[i:]...)
		},
		"turns over the limit but four digits": set(at("--max-turns")+1, "5000"),
		"a root with a comma in both places": func(a []string) []string {
			a[at("--settings")+1] = strings.ReplaceAll(a[at("--settings")+1], "/work/proj", "/work/a,b")
			a[at("--allowedTools")+1] = "Read,Glob,Grep,Bash,Edit(//work/a,b/**),Write(//work/a,b/**)"
			return a
		},
		"an unclean root in both places": func(a []string) []string {
			a[at("--settings")+1] = strings.ReplaceAll(a[at("--settings")+1], "/work/proj", "/work/x/../proj")
			a[at("--allowedTools")+1] = "Read,Glob,Grep,Bash,Edit(//work/x/../proj/**),Write(//work/x/../proj/**)"
			return a
		},
		"nil":     func([]string) []string { return nil },
		"-p only": func([]string) []string { return []string{"-p"} },
		"strict mcp dropped": func(a []string) []string {
			i := at("--strict-mcp-config")
			return append(append([]string{}, a[:i]...), a[i+1:]...)
		},
		"settings with a hook":   set(at("--settings")+1, strings.Replace(canon[at("--settings")+1], `"disableAllHooks":true`, `"disableAllHooks":false`, 1)),
		"settings with sandbox":  set(at("--settings")+1, strings.Replace(canon[at("--settings")+1], `{"disableAllHooks":true`, `{"sandbox":{"enabled":false},"disableAllHooks":true`, 1)),
		"settings outside /work": set(at("--settings")+1, strings.ReplaceAll(canon[at("--settings")+1], "/work/proj", "/etc")),
		"settings with an allow": set(at("--settings")+1, strings.Replace(canon[at("--settings")+1], `"permissions":{`, `"permissions":{"allow":["Bash(*)"],`, 1)),
	}
	for name, mod := range cases {
		if err := CheckArgvContainerWork(mod(append([]string(nil), canon...))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// the builder refuses what the checker would
	for name, mod := range map[string]func(*ContainerWorkArgvConfig){
		"a root outside /work": func(c *ContainerWorkArgvConfig) { c.Root = "/etc" },
		"a root with a comma":  func(c *ContainerWorkArgvConfig) { c.Root = "/work/a,b" },
		"a root with a paren":  func(c *ContainerWorkArgvConfig) { c.Root = "/work/a)b" },
		"a root with a space":  func(c *ContainerWorkArgvConfig) { c.Root = "/work/a b" },
		"a root with ..":       func(c *ContainerWorkArgvConfig) { c.Root = "/work/../etc" },
		"a bad uuid":           func(c *ContainerWorkArgvConfig) { c.UUID = "x" },
		"turns zero":           func(c *ContainerWorkArgvConfig) { c.MaxTurns = 0 },
		"turns past the limit": func(c *ContainerWorkArgvConfig) { c.MaxTurns = 5000 },
		"another session's transcript": func(c *ContainerWorkArgvConfig) {
			c.Transcript = ContainerClaude + "/projects/-work-proj/1b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f.jsonl"
		},
		"a transcript of other": func(c *ContainerWorkArgvConfig) { c.Transcript = ContainerClaude + "/projects/-work-proj/other.jsonl" },
		"a host transcript":     func(c *ContainerWorkArgvConfig) { c.Transcript = "/home/u/.claude/projects/-w/" + cwUUID + ".jsonl" },
		"a bad model":           func(c *ContainerWorkArgvConfig) { c.Model = "x y" },
	} {
		c := cwConfig()
		mod(&c)
		if _, err := BuildContainerWorkArgv(c); err == nil {
			t.Errorf("builder: %s: accepted", name)
		}
	}
}

func mustContainerEntries(t *testing.T) []string {
	t.Helper()
	e, err := denyEntries(ContainerHome, nil)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// D123 (on #117): a work run's environment has NO CLAUDE_CODE_SUBPROCESS_ENV_SCRUB. On Linux the variable runs every Bash command in an isolated PID namespace (and turns on the
// sandbox's credential handling), which a container with no capabilities cannot make: a work run could not run one command. The token in the shell's environment is part of the
// risk D119 accepted (ADR-038 A8). No EnvConfig produces the variable, and the work run's environment is the read-only container run's.
func TestAContainerWorkRunsEnvironmentHasNoSubprocessScrub(t *testing.T) {
	for _, c := range []EnvConfig{
		{Home: "/home/ws", Lang: "C.UTF-8", SingleUser: true},
		{Home: "/home/ws", Lang: "C.UTF-8"},
		{Home: "/home/ws", Lang: "C.UTF-8", CreateConfigDir: ContainerClaude},
	} {
		e, err := ScrubEnv([]string{"CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1", "PATH=/x"}, c)
		if err != nil {
			t.Fatal(err)
		}
		for _, kv := range e {
			if strings.HasPrefix(kv, "CLAUDE_CODE_SUBPROCESS_ENV_SCRUB") {
				t.Errorf("%+v: the environment has %q", c, kv)
			}
		}
	}
}

// D127 item 1 (HOTFIX #1930 part C): the settings document of a work run has NO read block (with it Bash was denied under dontAsk for a subshell and `python3 -c`), and denies
// Read, Glob, Grep and Edit of //run/secrets and below. The checker accepts that document only, and the read-only container shape keeps its block.
func TestTheWorkRunsSettingsHaveNoReadBlockAndDenyTheContainersSecrets(t *testing.T) {
	argv := cwBuild(t)
	var settings string
	for i, a := range argv {
		if a == "--settings" {
			settings = argv[i+1]
		}
	}
	var d singleSettingsDoc
	if err := jsonUnmarshalStrict(settings, &d); err != nil {
		t.Fatal(err)
	}
	if d.Permissions.BlockReadsOutsideWorkingDirectories {
		t.Error("a work run's settings block reads outside the working directory (D127 item 1)")
	}
	for _, tool := range []string{"Read", "Glob", "Grep", "Edit"} {
		for _, rule := range []string{tool + "(//run/secrets)", tool + "(//run/secrets/**)"} {
			if !slices.Contains(d.Permissions.Deny, rule) {
				t.Errorf("the deny list lacks %s", rule)
			}
		}
	}
	if root, err := settingsRootOf(settings); err != nil || root != "/work/proj" {
		t.Errorf("settingsRootOf: %q %v", root, err)
	}
	swap := func(f func(string) string) []string {
		out := slices.Clone(argv)
		for i, a := range out {
			if a == "--settings" {
				out[i+1] = f(out[i+1])
			}
		}
		return out
	}
	if err := CheckArgvContainerWork(swap(func(s string) string {
		return strings.Replace(s, `"blockReadsOutsideWorkingDirectories":false`, `"blockReadsOutsideWorkingDirectories":true`, 1)
	})); err == nil {
		t.Error("the checker accepts a work run that blocks reads")
	}
	if err := CheckArgvContainerWork(swap(func(s string) string {
		return strings.ReplaceAll(s, `"Read(//run/secrets)",`, "")
	})); err == nil {
		t.Error("the checker accepts a work run that does not deny //run/secrets")
	}
	ro, err := BuildContainerArgv(ContainerArgvConfig{UUID: cwUUID, MaxTurns: 3, Root: "/work/proj", Tools: []string{"Read"}, Transcript: cwConfig().Transcript})
	if err != nil || !strings.Contains(strings.Join(ro, " "), `\"blockReadsOutsideWorkingDirectories\":true`) && !strings.Contains(strings.Join(ro, " "), `"blockReadsOutsideWorkingDirectories":true`) {
		t.Errorf("the read-only container run lost its read block: %v", err)
	}
}

// D153 (task #2141, DQ-LIVE3-a): the deny list of a container work run is the FILES THAT HOLD A SECRET, not the whole of /proc and /sys (the Grep of /proc/meminfo of the rc.23 live test was
// refused by Cirak's own `Grep(//proc/**)`). What stays denied, for Read, Glob, Grep and Edit: the CLI's credential and settings directory, the GitHub CLI's, /run/secrets (the Claude
// token's file and the profile's secrets), and below /proc the files of a process that hold what it holds. The read-only container shape keeps the whole of /proc and /sys (golden test).
func TestTheWorkRunsDenyListIsTheSecretFilesAndNotTheWholeOfProcAndSys(t *testing.T) {
	argv := cwBuild(t)
	var settings string
	for i, a := range argv {
		if a == "--settings" {
			settings = argv[i+1]
		}
	}
	var d singleSettingsDoc
	if err := jsonUnmarshalStrict(settings, &d); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"Read", "Glob", "Grep", "Edit"} {
		for _, p := range []string{"home/ws/.claude", "home/ws/.config/anthropic", "home/ws/.config/gh", "run/secrets", "proc/*/environ", "proc/*/mem", "proc/*/maps", "proc/*/smaps", "proc/*/fd", "proc/*/map_files", "proc/*/root", "proc/*/cwd",
			"proc/*/task/*/environ", "proc/*/task/*/mem", "proc/*/task/*/maps", "proc/*/task/*/smaps", "proc/*/task/*/fd", "proc/*/task/*/map_files", "proc/*/task/*/root", "proc/*/task/*/cwd",
			"home/ws/.config/opencode", "home/ws/.local/share/opencode", "proc/kcore", "proc/keys", "sys/firmware", "sys/kernel/security"} {
			for _, rule := range []string{tool + "(//" + p + ")", tool + "(//" + p + "/**)"} {
				if !slices.Contains(d.Permissions.Deny, rule) {
					t.Errorf("the deny list lacks %s", rule)
				}
			}
		}
		for _, rule := range []string{tool + "(//proc)", tool + "(//proc/**)", tool + "(//sys)", tool + "(//sys/**)"} {
			if slices.Contains(d.Permissions.Deny, rule) {
				t.Errorf("the deny list of a work run still holds %s: /proc/meminfo, /proc/cpuinfo and /sys/fs/cgroup hold no secret", rule)
			}
		}
	}
	// the checker takes that document and no other: the whole of /proc back, or a secret file dropped, is refused
	swap := func(f func(string) string) []string {
		out := slices.Clone(argv)
		for i, a := range out {
			if a == "--settings" {
				out[i+1] = f(out[i+1])
			}
		}
		return out
	}
	if err := CheckArgvContainerWork(swap(func(s string) string {
		return strings.Replace(s, `"Read(//proc/*/environ)",`, `"Read(//proc/**)","Read(//proc/*/environ)",`, 1)
	})); err == nil {
		t.Error("the checker accepts the whole of /proc denied again")
	}
	if err := CheckArgvContainerWork(swap(func(s string) string {
		return strings.ReplaceAll(s, `"Read(//proc/*/environ)",`, "")
	})); err == nil {
		t.Error("the checker accepts a work run that does not deny /proc/*/environ")
	}
	if err := CheckArgvContainerWork(swap(func(s string) string {
		return strings.ReplaceAll(s, `"Read(//home/ws/.config/gh)",`, "")
	})); err == nil {
		t.Error("the checker accepts a work run that does not deny the GitHub CLI's directory")
	}
}

func TestTheWorkDenyEntriesAllowAStarAsAWholeSegmentOnly(t *testing.T) {
	for p, ok := range map[string]bool{"/proc/*/environ": true, "/proc/*/task/*/mem": true, "/run/secrets": true, "/proc/kcore": true,
		"/proc/a*/environ": false, "/proc/**/environ": false, "/proc/*x": false, "/proc/[a]/x": false, "/proc/?/x": false, "/proc/{a,b}": false, "/proc/a(b": false, "/proc/a,b": false,
		"": false, "/": false, "proc/*": false, "/proc/../etc": false, "/proc//x": false} {
		if got := validWorkDenyEntry(p); got != ok {
			t.Errorf("validWorkDenyEntry(%q) = %v, want %v", p, got, ok)
		}
	}
	// the single-user and read shapes still refuse a `*`: the star is the work run's alone
	if _, err := denyEntries("/home/ws", []string{"/proc/*/environ"}); err == nil {
		t.Error("the common deny validator accepts a star")
	}
	if es, err := containerWorkEntries(); err != nil || len(es) < 10 {
		t.Errorf("containerWorkEntries: %v %v", es, err)
	}
}

// FIX-2144 (reviews #2156 P2-1, P2-2 and P3-1): the files a process holds or leads to are denied in BOTH forms (`/proc/*/X` and `/proc/*/task/*/X`) for every X of workProcFiles, `root` and
// `cwd` (the path aliases of a denied file, `/proc/self/root/run/secrets/x`) among them; the profile's OpenCode configuration (every secret reference replaced by its value) and its data
// directory are on the list; the sentence of the record and the list say the same (the test reads the record).
func TestTheWorkDenyListCoversEveryProcFileInBothFormsAndTheOpenCodeFiles(t *testing.T) {
	have := map[string]bool{}
	for _, p := range ContainerWorkDeny {
		have[p] = true
	}
	for _, f := range workProcFiles {
		for _, p := range []string{"/proc/*/" + f, "/proc/*/task/*/" + f} {
			if !have[p] {
				t.Errorf("the work deny list lacks %s", p)
			}
		}
	}
	for _, f := range []string{"environ", "mem", "maps", "smaps", "fd", "map_files", "root", "cwd"} {
		if !slices.Contains(workProcFiles, f) {
			t.Errorf("workProcFiles lacks %s", f)
		}
	}
	for _, p := range []string{ContainerHome + "/.config/opencode", ContainerHome + "/.local/share/opencode", ContainerHome + "/.config/gh", "/run/secrets"} {
		if !have[p] {
			t.Errorf("the work deny list lacks %s", p)
		}
	}
	b, err := os.ReadFile("../../../docs/adr/ADR-038-A8-claude-may-write-and-run-commands-in-a-workspace.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"`/proc/*/root`", "`/proc/*/cwd`", "`map_files`", "`/home/ws/.config/opencode`", "`/home/ws/.local/share/opencode`", "path aliases"} {
		if !strings.Contains(string(b), w) {
			t.Errorf("the record does not say %s", w)
		}
	}
}
