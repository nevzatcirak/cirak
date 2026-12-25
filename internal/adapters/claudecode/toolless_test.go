package claudecode

import (
	"strings"
	"testing"
)

// SANDBOX-CREATE (task #1841): IsToolless is the closed rule for "this run has no tool that can execute or write", decided from the canonical argv of the create bootstrap and nothing
// else. It is the only run the container start does not probe for the tool sandbox; everything it does not know is probed.

func toolless(t *testing.T, mod func([]string) []string) bool {
	t.Helper()
	argv, err := BuildCreateArgv(ccConfig())
	if err != nil {
		t.Fatal(err)
	}
	if mod != nil {
		argv = mod(argv)
	}
	return IsToolless(argv)
}

func replaceAt(i int, v string) func([]string) []string {
	return func(a []string) []string { a[i] = v; return a }
}

func TestTheCanonicalCreateArgvIsToolless(t *testing.T) {
	if !toolless(t, nil) {
		t.Fatal("the canonical create argv is not toolless")
	}
	c := ccConfig()
	c.Model = "claude-sonnet-5-5"
	withModel, err := BuildCreateArgv(c)
	if err != nil || !IsToolless(withModel) {
		t.Fatalf("with a model: %v", err)
	}
	// the container's create (the paths the container sees)
	ctr, err := BuildCreateArgv(CreateArgvConfig{UUID: cUUID, Root: "/work/sub", Home: ContainerHome})
	if err != nil || !IsToolless(ctr) {
		t.Fatalf("the container's create: %v", err)
	}
}

// Nothing but the canonical create shape passes: every other argv of this package, and every near miss of the create shape, is probed.
func TestNothingButTheCanonicalCreateShapeIsToolless(t *testing.T) {
	canon, err := BuildCreateArgv(ccConfig())
	if err != nil {
		t.Fatal(err)
	}
	idx := func(w string) int {
		for i, a := range canon {
			if a == w {
				return i
			}
		}
		t.Fatalf("no %q in %q", w, canon)
		return -1
	}
	// the worker argv (it has tools and a sandbox) and the single-user argv are not it
	if IsToolless(wkBuild(t, wkRun(t))) {
		t.Fatal("the WORKER argv passed as toolless")
	}
	su, err := BuildArgv(ArgvConfig{UUID: suUUID, MaxTurns: 1, Root: suRoot, SingleUser: &SingleUser{}})
	if err == nil && IsToolless(su) {
		t.Fatal("the single-user argv passed as toolless")
	}
	cases := map[string]func([]string) []string{
		"nil":                   func([]string) []string { return nil },
		"empty":                 func([]string) []string { return []string{} },
		"a tool list":           replaceAt(idx("--tools")+1, "Bash"),
		"the default tool list": replaceAt(idx("--tools")+1, "default"),
		"a space for no tools":  replaceAt(idx("--tools")+1, " "),
		"acceptEdits":           replaceAt(idx("--permission-mode")+1, "acceptEdits"),
		"default mode":          replaceAt(idx("--permission-mode")+1, "default"),
		"bypass":                replaceAt(idx("--permission-mode")+1, "bypassPermissions"),
		"prompts asked":         replaceAt(idx("--permission-prompts")+1, "stdio"),
		"two turns":             replaceAt(idx("--max-turns")+1, "2"),
		"mcp not disallowed":    replaceAt(idx("--disallowedTools")+1, "none"),
		"project settings":      replaceAt(idx("--setting-sources")+1, "user,project"),
		"another uuid":          replaceAt(idx("--session-id")+1, "not-a-uuid"),
		"an extra flag":         func(a []string) []string { return append(a, "--dangerously-skip-permissions") },
		"an allowed tool":       func(a []string) []string { return append(a, "--allowedTools", "Bash") },
		"an added directory":    func(a []string) []string { return append(a, "--add-dir", "/") },
		"a positional":          func(a []string) []string { return append(a, "rm -rf /") },
		"a prompt flag":         func(a []string) []string { return append(a, "--append-system-prompt", "x") },
		"a second tools flag":   func(a []string) []string { return append(a, "--tools", "Bash") },
		"a second settings":     func(a []string) []string { return append(a, "--settings", "{}") },
		"the tools flag dropped": func(a []string) []string {
			i := idx("--tools")
			return append(append([]string{}, a[:i]...), a[i+2:]...)
		},
		"strict mcp dropped": func(a []string) []string {
			i := idx("--strict-mcp-config")
			return append(append([]string{}, a[:i]...), a[i+1:]...)
		},
		"the order changed": func(a []string) []string {
			i := idx("--tools")
			a[i], a[i+2] = a[i+2], a[i]
			a[i+1], a[i+3] = a[i+3], a[i+1]
			return a
		},
		"resume instead of the id":    replaceAt(idx("--session-id"), "--resume"),
		"no output format":            replaceAt(idx("--output-format")+1, "text"),
		"print dropped":               replaceAt(0, "--verbose"),
		"a model that is not a model": func(a []string) []string { return append(a[:6:6], append([]string{"--model", "x y"}, a[6:]...)...) },
	}
	for name, mod := range cases {
		canonCopy := append([]string(nil), canon...)
		if IsToolless(mod(canonCopy)) {
			t.Errorf("%s: passed as toolless", name)
		}
	}
	// the settings document: anything that is not the pinned single-user document shape is refused (a hook, a sandbox key, an allow rule, an api key helper, a second value)
	settings := canon[idx("--settings")+1]
	for name, doc := range map[string]string{
		"a hook":             strings.Replace(settings, `{"disableAllHooks":true`, `{"hooks":{"PreToolUse":[]},"disableAllHooks":true`, 1),
		"hooks not disabled": strings.Replace(settings, `"disableAllHooks":true`, `"disableAllHooks":false`, 1),
		"a sandbox key":      strings.Replace(settings, `{"disableAllHooks":true`, `{"sandbox":{"enabled":false},"disableAllHooks":true`, 1),
		"an allow rule":      strings.Replace(settings, `"permissions":{`, `"permissions":{"allow":["Bash(*)"],`, 1),
		"an api key helper":  strings.Replace(settings, `{"disableAllHooks":true`, `{"apiKeyHelper":"x","disableAllHooks":true`, 1),
		"a second document":  settings + `{}`,
		"an environment key": strings.Replace(settings, `"env":{`, `"env":{"LD_PRELOAD":"/x",`, 1),
		"not json":           "disableAllHooks",
		"empty":              "",
		"reads not blocked":  strings.Replace(settings, `"blockReadsOutsideWorkingDirectories":true`, `"blockReadsOutsideWorkingDirectories":false`, 1),
	} {
		if doc == settings && name != "empty" && name != "not json" {
			t.Fatalf("%s: the replacement did not apply to %s", name, settings)
		}
		if toolless(t, replaceAt(idx("--settings")+1, doc)) {
			t.Errorf("%s: the settings document passed", name)
		}
	}
}
