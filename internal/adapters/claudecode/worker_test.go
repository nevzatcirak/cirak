package claudecode

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ADR-035 slice S2 (D61): the worker profile in the pure core: selection, the canonical worker document, the argv and its
// allow-pattern, the four checkers against each other, the closed worker environment, the temp directory and the record.

const (
	wkHome      = "/home/u"
	wkLifecycle = "/srv/workers"
	wkRootA     = "/srv/workers/a"
	wkRootB     = "/srv/workers/b"
	wkBase      = "/home/u/.local/state/cirak/claude-worker"
	wkUUID      = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
)

var wkEgress = []string{"github.com", "api.github.com", "codeload.github.com", "proxy.golang.org", "sum.golang.org"}

func wkPolicy() WorkerPolicy {
	return WorkerPolicy{Home: wkHome, Deny: []string{"/home/u/.config/cirak", "/run/user/1000"}, Roots: []string{wkRootA, wkRootB},
		Lifecycle: wkLifecycle, Egress: append([]string(nil), wkEgress...), ConfigBase: wkBase,
		OpenCode:    []string{"/home/u/.config/opencode", "/home/u/.local/share/opencode"},
		CommandDirs: []string{"/home/u/.local/share/claude/versions"}, Toolchain: []string{"/home/u/sdk/go"}}
}

// wkRun is worker b's run of d = /srv/workers/b/repo, with worker C's OpenCode tree and both credential directories listed.
func wkRun(t *testing.T) WorkerRun {
	t.Helper()
	r, err := wkPolicy().Run(wkRootB, wkRootB+"/repo", []string{"a", "b", "c", ".gh"}, []string{"a", "b", "c"})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func wkTranscript(r WorkerRun) string {
	return r.ConfigDir + "/projects/-srv-workers-b-repo/" + wkUUID + ".jsonl"
}

func wkArgvConfig(r WorkerRun) WorkerArgvConfig {
	return WorkerArgvConfig{UUID: wkUUID, MaxTurns: 300, Transcript: wkTranscript(r), Run: r}
}

func wkBuild(t *testing.T, r WorkerRun) []string {
	t.Helper()
	argv, err := BuildWorkerArgv(wkArgvConfig(r))
	if err != nil {
		t.Fatal(err)
	}
	return argv
}

func TestWorkerSelectionIsCanonicalContainment(t *testing.T) {
	p := wkPolicy()
	for d, want := range map[string]string{
		wkRootB:                 wkRootB,
		wkRootB + "/repo":       wkRootB,
		wkRootB + "/repo/x/y":   wkRootB,
		wkRootA + "/r":          wkRootA,
		"/srv/workers/bb":       "", // a sibling sharing the prefix string: not under the root
		"/srv/workers/b2/repo":  "",
		"/srv/workers":          "", // the lifecycle root itself
		"/srv/other/b":          "",
		"/srv/workers/c/oc":     "", // worker C's OpenCode tree is not a Claude worker root
		"/srv/elsewhere/a b(c)": "", // outside every worker root the read-only profile is untouched, whatever the spelling
	} {
		got, err := p.Select(d)
		if err != nil || got != want {
			t.Errorf("Select(%q) = %q, %v; want %q", d, got, err, want)
		}
	}
	// a symlinked spelling of a worker root never selects it: d is always the canonical path, and the canonical d of a session
	// below /srv/link-to-workers/b is /srv/workers/b/..., so only a root configured canonically matches
	alias := wkPolicy()
	alias.Roots = []string{"/srv/link/a", "/srv/link/b"}
	alias.Lifecycle = "/srv/link"
	if got, err := alias.Select(wkRootB + "/repo"); err != nil || got != "" {
		t.Errorf("a symlinked root spelling selected %q, %v", got, err)
	}
}

func TestWorkerPathCharsetIsRefusedNeverFallsBack(t *testing.T) {
	p := wkPolicy()
	for _, d := range []string{wkRootB + "/a b", wkRootB + "/a,b", wkRootB + "/a(b", wkRootB + "/a)b", wkRootB + "/a\tb", wkRootB + "/é", wkRootB + "/a:b", wkRootB + "/a@b"} {
		if got, err := p.Select(d); !errors.Is(err, ErrWorkerPathCharset) || got != "" {
			t.Errorf("Select(%q) = %q, %v; want worker_path_charset", d, got, err)
		}
	}
	for _, root := range []string{"/srv/work ers/b", "/srv/workers/b,c", "/srv/(w)/b", "/srv/w*/b"} {
		bad := wkPolicy()
		bad.Roots = []string{root}
		bad.Lifecycle = root[:strings.LastIndex(root, "/")]
		if err := bad.Check(); err == nil {
			t.Errorf("worker root %q accepted", root)
		}
	}
}

func TestWorkerPolicyCheckRefusals(t *testing.T) {
	for name, mod := range map[string]func(*WorkerPolicy){
		"no OpenCode layout":       func(p *WorkerPolicy) { p.OpenCode = nil },
		"name over 8 characters":   func(p *WorkerPolicy) { p.Roots = []string{"/srv/workers/abcdefghi"} },
		"upper-case name":          func(p *WorkerPolicy) { p.Roots = []string{"/srv/workers/B"} },
		"root not a direct child":  func(p *WorkerPolicy) { p.Roots = []string{"/srv/workers/x/b"} },
		"duplicate name":           func(p *WorkerPolicy) { p.Roots = []string{wkRootB, wkRootB} },
		"egress with a scheme":     func(p *WorkerPolicy) { p.Egress = []string{"https://github.com"} },
		"egress with a wildcard":   func(p *WorkerPolicy) { p.Egress = []string{"*.github.com"} },
		"egress with a port":       func(p *WorkerPolicy) { p.Egress = []string{"github.com:443"} },
		"egress with a path":       func(p *WorkerPolicy) { p.Egress = []string{"github.com/x"} },
		"egress duplicate":         func(p *WorkerPolicy) { p.Egress = []string{"github.com", "github.com"} },
		"egress over 32":           func(p *WorkerPolicy) { p.Egress = wkManyHosts(33) },
		"lifecycle charset":        func(p *WorkerPolicy) { p.Lifecycle = "/srv/work ers" },
		"bad home":                 func(p *WorkerPolicy) { p.Home = "relative" },
		"no root":                  func(p *WorkerPolicy) { p.Roots = nil },
		"root over the config dir": func(p *WorkerPolicy) { p.ConfigBase = wkRootB + "/cfg" },
	} {
		p := wkPolicy()
		mod(&p)
		if err := p.Check(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	p := wkPolicy()
	p.Egress = wkManyHosts(32)
	if err := p.Check(); err != nil {
		t.Errorf("32 egress hosts refused: %v", err)
	}
	p.Egress = nil
	if err := p.Check(); err != nil {
		t.Errorf("an empty egress list (no network) refused: %v", err)
	}
	p = wkPolicy()
	p.OpenCode = nil
	if _, err := p.Run(wkRootB, wkRootB, nil, nil); !errors.Is(err, ErrOpenCodeLayoutUnknown) {
		t.Errorf("the worker run without the OpenCode layout = %v", err)
	}
}

func wkManyHosts(n int) []string {
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, fmt.Sprintf("h%d.example.org", i))
	}
	return out
}

// wkDoc decodes the rendered worker document generically, so key presence (a false switch must be written, not omitted) is
// visible.
func wkDoc(t *testing.T, r WorkerRun) map[string]any {
	t.Helper()
	s, err := RenderWorkerSettings(r)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func strs(t *testing.T, v any) []string {
	t.Helper()
	l, ok := v.([]any)
	if !ok {
		t.Fatalf("not an array: %#v", v)
	}
	out := []string{}
	for _, x := range l {
		out = append(out, x.(string))
	}
	return out
}

func obj(t *testing.T, m map[string]any, k string) map[string]any {
	t.Helper()
	o, ok := m[k].(map[string]any)
	if !ok {
		t.Fatalf("%s is not an object: %#v", k, m[k])
	}
	return o
}

func TestWorkerDocumentCarriesEveryRuleAndSwitch(t *testing.T) {
	r := wkRun(t)
	m := wkDoc(t, r)
	perm := obj(t, m, "permissions")
	deny := strs(t, perm["deny"])
	has := func(rule string) bool { return slices.Contains(deny, rule) }
	// the deny rules for every entry of the deny list, P and O, for each of the six tools
	var lists [][]string
	lists = append(lists, r.Deny, r.Persist, r.Other)
	for _, list := range lists {
		for _, p := range list {
			for _, tool := range []string{"Read", "Glob", "Grep", "Edit", "Write", "Bash"} {
				if !has(tool+"(/"+p+")") || !has(tool+"(/"+p+"/**)") {
					t.Errorf("no %s deny rule for %s", tool, p)
				}
			}
		}
	}
	for _, p := range []string{"/home/u/.claude", "/home/u/.config/anthropic", "/proc", "/sys", "/home/u/.config/cirak", "/run/user/1000"} {
		if !slices.Contains(r.Deny, p) {
			t.Errorf("deny list misses %s", p)
		}
	}
	for _, rel := range []string{".bashrc", ".profile", ".bash_profile", ".zshrc", ".gitconfig", ".config/git", ".config/systemd", ".local/bin", ".ssh", ".config/gh", ".netrc", ".git-credentials", ".aws"} {
		if !slices.Contains(r.Persist, wkHome+"/"+rel) {
			t.Errorf("P misses ~/%s", rel)
		}
	}
	if !slices.Contains(r.Persist, "/home/u/.local/share/claude/versions") {
		t.Error("P misses the claude command directory")
	}
	if perm["disableBypassPermissionsMode"] != "disable" || perm["disableAutoMode"] != "disable" || perm["blockReadsOutsideWorkingDirectories"] != true {
		t.Errorf("permission switches %#v", perm)
	}
	sb := obj(t, m, "sandbox")
	for k, want := range map[string]any{"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false,
		"enableWeakerNestedSandbox": false, "enableWeakerNetworkIsolation": false, "allowNestedUserNamespaces": false, "allowAppleEvents": false} {
		if got, ok := sb[k]; !ok || got != want {
			t.Errorf("sandbox.%s = %#v (present %v), want %v", k, got, ok, want)
		}
	}
	if ex := strs(t, sb["excludedCommands"]); len(ex) != 0 {
		t.Errorf("excludedCommands %q", ex)
	}
	net := obj(t, sb, "network")
	for _, k := range []string{"allowAllUnixSockets", "allowLocalBinding"} {
		if got, ok := net[k]; !ok || got != false {
			t.Errorf("sandbox.network.%s = %#v (present %v)", k, got, ok)
		}
	}
	if _, ok := net["allowUnixSockets"]; ok {
		t.Error("an allowUnixSockets list is rendered")
	}
	if got := strs(t, net["allowedDomains"]); !slices.Equal(got, wkEgress) {
		t.Errorf("allowedDomains %q", got)
	}
	fsb := obj(t, sb, "filesystem")
	denyRead := strs(t, fsb["denyRead"])
	for _, p := range append([]string{wkHome, wkLifecycle, wkRootA, wkLifecycle + "/c"}, r.Deny...) {
		if !slices.Contains(denyRead, p) {
			t.Errorf("denyRead misses %s", p)
		}
	}
	if got, want := strs(t, fsb["allowRead"]), []string{"/home/u/sdk/go", "/srv/workers/.gh/b", "/srv/workers/b/repo", "/tmp/cw-b"}; !slices.Equal(got, want) {
		t.Errorf("allowRead = %q, want exactly %q", got, want)
	}
	if got := strs(t, fsb["allowWrite"]); !slices.Equal(got, []string{"/tmp/cw-b"}) {
		t.Errorf("allowWrite = %q", got)
	}
	denyWrite := strs(t, fsb["denyWrite"])
	for _, p := range []string{wkRootA, wkLifecycle + "/c", "/srv/workers/.gh/a", "/tmp/cw-a", wkBase + "/a", wkBase + "/b", "/home/u/.ssh"} {
		if !slices.Contains(denyWrite, p) {
			t.Errorf("denyWrite misses %s", p)
		}
	}
	if excl := strs(t, m["claudeMdExcludes"]); len(excl) != 4 || excl[0] != r.Dir+"/CLAUDE.md" {
		t.Errorf("claudeMdExcludes %q", excl)
	}
	for k, want := range map[string]any{"disableAllHooks": true, "autoMemoryEnabled": false, "fileCheckpointingEnabled": false, "disableClaudeAiConnectors": true, "syncClaudeAiPlugins": false} {
		if m[k] != want {
			t.Errorf("%s = %#v", k, m[k])
		}
	}
}

func TestWorkerOtherRootsAndTheOwnCredentialException(t *testing.T) {
	r := wkRun(t)
	for _, p := range []string{wkRootA, "/srv/workers/c", "/srv/workers/.gh/a", "/srv/workers/.gh/c", "/tmp/cw-a", "/home/u/.config/opencode", "/home/u/.local/share/opencode"} {
		if !slices.Contains(r.Other, p) {
			t.Errorf("O misses %s", p)
		}
	}
	for _, p := range []string{wkRootB, "/srv/workers/.gh/b", "/srv/workers/.gh", "/tmp/cw-b"} {
		if slices.Contains(r.Other, p) {
			t.Errorf("O holds this worker's own %s", p)
		}
	}
	deny := strs(t, obj(t, wkDoc(t, r), "permissions")["deny"])
	own := "/srv/workers/.gh/b"
	for _, tool := range []string{"Edit", "Write"} {
		if !slices.Contains(deny, tool+"(/"+own+")") || !slices.Contains(deny, tool+"(/"+own+"/**)") {
			t.Errorf("no %s deny rule for the own credential directory", tool)
		}
	}
	for _, tool := range []string{"Read", "Glob", "Grep", "Bash"} {
		for _, rule := range deny {
			if strings.HasPrefix(rule, tool+"(/"+own) {
				t.Errorf("a %s deny rule for the own credential directory: %s", tool, rule)
			}
		}
	}
	// every worker's CLAUDE_CONFIG_DIR is in the deny list, this worker's own included (Q7 a)
	for _, w := range []string{"a", "b"} {
		if !slices.Contains(r.Deny, wkBase+"/"+w) || !slices.Contains(deny, "Read(/"+wkBase+"/"+w+")") {
			t.Errorf("the config directory of %s is not denied", w)
		}
	}
	if r.ConfigDir != wkBase+"/b" || r.GHDir != "/srv/workers/.gh/b" || r.TmpDir != "/tmp/cw-b" {
		t.Errorf("run dirs %+v", r)
	}
}

func TestWorkerUserSettingsHaveNoAllowList(t *testing.T) {
	r := wkRun(t)
	s, err := RenderWorkerUserSettings(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"allowRead", "allowWrite", "allowedDomains", "excludedCommands", "\"allow\"", "additionalDirectories", "allowUnixSockets"} {
		if strings.Contains(s, k) {
			t.Errorf("the pinned user settings carry %s", k)
		}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	sb := obj(t, m, "sandbox")
	if sb["allowUnsandboxedCommands"] != false || sb["failIfUnavailable"] != true || obj(t, sb, "network")["allowAllUnixSockets"] != false {
		t.Errorf("user sandbox switches %#v", sb)
	}
	if got := strs(t, obj(t, m, "permissions")["deny"]); !slices.Equal(got, r.permissions().Deny) {
		t.Error("the user settings deny rules differ from the inline ones")
	}
}

func TestWorkerArgvShapeIsPinned(t *testing.T) {
	r := wkRun(t)
	argv := wkBuild(t, r)
	settings, err := RenderWorkerSettings(r)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-p", "--resume", wkTranscript(r), "--output-format", "stream-json", "--verbose",
		"--permission-mode", "dontAsk", "--permission-prompts", "none", "--setting-sources", "user", "--strict-mcp-config",
		"--settings", settings, "--tools", "Read,Glob,Grep,Edit,Write,Bash",
		"--allowedTools", "Read,Glob,Grep,Bash,Edit(//srv/workers/b/repo/**),Write(//srv/workers/b/repo/**)",
		"--disallowedTools", "mcp__*", "--max-turns", "300"}
	if !slices.Equal(argv, want) {
		t.Fatalf("argv\n got %q\nwant %q", argv, want)
	}
	if err := CheckArgvWorker(argv, r); err != nil {
		t.Fatalf("the built argv fails its own check: %v", err)
	}
	for _, a := range strings.Split(argv[18], ",") {
		if a == "Edit" || a == "Write" {
			t.Fatalf("a bare %s in --allowedTools", a)
		}
	}
	c := wkArgvConfig(r)
	c.Model, c.MaxBudgetUSD = "claude-opus-5-5", "5"
	full, err := BuildWorkerArgv(c)
	if err != nil || CheckArgvWorker(full, r) != nil || full[6] != "--model" || full[len(full)-2] != "--max-budget-usd" {
		t.Fatalf("with model and budget: %q %v", full, err)
	}
	// the read-only tool profile keeps refusing every write tool: the worker set is a second set, not a widened one
	for _, tool := range []string{"Edit", "Write", "Bash"} {
		if CheckToolProfile([]string{"Read", tool}) == nil {
			t.Errorf("CheckToolProfile accepts %s", tool)
		}
	}
}

func TestCheckArgvWorkerRefusesEveryDeviation(t *testing.T) {
	r := wkRun(t)
	base := wkBuild(t, r)
	idx := func(flag string) int { return slices.Index(base, flag) + 1 }
	set := func(i int, v string) []string { a := slices.Clone(base); a[i] = v; return a }
	insert := func(i int, v ...string) []string { return slices.Insert(slices.Clone(base), i, v...) }
	allowed := idx("--allowedTools")
	tools := idx("--tools")
	settingsAt := idx("--settings")
	other := r
	other.Deny = append(slices.Clone(r.Deny), "/home/u/extra")
	otherDoc, err := RenderWorkerSettings(other)
	if err != nil {
		t.Fatal(err)
	}
	noEgress := r
	noEgress.Egress = []string{}
	noEgressDoc, err := RenderWorkerSettings(noEgress)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	_ = json.Unmarshal([]byte(base[settingsAt]), &doc)
	perm := doc["permissions"].(map[string]any)
	perm["deny"] = perm["deny"].([]any)[1:]
	dropped, _ := json.Marshal(doc)
	for name, argv := range map[string][]string{
		"bypassPermissions":          set(idx("--permission-mode"), "bypassPermissions"),
		"auto":                       set(idx("--permission-mode"), "auto"),
		"acceptEdits":                set(idx("--permission-mode"), "acceptEdits"),
		"default mode":               set(idx("--permission-mode"), "default"),
		"skip flag":                  insert(len(base), "--dangerously-skip-permissions"),
		"allow skip flag":            insert(idx("--verbose"), "--allow-dangerously-skip-permissions"),
		"a seventh tool":             set(tools, "Read,Glob,Grep,Edit,Write,Bash,NotebookEdit"),
		"WebFetch":                   set(tools, "Read,Glob,Grep,Edit,Write,Bash,WebFetch"),
		"tools *":                    set(tools, "*"),
		"tools default":              set(tools, "default"),
		"reordered tools":            set(tools, "Read,Glob,Grep,Bash,Edit,Write"),
		"reordered allowedTools":     set(allowed, "Read,Grep,Glob,Bash,Edit(//srv/workers/b/repo/**),Write(//srv/workers/b/repo/**)"),
		"bare Edit":                  set(allowed, "Read,Glob,Grep,Bash,Edit,Write(//srv/workers/b/repo/**)"),
		"bare Write":                 set(allowed, "Read,Glob,Grep,Bash,Edit(//srv/workers/b/repo/**),Write"),
		"Edit scoped to the parent":  set(allowed, "Read,Glob,Grep,Bash,Edit(//srv/workers/b/**),Write(//srv/workers/b/repo/**)"),
		"Edit scoped to a sibling":   set(allowed, "Read,Glob,Grep,Bash,Edit(//srv/workers/a/repo/**),Write(//srv/workers/b/repo/**)"),
		"Edit scoped to everything":  set(allowed, "Read,Glob,Grep,Bash,Edit(//**),Write(//srv/workers/b/repo/**)"),
		"Write scoped to a sibling":  set(allowed, "Read,Glob,Grep,Bash,Edit(//srv/workers/b/repo/**),Write(//srv/workers/a/**)"),
		"a rule dropped":             set(settingsAt, string(dropped)),
		"doc for another deny list":  set(settingsAt, otherDoc),
		"doc for an empty egress":    set(settingsAt, noEgressDoc),
		"a positional":               insert(len(base), "do something"),
		"max turns 1001":             set(idx("--max-turns"), "1001"),
		"max turns 0":                set(idx("--max-turns"), "0"),
		"no allowedTools":            slices.Delete(slices.Clone(base), allowed-1, allowed+1),
		"resume in ~/.claude":        set(idx("--resume"), "/home/u/.claude/projects/-srv-workers-b-repo/"+wkUUID+".jsonl"),
		"resume in another worker":   set(idx("--resume"), wkBase+"/a/projects/-srv-workers-b-repo/"+wkUUID+".jsonl"),
		"setting sources project":    set(idx("--setting-sources"), "user,project"),
		"mcp allowed":                set(idx("--disallowedTools"), "none"),
		"no strict mcp":              slices.Delete(slices.Clone(base), idx("--strict-mcp-config")-1, idx("--strict-mcp-config")),
		"budget without a value":     insert(len(base), "--max-budget-usd"),
		"budget then a positional":   insert(len(base), "--max-budget-usd", "5", "x"),
		"permission prompts allowed": set(idx("--permission-prompts"), "all"),
	} {
		if err := CheckArgvWorker(argv, r); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// the checker pins d byte for byte: the argv of b/repo is refused for b/other
	elsewhere, err := wkPolicy().Run(wkRootB, wkRootB+"/other", []string{"a", "b", "c", ".gh"}, []string{"a", "b", "c"})
	if err != nil {
		t.Fatal(err)
	}
	if CheckArgvWorker(base, elsewhere) == nil {
		t.Error("an argv for another d was accepted")
	}
}

func TestBuildWorkerArgvRefusals(t *testing.T) {
	r := wkRun(t)
	for name, mod := range map[string]func(*WorkerArgvConfig){
		"bad uuid":              func(c *WorkerArgvConfig) { c.UUID = "x" },
		"bad model":             func(c *WorkerArgvConfig) { c.Model = "a b" },
		"turns 0":               func(c *WorkerArgvConfig) { c.MaxTurns = 0 },
		"turns 1001":            func(c *WorkerArgvConfig) { c.MaxTurns = 1001 },
		"bad budget":            func(c *WorkerArgvConfig) { c.MaxBudgetUSD = "1e3" },
		"transcript in ~":       func(c *WorkerArgvConfig) { c.Transcript = "/home/u/.claude/projects/n/" + wkUUID + ".jsonl" },
		"transcript other uuid": func(c *WorkerArgvConfig) { c.Transcript = r.ConfigDir + "/projects/n/" + suUUID2 + ".jsonl" },
		"d outside its root":    func(c *WorkerArgvConfig) { c.Run.Dir = "/srv/workers/a/x" },
	} {
		c := wkArgvConfig(r)
		mod(&c)
		if _, err := BuildWorkerArgv(c); err == nil {
			t.Errorf("%s: built", name)
		}
	}
}

const suUUID2 = "1a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"

// Each of the four checkers refuses the three other shapes (3.5).
func TestFourCheckersRefuseEachOthersShapes(t *testing.T) {
	r := wkRun(t)
	worker := wkBuild(t, r)
	create, err := BuildCreateArgv(ccConfig())
	if err != nil {
		t.Fatal(err)
	}
	single := suBuild(t, nil)
	two, err := BuildArgv(ArgvConfig{UUID: suUUID, Model: "claude-sonnet-5-5", MaxTurns: 20, Root: suRoot, Tools: []string{"Read", "Glob", "Grep"}})
	if err != nil {
		t.Fatal(err)
	}
	checkers := map[string]func([]string) error{
		"CheckArgv":           CheckArgv,
		"CheckArgvSingleUser": func(a []string) error { return CheckArgvSingleUser(a, suHome, suDeny()) },
		"CheckArgvCreate":     func(a []string) error { return CheckArgvCreate(a, suHome, suDeny()) },
		"CheckArgvWorker":     func(a []string) error { return CheckArgvWorker(a, r) },
	}
	shapes := map[string][]string{"CheckArgv": two, "CheckArgvSingleUser": single, "CheckArgvCreate": create, "CheckArgvWorker": worker}
	for owner, argv := range shapes {
		for name, check := range checkers {
			err := check(argv)
			if name == owner && err != nil {
				t.Errorf("%s refuses its own shape: %v", name, err)
			}
			if name != owner && err == nil {
				t.Errorf("%s accepts the %s shape", name, owner)
			}
		}
	}
	// a worker argv whose home is the single-user home still cannot pass the single-user checker
	if CheckArgvSingleUser(worker, wkHome, nil) == nil || CheckArgvCreate(worker, wkHome, nil) == nil {
		t.Error("a read-only checker accepts the worker argv for the worker's home")
	}
}

func TestWorkerEnvironmentIsTheClosedList(t *testing.T) {
	r := wkRun(t)
	env, err := ScrubEnv([]string{"GH_TOKEN=leak", "CLAUDE_CONFIG_DIR=/evil", "TMPDIR=/evil"}, EnvConfig{Home: wkHome, Lang: "C.UTF-8", Worker: WorkerEnvOf(r)})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/u", "LANG=C.UTF-8", "TERM=dumb",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1",
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING=1",
		"GOCACHE=/srv/workers/b/repo/.cache/go-build", "GOMODCACHE=/srv/workers/b/repo/.cache/go-mod",
		"TMPDIR=/tmp/cw-b", "GOTMPDIR=/tmp/cw-b",
		"GH_CONFIG_DIR=/srv/workers/.gh/b", "GIT_CONFIG_GLOBAL=/srv/workers/.gh/b/gitconfig",
		"CLAUDE_CONFIG_DIR=" + wkBase + "/b"}
	if !slices.Equal(env, want) {
		t.Fatalf("worker env\n got %q\nwant %q", env, want)
	}
	long := WorkerEnvOf(r)
	long.TmpDir = "/tmp/cw-abcdefghi"
	if _, err := ScrubEnv(nil, EnvConfig{Home: wkHome, Lang: "C.UTF-8", Worker: long}); err == nil {
		t.Error("a TMPDIR over 16 bytes was accepted")
	}
	other := WorkerEnvOf(r)
	other.TmpDir = "/var/tmp/x"
	if _, err := ScrubEnv(nil, EnvConfig{Home: wkHome, Lang: "C.UTF-8", Worker: other}); err == nil {
		t.Error("a TMPDIR outside /tmp/cw- was accepted")
	}
	// a read-only run's environment is byte-identical to today's
	ro, err := ScrubEnv(nil, EnvConfig{Home: wkHome, Lang: "C.UTF-8", SingleUser: true})
	if err != nil || !slices.Equal(ro, want[:9]) {
		t.Fatalf("read-only env %q, %v", ro, err)
	}
}

func TestWorkerTmpCheckRefusesSymlinkOwnerAndMode(t *testing.T) {
	const p = "/tmp/cw-b"
	for name, tc := range map[string]struct {
		info FileInfo
		ok   bool
	}{
		"private dir": {FileInfo{Mode: fs.ModeDir | 0o700, UID: 1000}, true},
		"symlink":     {FileInfo{Mode: fs.ModeSymlink | 0o777, UID: 1000}, false},
		// the symlink check alone: a link reported with the directory bit and a private mode is still refused
		"private symlink": {FileInfo{Mode: fs.ModeSymlink | fs.ModeDir | 0o700, UID: 1000}, false},
		"foreign owner":   {FileInfo{Mode: fs.ModeDir | 0o700, UID: 1001}, false},
		"root owner":      {FileInfo{Mode: fs.ModeDir | 0o700, UID: 0}, false},
		"mode 0755":       {FileInfo{Mode: fs.ModeDir | 0o755, UID: 1000}, false},
		"mode 0770":       {FileInfo{Mode: fs.ModeDir | 0o770, UID: 1000}, false},
		"mode 0500":       {FileInfo{Mode: fs.ModeDir | 0o500, UID: 1000}, false},
		"sticky":          {FileInfo{Mode: fs.ModeDir | fs.ModeSticky | 0o700, UID: 1000}, false},
		"a regular file":  {FileInfo{Mode: 0o700, UID: 1000}, false},
		"missing (empty)": {FileInfo{}, false},
	} {
		f := fakeFS{}
		if name != "missing (empty)" {
			f[p] = tc.info
		}
		if err := CheckWorkerTmp(f, p, 1000); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestWorkerRecordIgnoresForgedEntries(t *testing.T) {
	const dir = "/state/rec"
	good := FileInfo{Mode: 0o600, UID: 1000, Nlink: 1}
	base := func() fakeFS { return fakeFS{dir: {Mode: fs.ModeDir | 0o700, UID: 1000}, dir + "/" + wkUUID: good} }
	rec := func(f fakeFS) WorkerRecord { return WorkerRecord{Dir: dir, UID: 1000, FS: f} }
	if !rec(base()).Has(wkUUID) {
		t.Fatal("a valid record is not seen")
	}
	for name, mod := range map[string]func(fakeFS){
		"symlinked record":  func(f fakeFS) { f[dir+"/"+wkUUID] = FileInfo{Mode: fs.ModeSymlink | 0o777, UID: 1000} },
		"foreign owner":     func(f fakeFS) { f[dir+"/"+wkUUID] = FileInfo{Mode: 0o600, UID: 0} },
		"mode 0644":         func(f fakeFS) { f[dir+"/"+wkUUID] = FileInfo{Mode: 0o644, UID: 1000} },
		"a directory":       func(f fakeFS) { f[dir+"/"+wkUUID] = FileInfo{Mode: fs.ModeDir | 0o700, UID: 1000} },
		"missing":           func(f fakeFS) { delete(f, dir+"/"+wkUUID) },
		"symlinked dir":     func(f fakeFS) { f[dir] = FileInfo{Mode: fs.ModeSymlink | 0o777, UID: 1000} },
		"open directory":    func(f fakeFS) { f[dir] = FileInfo{Mode: fs.ModeDir | 0o755, UID: 1000} },
		"foreign directory": func(f fakeFS) { f[dir] = FileInfo{Mode: fs.ModeDir | 0o700, UID: 1001} },
	} {
		f := base()
		mod(f)
		if rec(f).Has(wkUUID) {
			t.Errorf("%s: the record counts", name)
		}
	}
	// a name that is not a uuid never counts, whatever is on disk
	f := base()
	f[dir+"/not-a-uuid"] = good
	f[dir+"/"+strings.ToUpper(wkUUID)] = good
	if rec(f).Has("not-a-uuid") || rec(f).Has(strings.ToUpper(wkUUID)) || rec(f).Has("../"+wkUUID) {
		t.Error("a forged record name counts")
	}
}

func TestCheckSandboxToolsNeedsBwrapAndSocat(t *testing.T) {
	exe := FileInfo{Mode: 0o755, UID: 0, Nlink: 1}
	ok := fakeFS{"/usr/bin/bwrap": exe, "/usr/bin/socat": exe}
	if err := CheckSandboxTools(ok, ""); err != nil {
		t.Fatalf("both tools present: %v", err)
	}
	for name, f := range map[string]fakeFS{
		"no bwrap":         {"/usr/bin/socat": exe},
		"no socat":         {"/usr/bin/bwrap": exe},
		"bwrap writable":   {"/usr/bin/bwrap": {Mode: 0o777, UID: 0}, "/usr/bin/socat": exe},
		"bwrap a symlink":  {"/usr/bin/bwrap": {Mode: fs.ModeSymlink | 0o777}, "/usr/bin/socat": exe},
		"socat not exec":   {"/usr/bin/bwrap": exe, "/usr/bin/socat": {Mode: 0o644}},
		"bwrap only in ~/": {"/home/u/bin/bwrap": exe, "/usr/bin/socat": exe},
	} {
		if CheckSandboxTools(f, "") == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestValidTranscriptPathInPinsTheConfigRoot(t *testing.T) {
	cfg := wkBase + "/b"
	good := cfg + "/projects/-srv-workers-b-repo/" + wkUUID + ".jsonl"
	if !ValidTranscriptPathIn(good, cfg) {
		t.Fatal("a worker transcript refused")
	}
	for _, p := range []string{cfg + "/projects/../x/" + wkUUID + ".jsonl", cfg + "/projects/n/x.jsonl", wkBase + "/a/projects/n/" + wkUUID + ".jsonl", cfg + "/projects/n/m/" + wkUUID + ".jsonl"} {
		if ValidTranscriptPathIn(p, cfg) {
			t.Errorf("accepted %s", p)
		}
	}
	// the read-only rule is unchanged: only <home>/.claude/projects
	if !ValidTranscriptPath("/home/u/.claude/projects/n/"+wkUUID+".jsonl", "/home/u") || ValidTranscriptPath(good, "/home/u") {
		t.Error("ValidTranscriptPath changed")
	}
}

// The read-only argv of a session that does not get the worker profile (outside every worker root, or under one without a
// creation record) is today's single-user argv byte for byte: a golden of BuildArgv for fixed inputs, written before S2. The
// runner tests show that such a run gets exactly this builder's output.
func TestReadOnlyArgvGoldenIsUnchanged(t *testing.T) {
	c := suConfig()
	c.Root = wkRootB + "/repo"
	c.SingleUser.Transcript = "/home/u/.claude/projects/-srv-workers-b-repo/" + suUUID + ".jsonl"
	argv, err := BuildArgv(c)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(argv, "\n") + "\n"
	path := filepath.Join("testdata", "readonly_argv_s2.golden")
	if os.Getenv("CIRAK_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("the read-only argv changed\n got %s\nwant %s", got, want)
	}
}

func TestWorkerEntryErrorNamesTheEntryQuotedAndBounded(t *testing.T) {
	p := wkPolicy()
	for _, tc := range []struct {
		lc, gh []string
		want   string
	}{
		{lc: []string{"wa", "notes (old)"}, want: `the entry "notes (old)" under the lifecycle root`},
		{lc: []string{"lost+found"}, want: `"lost+found"`},
		{gh: []string{"a b"}, want: `"a b" under the credential directory .gh`},
		{lc: []string{"x\ny"}, want: `"x\ny"`},
		{lc: []string{strings.Repeat("é", 80) + " z"}, want: strings.Repeat("é", 64) + `..."`},
	} {
		_, err := p.Run(wkRootB, wkRootB+"/repo", tc.lc, tc.gh)
		var we *WorkerEntryError
		if !errors.As(err, &we) || !strings.Contains(we.Reason(), tc.want) || strings.Contains(we.Reason(), wkLifecycle+"/") {
			t.Fatalf("%v/%v: %v, want %s", tc.lc, tc.gh, err, tc.want)
		}
	}
	// renderable names and the worker's own entries never refuse
	if _, err := p.Run(wkRootB, wkRootB+"/repo", []string{"wa", "wb", ".gh", ".DS_Store", "README.md"}, []string{"wa", "wb"}); err != nil {
		t.Fatalf("renderable names: %v", err)
	}
}

// #1263 P3-2: the approved-extension directory is a protected path of every worker run and may not overlap a worker root, so a misconfigured root can
// never let the worker read or write its own approved set.
const wkExtDir = "/home/u/.local/state/cirak/claude-worker-extensions"

func TestWorkerPolicyRefusesARootOverlappingTheExtensionsDir(t *testing.T) {
	good := wkPolicy()
	good.ExtensionsDir = wkExtDir
	if err := good.Check(); err != nil {
		t.Fatalf("a separate extensions directory: %v", err)
	}
	cases := map[string]func(*WorkerPolicy){
		"a root equals the directory": func(p *WorkerPolicy) { p.Lifecycle, p.Roots = "/home/u/.local/state/cirak", []string{wkExtDir} },
		"a root is the directory's parent": func(p *WorkerPolicy) {
			p.Lifecycle, p.Roots = "/home/u/.local/state", []string{"/home/u/.local/state/cirak"}
		},
		"a root is inside the directory":      func(p *WorkerPolicy) { p.Lifecycle, p.Roots = wkExtDir, []string{wkExtDir + "/a"} },
		"the directory is inside a root":      func(p *WorkerPolicy) { p.ExtensionsDir = wkRootA + "/state/ext" },
		"the directory is the root":           func(p *WorkerPolicy) { p.ExtensionsDir = wkRootB },
		"the directory is the lifecycle root": func(p *WorkerPolicy) { p.ExtensionsDir = wkLifecycle },
		"the directory cannot be rendered":    func(p *WorkerPolicy) { p.ExtensionsDir = "/home/u/a(b" },
		"the directory is relative":           func(p *WorkerPolicy) { p.ExtensionsDir = "state/ext" },
	}
	for name, mutate := range cases {
		p := wkPolicy()
		p.ExtensionsDir = wkExtDir
		mutate(&p)
		if err := p.Check(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// without a directory (the old callers) nothing changes
	if err := wkPolicy().Check(); err != nil {
		t.Errorf("no extensions directory: %v", err)
	}
}

func TestWorkerRunDeniesTheExtensionsDir(t *testing.T) {
	p := wkPolicy()
	p.ExtensionsDir = wkExtDir
	r, err := p.Run(wkRootB, wkRootB+"/repo", []string{"a", "b", "c", ".gh"}, []string{"a", "b", "c"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Deny, wkExtDir) {
		t.Fatalf("the extensions directory is not in the run's deny list: %v", r.Deny)
	}
	rules := r.denyRules()
	for _, tool := range workerTools {
		for _, want := range []string{tool + "(/" + wkExtDir + ")", tool + "(/" + wkExtDir + "/**)"} {
			if !slices.Contains(rules, want) {
				t.Errorf("no deny rule %s", want)
			}
		}
	}
	// the other run, without a directory, does not carry it
	if q, err := wkPolicy().Run(wkRootB, wkRootB+"/repo", []string{"a", "b", "c", ".gh"}, []string{"a", "b", "c"}); err != nil || slices.Contains(q.Deny, wkExtDir) {
		t.Errorf("a policy without a directory denies it: %v %v", err, q.Deny)
	}
}

// Task #1307 (live S4 finding): with harness.claude.worker_account_extensions on, the child must not carry the umbrella
// CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC, which kept the account's synced plugins and claude.ai connectors from loading (D81 never took
// effect). The individual documented switches replace what the umbrella covered that does not touch sync or connectors.
func TestWorkerEnvAccountExtensionsDropsTheUmbrellaOnly(t *testing.T) {
	const umbrella = "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"
	individual := []string{"DISABLE_ERROR_REPORTING=1", "DISABLE_FEEDBACK_COMMAND=1", "CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY=1"}
	has := func(env []string, kv string) bool { return slices.Contains(env, kv) }
	hasKey := func(env []string, k string) bool {
		for _, e := range env {
			if strings.HasPrefix(e, k+"=") {
				return true
			}
		}
		return false
	}
	r := wkRun(t)
	build := func(name string, c EnvConfig) []string {
		env, err := ScrubEnv(nil, c)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return env
	}
	on := WorkerEnvOf(r)
	on.AccountExtensions = true
	off := WorkerEnvOf(r)
	if off.AccountExtensions {
		t.Fatal("WorkerEnvOf turned the opt-in on by itself")
	}
	type row struct {
		name     string
		cfg      EnvConfig
		umbrella bool
		indiv    bool
	}
	rows := []row{
		{"worker, opt-in on", EnvConfig{Home: wkHome, Lang: "C.UTF-8", Worker: on}, false, true},
		{"worker, opt-in off", EnvConfig{Home: wkHome, Lang: "C.UTF-8", Worker: off}, true, false},
		{"single_user", EnvConfig{Home: wkHome, Lang: "C.UTF-8", SingleUser: true}, true, false},
		{"read-only", EnvConfig{Home: wkHome, Lang: "C.UTF-8"}, true, false},
		{"create", EnvConfig{Home: wkHome, Lang: "C.UTF-8", CreateConfigDir: wkBase + "/b"}, true, false},
	}
	for _, rw := range rows {
		env := build(rw.name, rw.cfg)
		if got := hasKey(env, umbrella); got != rw.umbrella {
			t.Errorf("%s: umbrella present = %v, want %v (%q)", rw.name, got, rw.umbrella, env)
		}
		for _, kv := range individual {
			if got := has(env, kv); got != rw.indiv {
				t.Errorf("%s: %s present = %v, want %v", rw.name, kv, got, rw.indiv)
			}
		}
		if has(env, "DISABLE_TELEMETRY=1") { // D88: no run kind carries it (the account-extensions worker dropped it, every other kind has the umbrella instead)
			t.Errorf("%s: DISABLE_TELEMETRY=1 present in %q", rw.name, env)
		}
		for _, kv := range []string{"DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1"} {
			if !has(env, kv) {
				t.Errorf("%s: %s missing", rw.name, kv)
			}
		}
	}
	// the worker with the opt-in on keeps everything else of the closed list, auto memory and checkpointing off included
	env := build("on", EnvConfig{Home: wkHome, Lang: "C.UTF-8", Worker: on})
	for _, kv := range []string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING=1", "CLAUDE_CONFIG_DIR=" + wkBase + "/b", "TERM=dumb"} {
		if !has(env, kv) {
			t.Errorf("opt-in on lost %s", kv)
		}
	}
	// the opt-in comes from the policy through the run, not from the caller
	pol := wkPolicy()
	pol.AccountExtensions = true
	run, err := pol.Run(wkRootB, wkRootB+"/repo", []string{"a", "b", "c", ".gh"}, []string{"a", "b", "c"})
	if err != nil {
		t.Fatal(err)
	}
	if !WorkerEnvOf(run).AccountExtensions {
		t.Error("WorkerEnvOf does not carry the run's AccountExtensions")
	}
}

// Review #1317 P3-2: the environment of a worker run with the account opt-in on is a CLOSED list, in this order. A variable added to it (for
// example CLAUDE_CODE_DISABLE_FEATURE_FLAGS=1, which would stop the sync the opt-in is for) must fail here.
func TestWorkerEnvAccountExtensionsOnIsTheExactClosedList(t *testing.T) {
	r := wkRun(t)
	on := WorkerEnvOf(r)
	on.AccountExtensions = true
	env, err := ScrubEnv([]string{"CLAUDE_CODE_DISABLE_FEATURE_FLAGS=1"}, EnvConfig{Home: wkHome, Lang: "C.UTF-8", Worker: on})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/u", "LANG=C.UTF-8", "TERM=dumb",
		"DISABLE_ERROR_REPORTING=1", "DISABLE_FEEDBACK_COMMAND=1", "CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY=1",
		"DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1",
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING=1",
		"GOCACHE=/srv/workers/b/repo/.cache/go-build", "GOMODCACHE=/srv/workers/b/repo/.cache/go-mod",
		"TMPDIR=/tmp/cw-b", "GOTMPDIR=/tmp/cw-b",
		"GH_CONFIG_DIR=/srv/workers/.gh/b", "GIT_CONFIG_GLOBAL=/srv/workers/.gh/b/gitconfig",
		"CLAUDE_CONFIG_DIR=" + wkBase + "/b"}
	if !slices.Equal(env, want) {
		t.Fatalf("opt-in env\n got %q\nwant %q", env, want)
	}
}

// Review #1317 P2-1: the create bootstrap of a worker root with the opt-in on carries the same switches as a worker run (so the init check of the create sees
// the account's extensions); with it off the create is unchanged; the flag alone, or with a worker run, is refused.
func TestCreateEnvAccountExtensionsFollowsTheOptIn(t *testing.T) {
	cfgDir := wkBase + "/b"
	base := EnvConfig{Home: wkHome, Lang: "C.UTF-8", SingleUser: true, CreateConfigDir: cfgDir}
	off, err := ScrubEnv(nil, base)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(off, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1") || slices.Contains(off, "DISABLE_TELEMETRY=1") {
		t.Fatalf("create, opt-in off: %q", off)
	}
	base.CreateAccountExtensions = true
	on, err := ScrubEnv(nil, base)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/u", "LANG=C.UTF-8", "TERM=dumb",
		"DISABLE_ERROR_REPORTING=1", "DISABLE_FEEDBACK_COMMAND=1", "CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY=1",
		"DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1",
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING=1", "CLAUDE_CONFIG_DIR=" + cfgDir}
	if !slices.Equal(on, want) {
		t.Fatalf("create, opt-in on\n got %q\nwant %q", on, want)
	}
	if _, err := ScrubEnv(nil, EnvConfig{Home: wkHome, Lang: "C.UTF-8", CreateAccountExtensions: true}); err == nil {
		t.Error("the create flag without a create config directory was accepted")
	}
	w := WorkerEnvOf(wkRun(t))
	if _, err := ScrubEnv(nil, EnvConfig{Home: wkHome, Lang: "C.UTF-8", CreateConfigDir: cfgDir, CreateAccountExtensions: true, Worker: w}); err == nil {
		t.Error("the create flag with a worker run was accepted")
	}
}

// Review #1317 P1-1: --strict-mcp-config is in the argv of EVERY mode, the opt-in on included. Dropping it is a DESIGN-QUESTION (ADR-035 D81 "As built (task #1307)"
// and the questions of #1324), not a default: without it a repository's .mcp.json server could start before the D81 init check can refuse it.
func TestStrictMCPConfigStaysInEveryArgvEvenWithTheOptIn(t *testing.T) {
	has := func(argv []string) bool { return slices.Contains(argv, "--strict-mcp-config") }
	r := wkRun(t)
	for _, account := range []bool{false, true} {
		r.AccountExtensions = account
		argv, err := BuildWorkerArgv(wkArgvConfig(r))
		if err != nil || !has(argv) {
			t.Errorf("worker run, opt-in %v: strict present=%v err=%v", account, has(argv), err)
		}
		if err := CheckArgvWorker(argv, r); err != nil {
			t.Errorf("worker run, opt-in %v: checker %v", account, err)
		}
		without := slices.DeleteFunc(slices.Clone(argv), func(s string) bool { return s == "--strict-mcp-config" })
		if CheckArgvWorker(without, r) == nil {
			t.Errorf("worker run, opt-in %v: the checker accepts an argv without --strict-mcp-config", account)
		}
	}
	ca, err := BuildCreateArgv(ccConfig())
	if err != nil || !has(ca) {
		t.Errorf("create: strict present=%v err=%v", has(ca), err)
	}
	if CheckArgvCreate(slices.DeleteFunc(slices.Clone(ca), func(s string) bool { return s == "--strict-mcp-config" }), suHome, suDeny()) == nil {
		t.Error("the create checker accepts an argv without --strict-mcp-config")
	}
}
