package claudecode

import (
	"slices"
	"strings"
	"testing"
)

// ADR-035 slice S1 (D61): the create-only bootstrap argv, its allow-pattern, the names-only collision check and the init
// permission mode of the bootstrap.

func ccConfig() CreateArgvConfig {
	return CreateArgvConfig{UUID: suUUID, Root: suRoot, Home: suHome, Deny: suDeny()}
}

func TestCreateArgvShapeIsPinned(t *testing.T) {
	argv, err := BuildCreateArgv(ccConfig())
	if err != nil {
		t.Fatal(err)
	}
	settings, err := renderSingleSettings(suRoot, mustEntries(t))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-p", "--session-id", suUUID, "--output-format", "stream-json", "--verbose",
		"--permission-mode", "dontAsk", "--permission-prompts", "none", "--setting-sources", "user", "--strict-mcp-config",
		"--settings", settings, "--tools", "", "--disallowedTools", "mcp__*", "--max-turns", "1"}
	if !slices.Equal(argv, want) {
		t.Fatalf("argv\n got %q\nwant %q", argv, want)
	}
	if err := CheckArgvCreate(argv, suHome, suDeny()); err != nil {
		t.Fatalf("the built argv fails its own check: %v", err)
	}
	c := ccConfig()
	c.Model = "claude-sonnet-5-5"
	withModel, err := BuildCreateArgv(c)
	if err != nil || withModel[6] != "--model" || withModel[7] != "claude-sonnet-5-5" || CheckArgvCreate(withModel, suHome, suDeny()) != nil {
		t.Fatalf("with a model: %q %v", withModel, err)
	}
	for _, a := range argv {
		if strings.Contains(a, CirakBootstrapPrompt) || a == "--resume" || a == "--allowedTools" {
			t.Fatalf("argv carries %q", a)
		}
	}
}

func mustEntries(t *testing.T) []string {
	t.Helper()
	e, err := denyEntries(suHome, suDeny())
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestCheckArgvCreateRefusesEveryDeviation(t *testing.T) {
	good, err := BuildCreateArgv(ccConfig())
	if err != nil {
		t.Fatal(err)
	}
	idx := func(flag string) int { return slices.Index(good, flag) }
	mod := func(f func([]string) []string) []string { return f(slices.Clone(good)) }
	for name, argv := range map[string][]string{
		"tools not empty":    mod(func(a []string) []string { a[idx("--tools")+1] = "Read"; return a }),
		"max-turns 2":        mod(func(a []string) []string { a[idx("--max-turns")+1] = "2"; return a }),
		"permission default": mod(func(a []string) []string { a[idx("--permission-mode")+1] = "default"; return a }),
		"bypass":             mod(func(a []string) []string { a[idx("--permission-mode")+1] = "bypassPermissions"; return a }),
		"no strict mcp": mod(func(a []string) []string {
			return slices.Delete(a, idx("--strict-mcp-config"), idx("--strict-mcp-config")+1)
		}),
		"setting sources all":  mod(func(a []string) []string { a[idx("--setting-sources")+1] = "user,project,local"; return a }),
		"mcp allowed":          mod(func(a []string) []string { a[idx("--disallowedTools")+1] = "Bash"; return a }),
		"extra positional":     append(slices.Clone(good), "hello"),
		"extra budget":         append(slices.Clone(good), "--max-budget-usd", "1"),
		"resume instead of id": mod(func(a []string) []string { a[1] = "--resume"; return a }),
		"uuid upper case":      mod(func(a []string) []string { a[2] = strings.ToUpper(a[2]); return a }),
		"settings other deny": mod(func(a []string) []string {
			s, _ := renderSingleSettings(suRoot, nil)
			a[idx("--settings")+1] = s
			return a
		}),
		"settings tampered": mod(func(a []string) []string {
			a[idx("--settings")+1] = strings.Replace(a[idx("--settings")+1], "true", "false", 1)
			return a
		}),
		"bad model":             mod(func(a []string) []string { return slices.Insert(a, 6, "--model", "x;y") }),
		"model after the flags": mod(func(a []string) []string { return append(a, "--model", "claude-sonnet-5-5") }),
		"empty":                 {},
	} {
		if err := CheckArgvCreate(argv, suHome, suDeny()); err == nil {
			t.Errorf("%s: accepted %q", name, argv)
		}
	}
}

// No checker accepts another's argv: the create shape is not a resume, and a resume is not a create.
func TestArgvCheckersRefuseEachOthersShapes(t *testing.T) {
	create, err := BuildCreateArgv(ccConfig())
	if err != nil {
		t.Fatal(err)
	}
	single := suBuild(t, nil)
	two, err := BuildArgv(ArgvConfig{UUID: suUUID, Model: "claude-sonnet-5-5", MaxTurns: 20, Root: suRoot, Tools: []string{"Read", "Glob", "Grep"}})
	if err != nil {
		t.Fatal(err)
	}
	if CheckArgvSingleUser(create, suHome, suDeny()) == nil || CheckArgv(create) == nil {
		t.Error("a resume checker accepted the create argv")
	}
	if CheckArgvCreate(single, suHome, suDeny()) == nil || CheckArgvCreate(two, suHome, suDeny()) == nil {
		t.Error("the create checker accepted a resume argv")
	}
}

func TestBuildCreateArgvRefusals(t *testing.T) {
	for name, mod := range map[string]func(*CreateArgvConfig){
		"bad uuid":  func(c *CreateArgvConfig) { c.UUID = "x" },
		"bad model": func(c *CreateArgvConfig) { c.Model = "a b" },
		"bad root":  func(c *CreateArgvConfig) { c.Root = "relative" },
		"bad home":  func(c *CreateArgvConfig) { c.Home = "" },
	} {
		c := ccConfig()
		mod(&c)
		if _, err := BuildCreateArgv(c); err == nil {
			t.Errorf("%s: built", name)
		}
	}
}

func TestExistsFindsTheUUIDUnderAnyProjectNameWithoutOpeningIt(t *testing.T) {
	f := newFakeTree()
	f.dir("/home/u/.claude/projects/-elsewhere-x").dir("/home/u/.claude/projects/-srv-app")
	d := &Discovery{FS: f, Home: "/home/u", Roots: []string{"/srv/app"}}
	if hit, err := d.Exists(t.Context(), dUUID1); hit || err != nil {
		t.Fatalf("empty store: %v %v", hit, err)
	}
	// a project name outside every root still collides: the check is over ALL names
	f.file("/home/u/.claude/projects/-elsewhere-x/" + dUUID1 + ".jsonl")
	if hit, err := d.Exists(t.Context(), dUUID1); !hit || err != nil {
		t.Fatalf("collision outside the roots: %v %v", hit, err)
	}
	if f.sawJSONL() {
		t.Fatal("a transcript was opened")
	}
	// R998-FIX-1 (#1008, C P3): the collision under the LAST of several project names, so a check of the first name alone
	// does not find it
	l := newFakeTree()
	l.dir("/home/u/.claude/projects/-aa-first").dir("/home/u/.claude/projects/-mm-middle").dir("/home/u/.claude/projects/-zz-last")
	l.file("/home/u/.claude/projects/-zz-last/" + dUUID1 + ".jsonl")
	if hit, err := (&Discovery{FS: l, Home: "/home/u", Roots: []string{"/srv/app"}}).Exists(t.Context(), dUUID1); !hit || err != nil {
		t.Fatalf("collision under a non-first project name: %v %v", hit, err)
	}
	// no store at all: nothing was ever created
	if hit, err := (&Discovery{FS: newFakeTree(), Home: "/home/v"}).Exists(t.Context(), dUUID1); hit || err != nil {
		t.Fatalf("no store: %v %v", hit, err)
	}
	// a symlinked store fails closed, and so does a call over its budget
	g := newFakeTree()
	g.dir("/home/w").symlink("/home/w/.claude")
	if _, err := (&Discovery{FS: g, Home: "/home/w"}).Exists(t.Context(), dUUID1); err == nil {
		t.Fatal("a symlinked store")
	}
	if _, err := (&Discovery{FS: f, Home: "/home/u", Limits: DiscoveryLimits{Entries: 2}}).Exists(t.Context(), dUUID1); err == nil {
		t.Fatal("over the budget")
	}
	if _, err := d.Exists(t.Context(), "nope"); err == nil {
		t.Fatal("an invalid uuid")
	}
}

func TestBootstrapInitMustReportDontAsk(t *testing.T) {
	cfg := Config{RequestedUUID: suUUID, CanonicalRoot: suRoot, AllowedVersions: []string{"2.1.322"}, Tools: []string{}, PermissionMode: "dontAsk"}
	m := NewMachine(cfg)
	ok := &InitInfo{PermissionMode: "dontAsk", APIKeySource: "none", CWD: suRoot, SessionID: suUUID, Version: "2.1.322", MCPServersKnown: true, PluginsKnown: true, ToolsKnown: true}
	if v := m.checkInit(ok); len(v) != 0 {
		t.Fatalf("a compliant bootstrap init: %v", v)
	}
	bad := *ok
	bad.PermissionMode = "default"
	if v := m.checkInit(&bad); !slices.Contains(v, "permission_mode") {
		t.Fatalf("default accepted in a bootstrap: %v", v)
	}
	bad = *ok
	bad.Tools = []string{"Read"}
	if v := m.checkInit(&bad); !slices.Contains(v, "tools") {
		t.Fatalf("a tool accepted in a bootstrap: %v", v)
	}
	// a resume machine (no PermissionMode) keeps "default"
	r := NewMachine(Config{RequestedUUID: suUUID, CanonicalRoot: suRoot, AllowedVersions: []string{"2.1.322"}})
	if v := r.checkInit(ok); !slices.Contains(v, "permission_mode") {
		t.Fatalf("dontAsk accepted in a resume: %v", v)
	}
}
