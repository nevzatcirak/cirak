package claudecode

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// ADR-021 A1 slice S2: the single-user argv, the inline settings, the pinned resume path, the child environment
// and the command checks.

const (
	suHome = "/home/u"
	suUUID = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	suPath = "/home/u/.claude/projects/-srv-work-proj/" + suUUID + ".jsonl"
	suRoot = "/srv/work/proj"
)

func suConfig() ArgvConfig {
	return ArgvConfig{UUID: suUUID, MaxTurns: 20, Root: suRoot, Tools: []string{"Read", "Glob", "Grep"},
		SingleUser: &SingleUser{Home: suHome, Transcript: suPath, Deny: []string{
			"/home/u/.config/cirak", "/home/u/.local/share/opencode", "/data/ocdata", "/run/user/1000", "/home/u/.config/opencode/auth.json"}}}
}

func suDeny() []string { return suConfig().SingleUser.Deny }

func suBuild(t *testing.T, mod func(*ArgvConfig)) []string {
	t.Helper()
	c := suConfig()
	if mod != nil {
		mod(&c)
	}
	argv, err := BuildArgv(c)
	if err != nil {
		t.Fatalf("BuildArgv: %v", err)
	}
	return argv
}

func suSettings(t *testing.T, argv []string) (doc map[string]any, raw string) {
	t.Helper()
	for i, a := range argv {
		if a == "--settings" {
			raw = argv[i+1]
		}
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("settings: %v\n%s", err, raw)
	}
	return doc, raw
}

func TestSingleUserArgvShapeIsPinned(t *testing.T) {
	argv := suBuild(t, nil)
	_, settings := suSettings(t, argv)
	want := []string{"-p", "--resume", suPath, "--output-format", "stream-json", "--verbose",
		"--permission-mode", "default", "--permission-prompts", "none", "--setting-sources", "user", "--strict-mcp-config",
		"--settings", settings, "--tools", "Read,Glob,Grep", "--disallowedTools", "mcp__*", "--max-turns", "20"}
	if !reflect.DeepEqual(argv, want) {
		t.Fatalf("argv:\n%q\nwant:\n%q", argv, want)
	}
	for _, banned := range []string{"--model", "--safe-mode", "--bare", "--dangerously-skip-permissions", suUUID} {
		for _, a := range argv {
			if a == banned {
				t.Errorf("argv contains %q", banned)
			}
		}
	}
	if err := CheckArgvSingleUser(argv, suHome, suDeny()); err != nil {
		t.Fatalf("the built argv must pass its own check: %v", err)
	}
	// D44 Q3: no --model unless the operator set one; budget and model are optional additions
	with := suBuild(t, func(c *ArgvConfig) { c.Model, c.MaxBudgetUSD = "sonnet", "1.50" })
	if err := CheckArgvSingleUser(with, suHome, suDeny()); err != nil {
		t.Fatalf("model and budget: %v", err)
	}
	if !hasArg(with, "--model") || !hasArg(with, "--max-budget-usd") {
		t.Fatalf("%q", with)
	}
	// the two shapes never accept each other
	if err := CheckArgv(argv); err == nil {
		t.Error("the two-user check accepted the single-user argv")
	}
	two, err := BuildArgv(ArgvConfig{UUID: suUUID, Model: "claude-sonnet-5-5", MaxTurns: 20, Root: suRoot, Tools: []string{"Read", "Glob", "Grep"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckArgvSingleUser(two, suHome, suDeny()); err == nil {
		t.Error("the single-user check accepted the two-user argv")
	}
}

func hasArg(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestSingleUserSettingsDocument(t *testing.T) {
	doc, _ := suSettings(t, suBuild(t, nil))
	for k, want := range map[string]any{"disableAllHooks": true, "autoMemoryEnabled": false, "fileCheckpointingEnabled": false, "disableClaudeAiConnectors": true, "syncClaudeAiPlugins": false} {
		if doc[k] != want {
			t.Errorf("%s = %v, want %v", k, doc[k], want)
		}
	}
	env, _ := doc["env"].(map[string]any)
	if len(env) != 2 || env["CLAUDE_CODE_DISABLE_AUTO_MEMORY"] != "1" || env["CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING"] != "1" {
		t.Errorf("the two disable variables must be in the inline env too (#708 P3-1): %v", env)
	}
	perms, _ := doc["permissions"].(map[string]any)
	if perms["blockReadsOutsideWorkingDirectories"] != true {
		t.Errorf("blockReadsOutsideWorkingDirectories: %v", perms)
	}
	var excludes []string
	for _, v := range doc["claudeMdExcludes"].([]any) {
		excludes = append(excludes, v.(string))
	}
	sort.Strings(excludes)
	if len(excludes) != 4 || !strings.HasPrefix(excludes[0], suRoot+"/") {
		t.Errorf("claudeMdExcludes = %v", excludes)
	}
	rules := map[string]bool{}
	for _, v := range perms["deny"].([]any) {
		rules[v.(string)] = true
	}
	// the core set is rendered even when the caller's list omits it; every supplied path too, for the four path tools
	// and the inert Bash belt (ADR-021 A1 section 2.5 item 2), as the path itself and as its subtree
	for _, p := range []string{"/home/u/.claude", "/home/u/.config/anthropic", "/proc", "/sys",
		"/home/u/.config/cirak", "/home/u/.local/share/opencode", "/data/ocdata", "/run/user/1000", "/home/u/.config/opencode/auth.json"} {
		for _, tool := range []string{"Read", "Glob", "Grep", "Edit", "Bash"} {
			for _, suffix := range []string{"", "/**"} {
				rule := tool + "(/" + p + suffix + ")"
				if !rules[rule] {
					t.Errorf("missing deny rule %s", rule)
				}
			}
		}
	}
	for r := range rules {
		if strings.Contains(r, "~") {
			t.Errorf("unexpected rule %s", r)
		}
	}
}

func TestSingleUserArgvRefusals(t *testing.T) {
	cases := map[string]func(*ArgvConfig){
		"transcript outside the home":    func(c *ArgvConfig) { c.SingleUser.Transcript = "/other/.claude/projects/n/" + suUUID + ".jsonl" },
		"transcript not under projects":  func(c *ArgvConfig) { c.SingleUser.Transcript = "/home/u/.claude/" + suUUID + ".jsonl" },
		"transcript with an extra level": func(c *ArgvConfig) { c.SingleUser.Transcript = "/home/u/.claude/projects/a/b/" + suUUID + ".jsonl" },
		"transcript for another uuid": func(c *ArgvConfig) {
			c.SingleUser.Transcript = "/home/u/.claude/projects/n/0a1b2c3d-4e5f-4a6b-8c7d-000000000000.jsonl"
		},
		"transcript not .jsonl":          func(c *ArgvConfig) { c.SingleUser.Transcript = "/home/u/.claude/projects/n/" + suUUID + ".json" },
		"transcript with dotdot":         func(c *ArgvConfig) { c.SingleUser.Transcript = "/home/u/.claude/projects/../" + suUUID + ".jsonl" },
		"transcript project dir is dots": func(c *ArgvConfig) { c.SingleUser.Transcript = "/home/u/.claude/projects/../x/" + suUUID + ".jsonl" },
		"relative transcript":            func(c *ArgvConfig) { c.SingleUser.Transcript = "projects/n/" + suUUID + ".jsonl" },
		"transcript with a space":        func(c *ArgvConfig) { c.SingleUser.Transcript = "/home/u/.claude/projects/a b/" + suUUID + ".jsonl" },
		"relative home":                  func(c *ArgvConfig) { c.SingleUser.Home = "home/u" },
		"deny glob":                      func(c *ArgvConfig) { c.SingleUser.Deny = append(c.SingleUser.Deny, "/x/*") },
		"deny relative":                  func(c *ArgvConfig) { c.SingleUser.Deny = append(c.SingleUser.Deny, "x/y") },
		"deny with a quote":              func(c *ArgvConfig) { c.SingleUser.Deny = append(c.SingleUser.Deny, `/x/"y`) },
		"deny with a paren":              func(c *ArgvConfig) { c.SingleUser.Deny = append(c.SingleUser.Deny, "/x/y)z") },
		"deny with a comma":              func(c *ArgvConfig) { c.SingleUser.Deny = append(c.SingleUser.Deny, "/x/y,z") },
		"deny root":                      func(c *ArgvConfig) { c.SingleUser.Deny = append(c.SingleUser.Deny, "/") },
		"too many deny entries":          func(c *ArgvConfig) { c.SingleUser.Deny = manyPaths(300) },
		"bad uuid":                       func(c *ArgvConfig) { c.UUID = "nope" },
		"turns out of range":             func(c *ArgvConfig) { c.MaxTurns = 0 },
		"bad model":                      func(c *ArgvConfig) { c.Model = "bad model" },
		"widened tool profile":           func(c *ArgvConfig) { c.Tools = []string{"Read", "Bash"} },
		"bad root":                       func(c *ArgvConfig) { c.Root = "relative" },
	}
	for name, mod := range cases {
		t.Run(name, func(t *testing.T) {
			c := suConfig()
			mod(&c)
			if _, err := BuildArgv(c); err == nil {
				t.Fatal("BuildArgv accepted it")
			}
		})
	}
}

func manyPaths(n int) []string {
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, "/srv/d"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+strings.Repeat("y", i/26))
	}
	return out
}

func TestCheckArgvSingleUserRefusesEveryDeviation(t *testing.T) {
	good := suBuild(t, nil)
	if err := CheckArgvSingleUser(good, suHome, suDeny()); err != nil {
		t.Fatal(err)
	}
	clone := func() []string { return append([]string(nil), good...) }
	// every position replaced
	for i := range good {
		a := clone()
		a[i] = a[i] + "X"
		if err := CheckArgvSingleUser(a, suHome, suDeny()); err == nil {
			t.Errorf("accepted a changed argv[%d] %q", i, good[i])
		}
	}
	// every element dropped, and an extra argument, a positional (a prompt) and a reordering
	for i := range good {
		a := append(clone()[:i], clone()[i+1:]...)
		if err := CheckArgvSingleUser(a, suHome, suDeny()); err == nil {
			t.Errorf("accepted argv without element %d %q", i, good[i])
		}
	}
	for name, a := range map[string][]string{
		"extra flag":       append(clone(), "--dangerously-skip-permissions"),
		"a prompt":         append(clone(), "do the thing"),
		"safe-mode":        append(clone(), "--safe-mode"),
		"uuid resume":      append(append([]string{}, good[:2]...), append([]string{suUUID}, good[3:]...)...),
		"other transcript": func() []string { a := clone(); a[2] = "/home/u/.ssh/id_rsa"; return a }(),
	} {
		if err := CheckArgvSingleUser(a, suHome, suDeny()); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// another home
	if err := CheckArgvSingleUser(good, "/home/other", suDeny()); err == nil {
		t.Error("the resume path must be pinned to the caller's home")
	}
}

func TestCheckArgvSingleUserSettingsAreCanonicalAndComplete(t *testing.T) {
	good := suBuild(t, nil)
	_, raw := suSettings(t, good)
	idx := -1
	for i, a := range good {
		if a == "--settings" {
			idx = i + 1
		}
	}
	with := func(mut func(map[string]any)) []string {
		var m map[string]any
		_ = json.Unmarshal([]byte(raw), &m)
		mut(m)
		b, _ := json.Marshal(m)
		a := append([]string(nil), good...)
		a[idx] = string(b)
		return a
	}
	perms := func(m map[string]any) map[string]any { return m["permissions"].(map[string]any) }
	cases := map[string]func(map[string]any){
		"hooks on":              func(m map[string]any) { m["disableAllHooks"] = false },
		"auto memory on":        func(m map[string]any) { m["autoMemoryEnabled"] = true },
		"checkpointing on":      func(m map[string]any) { m["fileCheckpointingEnabled"] = true },
		"connectors on":         func(m map[string]any) { m["disableClaudeAiConnectors"] = false },
		"plugin sync on":        func(m map[string]any) { m["syncClaudeAiPlugins"] = true },
		"plugin sync key gone":  func(m map[string]any) { delete(m, "syncClaudeAiPlugins") },
		"env missing":           func(m map[string]any) { delete(m, "env") },
		"env value 0":           func(m map[string]any) { m["env"].(map[string]any)["CLAUDE_CODE_DISABLE_AUTO_MEMORY"] = "0" },
		"env extra variable":    func(m map[string]any) { m["env"].(map[string]any)["ANTHROPIC_API_KEY"] = "x" },
		"reads outside allowed": func(m map[string]any) { perms(m)["blockReadsOutsideWorkingDirectories"] = false },
		"allow rule added":      func(m map[string]any) { perms(m)["allow"] = []any{"Bash(*)"} },
		"unknown key":           func(m map[string]any) { m["hooks"] = map[string]any{"PreToolUse": []any{}} },
		"claudeMd excludes cut": func(m map[string]any) { m["claudeMdExcludes"] = m["claudeMdExcludes"].([]any)[:3] },
	}
	for name, mut := range cases {
		if err := CheckArgvSingleUser(with(mut), suHome, suDeny()); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// dropping any single deny rule is refused (the document is the canonical rendering of its own entries)
	rules := perms(func() map[string]any { var m map[string]any; _ = json.Unmarshal([]byte(raw), &m); return m }())["deny"].([]any)
	for i := range rules {
		drop := i
		a := with(func(m map[string]any) {
			d := perms(m)["deny"].([]any)
			perms(m)["deny"] = append(append([]any{}, d[:drop]...), d[drop+1:]...)
		})
		if err := CheckArgvSingleUser(a, suHome, suDeny()); err == nil {
			t.Errorf("accepted the document without deny rule %d %v", i, rules[i])
		}
	}
}

func TestValidTranscriptPath(t *testing.T) {
	for _, ok := range []string{suPath, "/home/u/.claude/projects/-a.b_c-d/" + suUUID + ".jsonl"} {
		if !ValidTranscriptPath(ok, suHome) {
			t.Errorf("%q must be valid", ok)
		}
	}
	for _, bad := range []string{"", "/home/u/.claude/projects//" + suUUID + ".jsonl", "/home/u/.claude/projects/n/" + suUUID, "/home/u/.claude/projects/n/" + strings.ToUpper(suUUID) + ".jsonl",
		"/home/u/.claude/projects/" + strings.Repeat("a", 201) + "/" + suUUID + ".jsonl", "/home/u/.claude/projects/.\u0000/" + suUUID + ".jsonl"} {
		if ValidTranscriptPath(bad, suHome) {
			t.Errorf("%q must be refused", bad)
		}
	}
}

func TestScrubEnvSingleUserAddsExactlyTheTwoDisableVariables(t *testing.T) {
	base := EnvConfig{Home: suHome, Lang: "C.UTF-8"}
	two, err := ScrubEnv([]string{"ANTHROPIC_API_KEY=poison", "CIRAK_TOKEN=poison", "OPENCODE_SERVER_PASSWORD=poison"}, base)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range two {
		if strings.HasPrefix(e, "CLAUDE_CODE_DISABLE_AUTO_MEMORY") || strings.HasPrefix(e, "CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING") {
			t.Errorf("the two-user environment carries %s", e)
		}
	}
	base.SingleUser = true
	one, err := ScrubEnv([]string{"ANTHROPIC_API_KEY=poison", "CIRAK_TOKEN=poison", "OPENCODE_SERVER_PASSWORD=poison"}, base)
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]string(nil), two...), "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING=1")
	sort.Strings(want)
	got := append([]string(nil), one...)
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("env = %q, want %q", got, want)
	}
	for _, e := range one {
		for _, p := range []string{"ANTHROPIC_", "CIRAK_", "OPENCODE_", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH"} {
			if strings.HasPrefix(e, p) {
				t.Errorf("forbidden variable %s", e)
			}
		}
	}
	if !hasArg(one, "HOME="+suHome) {
		t.Errorf("HOME must be the caller's real home: %q", one)
	}
}

func TestValidateSingleUserCommand(t *testing.T) {
	const cmd = "/home/u/.local/bin/claude"
	const uid = 1000
	mk := func(mod func(fakeFS)) fakeFS {
		f := fakeFS{
			"/":                  rootDir(0o755),
			"/home":              rootDir(0o755),
			"/home/u":            FileInfo{Mode: fs.ModeDir | 0o755, UID: uid, Nlink: 2},
			"/home/u/.local":     FileInfo{Mode: fs.ModeDir | 0o755, UID: uid, Nlink: 2},
			"/home/u/.local/bin": FileInfo{Mode: fs.ModeDir | 0o755, UID: uid, Nlink: 2},
			cmd:                  FileInfo{Mode: 0o755, UID: uid, Nlink: 1},
		}
		if mod != nil {
			mod(f)
		}
		return f
	}
	if err := ValidateSingleUserCommand(mk(nil), cmd, uid); err != nil {
		t.Fatalf("a trusted command was refused: %v", err)
	}
	if err := ValidateSingleUserCommand(mk(func(f fakeFS) { f[cmd] = FileInfo{Mode: 0o755, UID: 0, Nlink: 1} }), cmd, uid); err != nil {
		t.Fatalf("a root-owned command is accepted: %v", err)
	}
	refuse := map[string]func(fakeFS){
		"group writable":     func(f fakeFS) { f[cmd] = FileInfo{Mode: 0o775, UID: uid, Nlink: 1} },
		"other writable":     func(f fakeFS) { f[cmd] = FileInfo{Mode: 0o757, UID: uid, Nlink: 1} },
		"foreign owner":      func(f fakeFS) { f[cmd] = FileInfo{Mode: 0o755, UID: 4242, Nlink: 1} },
		"symlink":            func(f fakeFS) { f[cmd] = FileInfo{Mode: fs.ModeSymlink | 0o777, UID: uid, Nlink: 1} },
		"directory":          func(f fakeFS) { f[cmd] = FileInfo{Mode: fs.ModeDir | 0o755, UID: uid, Nlink: 2} },
		"not executable":     func(f fakeFS) { f[cmd] = FileInfo{Mode: 0o644, UID: uid, Nlink: 1} },
		"set-id":             func(f fakeFS) { f[cmd] = FileInfo{Mode: fs.ModeSetuid | 0o755, UID: uid, Nlink: 1} },
		"dir group writable": func(f fakeFS) { f["/home/u/.local/bin"] = FileInfo{Mode: fs.ModeDir | 0o775, UID: uid, Nlink: 2} },
		"dir foreign owner":  func(f fakeFS) { f["/home/u/.local/bin"] = FileInfo{Mode: fs.ModeDir | 0o755, UID: 4242, Nlink: 2} },
		"ancestor symlink":   func(f fakeFS) { f["/home/u/.local"] = FileInfo{Mode: fs.ModeSymlink | 0o777, UID: uid, Nlink: 1} },
		"missing":            func(f fakeFS) { delete(f, cmd) },
		// R755 P3-2 (B): every ancestor is held to the owner and mode rule, as ValidateWrapper does
		"ancestor foreign owner":  func(f fakeFS) { f["/home/u"] = FileInfo{Mode: fs.ModeDir | 0o755, UID: 4242, Nlink: 2} },
		"ancestor group writable": func(f fakeFS) { f["/home/u/.local"] = FileInfo{Mode: fs.ModeDir | 0o775, UID: uid, Nlink: 2} },
		"ancestor other writable": func(f fakeFS) { f["/home"] = FileInfo{Mode: fs.ModeDir | 0o757, UID: 0, Nlink: 2} },
		"root dir other writable": func(f fakeFS) { f["/"] = FileInfo{Mode: fs.ModeDir | 0o777, UID: 0, Nlink: 2} },
	}
	for name, mod := range refuse {
		if err := ValidateSingleUserCommand(mk(mod), cmd, uid); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	for _, p := range []string{"", "claude", "/home/u/../u/.local/bin/claude", "/home/u/with space/claude", "/"} {
		if err := ValidateSingleUserCommand(mk(nil), p, uid); err == nil {
			t.Errorf("path %q accepted", p)
		}
	}
}

func TestPathsOverlap(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"/a/b", "/a/b", true}, {"/a", "/a/b", true}, {"/a/b", "/a", true}, {"/", "/a/b", true},
		{"/a/b", "/a/bc", false}, {"/a/bc", "/a/b", false}, {"/a/b", "/c/d", false}, {"/a/b/", "/a/b/c", true}, {"/proc", "/proc/1/x", true},
	} {
		if got := PathsOverlap(c.a, c.b); got != c.want {
			t.Errorf("PathsOverlap(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// R755 P2-1: the exec-time check compares the settings document with the EXPECTED deny list (the configured one), not
// with the entries parsed out of the argv itself, so a list lost on the way to the argv is refused at spawn.
func TestCheckArgvSingleUserPinsTheExpectedDenyList(t *testing.T) {
	full := suBuild(t, nil)
	if err := CheckArgvSingleUser(full, suHome, suDeny()); err != nil {
		t.Fatal(err)
	}
	// the argv lost the configured list (only the core set rendered): refused against the configured list
	lost := suBuild(t, func(c *ArgvConfig) { c.SingleUser.Deny = nil })
	if err := CheckArgvSingleUser(lost, suHome, suDeny()); err == nil {
		t.Error("an argv that dropped the configured deny list was accepted")
	}
	// the argv lost one configured entry
	for i := range suDeny() {
		one := suBuild(t, func(c *ArgvConfig) {
			d := suDeny()
			c.SingleUser.Deny = append(d[:i:i], d[i+1:]...)
		})
		if err := CheckArgvSingleUser(one, suHome, suDeny()); err == nil {
			t.Errorf("an argv without deny entry %q was accepted", suDeny()[i])
		}
	}
	// an argv with an entry the configuration does not have is refused too (not a superset either)
	more := suBuild(t, func(c *ArgvConfig) { c.SingleUser.Deny = append(suDeny(), "/srv/extra") })
	if err := CheckArgvSingleUser(more, suHome, suDeny()); err == nil {
		t.Error("an argv with an extra deny entry was accepted")
	}
	// the core set alone is the expected list when the configuration has no extra entries
	if err := CheckArgvSingleUser(lost, suHome, nil); err != nil {
		t.Errorf("a core-only argv against an empty list: %v", err)
	}
	// an invalid expected list is an error, not a pass
	if err := CheckArgvSingleUser(full, suHome, []string{"relative"}); err == nil {
		t.Error("an invalid expected list was accepted")
	}
}

// R767 P3-1: each deny entry renders ten rules, so the inline --settings document (one argv element) must stay under
// the kernel's single-argument limit (MAX_ARG_STRLEN, 131072 bytes). A list that would exceed it is refused with a clear
// error where the list is validated (config check, start, preflight) and again when the argv is built.
func TestSingleUserSettingsDocumentIsBoundedBelowTheArgLimit(t *testing.T) {
	longPaths := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("/srv/long/%04d/", i) + strings.Repeat("p", 130-len(fmt.Sprintf("/srv/long/%04d/", i)))
		}
		return out
	}
	maxOK := 0
	for n := 1; n <= maxSingleDeny; n++ {
		if _, err := SingleUserDenyEntries(suHome, longPaths(n)); err != nil {
			break
		}
		maxOK = n
	}
	if maxOK < 1 || maxOK >= maxSingleDeny {
		t.Fatalf("the size bound never applied to 130-byte paths (largest accepted list = %d)", maxOK)
	}
	// the issue's example: 100 entries of 130-byte paths exceed the limit and are refused with a clear error
	if _, err := SingleUserDenyEntries(suHome, longPaths(100)); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("100 long entries: %v", err)
	}
	longRoot := "/" + strings.Repeat("r", 1023)
	// the largest accepted list builds an argv whose every element is below the kernel limit, even with the longest root
	c := suConfig()
	c.Root = longRoot
	c.SingleUser.Deny = longPaths(maxOK)
	argv, err := BuildArgv(c)
	if err != nil {
		t.Fatalf("the largest accepted list must build: %v", err)
	}
	for i, a := range argv {
		if len(a) >= 131072 {
			t.Fatalf("argv[%d] is %d bytes, over MAX_ARG_STRLEN", i, len(a))
		}
	}
	if err := CheckArgvSingleUser(argv, suHome, c.SingleUser.Deny); err != nil {
		t.Fatalf("the largest accepted list must pass its own check: %v", err)
	}
	// one entry more is refused at validation and at build time
	c.SingleUser.Deny = longPaths(maxOK + 1)
	if _, err := SingleUserDenyEntries(suHome, c.SingleUser.Deny); err == nil {
		t.Error("one entry over the bound was accepted by SingleUserDenyEntries")
	}
	if _, err := BuildArgv(c); err == nil {
		t.Error("one entry over the bound built an argv")
	}
	// the bound is on bytes, not on entries: many short paths stay valid up to the entry cap
	short := make([]string, 0, maxSingleDeny-4)
	for i := 0; i < maxSingleDeny-4; i++ {
		short = append(short, fmt.Sprintf("/srv/s%03d", i))
	}
	if _, err := SingleUserDenyEntries(suHome, short); err != nil {
		t.Errorf("a long list of short paths must stay valid: %v", err)
	}
}

// F1589-FIX-A (task #1604, review #1594 P3-3): DQ-10 of #1584 stays fail closed. A transcript under a Docker workspace's own claude directory is admitted for listing and history, but
// the argv of a prompt is refused: the resume value must lie under the caller's HOME/.claude, so no child can be started on a workspace session until the container run's own
// argv exists (WIRE-1e). When that lands, this test changes with it.
func TestAPromptToAWorkspaceSessionIsRefusedAtTheArgvAndStartsNoChild(t *testing.T) {
	for _, tr := range []string{
		"/var/lib/cirak/ws/ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/claude/projects/-var-lib-cirak-ws-ws-aaaaaaaaaaaaaaaaaaaaaaaaaa-work-proj/" + suUUID + ".jsonl",
		"/home/ws/.claude/projects/-work-proj/" + suUUID + ".jsonl", // the container's own path is no better until the spawn spec accepts it
	} {
		c := suConfig()
		c.SingleUser.Transcript = tr
		if argv, err := BuildArgv(c); err == nil || argv != nil {
			t.Errorf("%s: an argv was built: %v", tr, argv)
		}
	}
}
