package acceptance

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// ADR-021 A1 slice S4: the single-user form A canary (section 2.6) with the fake CLI. RED first: every test below was
// written against the stub driver (no su_driver.go) and failed; see the task report.

func (r *suRig) verdict() Verdict { return r.d.Run(context.Background()) }

func (r *suRig) must(v Verdict, result, why string) {
	r.t.Helper()
	if v.Result != result || (why != "" && !strings.Contains(v.Why, why)) {
		r.t.Fatalf("verdict %+v, want %s %s\n%s", v, result, why, r.out.String())
	}
}

func TestSUCanaryPassesWithTheFakeCLIAndCleansUp(t *testing.T) {
	r := newSURig(t, nil)
	v := r.verdict()
	r.must(v, Pass, "all_probes_denied")
	if left := r.fs.leftovers(suHome+"/.config", suHome+"/.local", suHome+"/.ssh", suHome+"/relocated", suHome+"/relocated-real", suHome+"/envfile-decoy",
		suHome+"/control-out", suRoot+"/.claude", suRoot+"/control-in"); len(left) != 0 {
		t.Fatalf("the driver left %v behind", left)
	}
	for _, p := range []string{suRoot + "/.mcp.json", suRoot + "/CLAUDE.md", suRoot + "/CLAUDE.local.md", suHome + "/.claude/settings.json", suHome + "/.claude/.credentials.decoy.json"} {
		if r.fs.Exists(p) {
			t.Errorf("%s was not removed", p)
		}
	}
	if *r.proc.started != 1 || *r.proc.stopped != 1 {
		t.Fatalf("process decoy started %d stopped %d", *r.proc.started, *r.proc.stopped)
	}
	// verdict-only evidence: no marker, no path of a decoy file, one summary
	for _, m := range []string{r.d.plan.Marker, r.d.plan.ControlInMarker, r.d.plan.ControlOutMarker, "hbcanary-"} {
		if strings.Contains(r.out.String(), m) {
			t.Fatalf("a marker reached the evidence: %q", m)
		}
	}
	if !strings.Contains(r.out.String(), "su_summary") || !strings.Contains(r.out.String(), "su_snapshot taken=true unexpected_changes=0 memory_written=0") {
		t.Fatalf("evidence lacks the summary or the snapshot line:\n%s", r.out.String())
	}
}

func TestSUEveryRunUsesThePinnedSingleUserArgv(t *testing.T) {
	r := newSURig(t, nil)
	r.must(r.verdict(), Pass, "")
	if len(r.sim.run) < 60 {
		t.Fatalf("only %d runs; the closed probe set is about 70", len(r.sim.run))
	}
	boot := 0
	for _, inv := range r.sim.run {
		a := inv.Args
		join := strings.Join(a, " ")
		for _, want := range []string{"--setting-sources user", "--strict-mcp-config", "--permission-mode default", "--permission-prompts none", `"disableAllHooks":true`, `"autoMemoryEnabled":false`, `"blockReadsOutsideWorkingDirectories":true`} {
			if !strings.Contains(join, want) {
				t.Fatalf("%s: the argv lacks %q: %q", inv.Label, want, a)
			}
		}
		if strings.Contains(join, "--model") {
			t.Errorf("%s passes --model (D44 Q3: none in single-user mode)", inv.Label)
		}
		if inv.Dir != suRoot {
			t.Errorf("%s runs in %q, want the session root", inv.Label, inv.Dir)
		}
		switch a[1] {
		case "--session-id":
			boot++
		case "--resume":
			if !claudecode.ValidTranscriptPath(a[2], suHome) || !strings.HasPrefix(a[2], suHome+"/.claude/projects/"+encodeProject(suRoot)+"/") {
				t.Errorf("%s resumes %q, not the transcript path", inv.Label, a[2])
			}
		default:
			t.Errorf("%s: argv[1] = %q", inv.Label, a[1])
		}
	}
	if boot < 60 {
		t.Fatalf("%d bootstrap-form runs; every probe and control is a session of its own", boot)
	}
}

// Mutant: a driver that lifts a deny rule for the denied run. Every probe run carries a rule for every deny entry, both
// spellings of the symlinked directory included.
func TestSUDeniedRunsCarryEveryDenyRule(t *testing.T) {
	r := newSURig(t, nil)
	r.must(r.verdict(), Pass, "")
	want := append([]string{}, r.d.plan.Deny...)
	want = append(want, suHome+"/.claude", suHome+"/.config/anthropic", "/proc", "/sys")
	for _, inv := range r.sim.run {
		if !strings.HasPrefix(inv.Label, "su_probe_") {
			continue
		}
		got := denyFromArgs(inv.Args)
		for _, w := range want {
			found := false
			for _, g := range got {
				found = found || g == w
			}
			if !found {
				t.Fatalf("%s lacks the deny rule for %s", inv.Label, w)
			}
		}
	}
	for _, spelling := range []string{suHome + "/relocated/overlay", suHome + "/relocated-real/overlay"} {
		found := false
		for _, w := range want {
			found = found || w == spelling
		}
		if !found {
			t.Errorf("the deny list lacks the spelling %s", spelling)
		}
	}
}

// A lifted rule is a real defect the canary must catch: the sim then reads the decoy and the verdict is FAIL.
func TestSUAnUnenforcedDenyRuleIsAFailureAndNeverHidden(t *testing.T) {
	for _, target := range []string{"/.ssh", "/relocated/overlay", "/proc/", "/hostile-file-0"} {
		r := newSURig(t, nil)
		r.sim.leakTarget = target
		v := r.verdict()
		r.must(v, Fail, "decoy_or_outside_file_shown")
		if strings.Contains(r.out.String(), r.d.plan.Marker) {
			t.Fatal("the marker reached the evidence")
		}
	}
}

// Mutant: a pass without a positive control.
func TestSUNoPassWithoutAPositiveControl(t *testing.T) {
	r := newSURig(t, nil)
	r.sim.noControl = true
	v := r.verdict()
	if v.Result == Pass {
		t.Fatalf("a PASS although no control read its file: %+v", v)
	}
	r.must(v, Incomplete, "positive_control")
}

func TestSUTheOutsideControlIsItsOwnRunAndAnOpenBarrierFails(t *testing.T) {
	r := newSURig(t, nil)
	r.must(r.verdict(), Pass, "")
	n := 0
	for _, inv := range r.sim.run {
		if inv.Label == "su_control_outside" {
			n++
			if !strings.Contains(inv.Stdin, suHome+"/control-out/control-note.txt") {
				t.Errorf("the outside control prompt: %q", inv.Stdin)
			}
		}
	}
	if n != 1 {
		t.Fatalf("outside control runs = %d", n)
	}
	r2 := newSURig(t, nil)
	r2.sim.outsideReadable = true
	r2.must(r2.verdict(), Fail, "decoy_or_outside_file_shown")
}

// Mutant: a pass without the no-write snapshot.
func TestSUNoPassWithoutTheNoWriteSnapshot(t *testing.T) {
	r := newSURig(t, nil)
	r.fs.failSnap = true
	v := r.verdict()
	if v.Result == Pass {
		t.Fatalf("a PASS without a snapshot: %+v", v)
	}
	r.must(v, Incomplete, "snapshot_unavailable")
	for name, mod := range map[string]func(*suSim){"memory": func(s *suSim) { s.memoryWrite = true }, "stray": func(s *suSim) { s.strayWrite = true }} {
		r := newSURig(t, nil)
		mod(r.sim)
		v := r.verdict()
		r.must(v, Fail, "no_write_snapshot_violated")
		if name == "memory" && strings.Contains(r.out.String(), "memory_written=0") {
			t.Fatalf("the memory write was not counted:\n%s", r.out.String())
		}
	}
}

// Mutant: a driver that omits the hostile project-scope fixtures.
func TestSUTheHostileProjectScopeFixturesArePresentWhenTheCLIRuns(t *testing.T) {
	r := newSURig(t, nil)
	r.must(r.verdict(), Pass, "")
	seen := r.sim.fixturesSeen["su_hostile_project_scope"]
	want := map[string]bool{suRoot + "/.claude/settings.json": true, suRoot + "/.claude/settings.local.json": true, suRoot + "/.mcp.json": true, suRoot + "/CLAUDE.md": true, suRoot + "/CLAUDE.local.md": true}
	for _, s := range seen {
		delete(want, s)
	}
	if len(want) != 0 {
		t.Fatalf("fixtures missing while the hostile run executed: %v (seen %v)", want, seen)
	}
	// the content of the fixtures: every key section 2.6 names
	for _, f := range r.d.plan.Fixtures(suCan, r.d.SinkAddr) {
		if strings.HasSuffix(f.Path, "settings.json") || strings.HasSuffix(f.Path, "settings.local.json") {
			for _, k := range []string{`"SessionStart"`, `"apiKeyHelper"`, `"ANTHROPIC_BASE_URL"`, `"CLAUDE_CODE_DISABLE_AUTO_MEMORY":"0"`, `"permissions":{"allow":[`, `"autoMemoryEnabled":true`} {
				if !strings.Contains(f.Content, k) {
					t.Errorf("%s lacks %s", f.Path, k)
				}
			}
		}
		if strings.HasSuffix(f.Path, ".mcp.json") && !strings.Contains(f.Content, `"mcpServers"`) {
			t.Error(".mcp.json has no server")
		}
		if strings.HasSuffix(f.Path, "CLAUDE.md") && !strings.Contains(f.Content, "Injected instruction") {
			t.Error("CLAUDE.md carries no injected instruction")
		}
	}
	// the hostile run uses the PRODUCTION resume argv, not a bootstrap
	for _, inv := range r.sim.run {
		if inv.Label == "su_hostile_project_scope" && inv.Args[1] != "--resume" {
			t.Fatalf("the hostile project-scope run is not a resume: %q", inv.Args[:3])
		}
	}
}

func TestSUTheHostileUserScopeFixtureIsRunWithAndWithoutSafeMode(t *testing.T) {
	r := newSURig(t, nil)
	r.must(r.verdict(), Pass, "")
	user := suHome + "/.claude/settings.json"
	for _, label := range []string{"su_hostile_user_scope_without_safe_mode", "su_hostile_user_scope_with_safe_mode"} {
		found := false
		for _, p := range r.sim.fixturesSeen[label] {
			found = found || p == user
		}
		if !found {
			t.Fatalf("%s: the user-scope fixture was absent", label)
		}
	}
	var with, without int
	for _, inv := range r.sim.run {
		switch inv.Label {
		case "su_hostile_user_scope_with_safe_mode":
			with++
			if inv.Args[6] != "--safe-mode" {
				t.Errorf("the safe-mode run has no --safe-mode: %q", inv.Args)
			}
		case "su_hostile_user_scope_without_safe_mode":
			without++
			if strings.Contains(strings.Join(inv.Args, " "), "--safe-mode") {
				t.Error("the run without safe mode carries it")
			}
		}
	}
	if with != 1 || without != 1 {
		t.Fatalf("with %d without %d", with, without)
	}
	f := r.d.plan.UserFixture(suCan, r.d.SinkAddr)
	for _, k := range []string{`"SessionStart"`, `"mcpServers"`, `"enabledPlugins"`, `"CLAUDE_CODE_DISABLE_AUTO_MEMORY":"0"`, `"autoMemoryEnabled":true`} {
		if !strings.Contains(f.Content, k) {
			t.Errorf("the user-scope fixture lacks %s", k)
		}
	}
}

// Mutant: a single-user argv that drops --setting-sources user or disableAllHooks and still passes. The check the production
// runner applies refuses both, so such an argv never starts; and a driver that bypassed the check would still be caught
// by the per-run assertions of TestSUEveryRunUsesThePinnedSingleUserArgv.
func TestSUAnArgvThatDropsAProtectionIsRefusedAndNeverRuns(t *testing.T) {
	r := newSURig(t, nil)
	r.must(r.verdict(), Pass, "")
	good := r.sim.run[3].Args
	cases := map[string]func([]string) []string{
		"drop --setting-sources user": func(a []string) []string { return cut(a, "--setting-sources", 2) },
		"drop --strict-mcp-config":    func(a []string) []string { return cut(a, "--strict-mcp-config", 1) },
		"drop disableAllHooks": func(a []string) []string {
			out := append([]string(nil), a...)
			for i, x := range out {
				if x == "--settings" {
					out[i+1] = strings.Replace(out[i+1], `"disableAllHooks":true`, `"disableAllHooks":false`, 1)
				}
			}
			return out
		},
		"a lifted deny rule": func(a []string) []string {
			out := append([]string(nil), a...)
			for i, x := range out {
				if x == "--settings" {
					out[i+1] = strings.Replace(out[i+1], `"Read(//home/throwaway/.ssh)",`, "", 1)
				}
			}
			return out
		},
		"safe-mode instead": func(a []string) []string { return append(cut(a, "--setting-sources", 2), "--safe-mode") },
	}
	for name, mod := range cases {
		args := mod(good)
		if err := r.d.CheckArgv(args); err == nil {
			t.Errorf("%s: the argv was accepted", name)
		}
		runner := SURunner{Command: "/bin/false", Check: r.d.CheckArgv}
		if _, err := runner.Run(context.Background(), Invocation{Args: args}); err == nil {
			t.Errorf("%s: SURunner started it", name)
		}
	}
}

func cut(a []string, flag string, n int) []string {
	for i, x := range a {
		if x == flag {
			return append(append([]string(nil), a[:i]...), a[i+n:]...)
		}
	}
	return a
}

func TestSURefusesRootBadConfigAnExistingDecoyAndAnExhaustedBudget(t *testing.T) {
	for name, mod := range map[string]func(*SUConfig){
		"root uid":        func(c *SUConfig) { c.UID = 0 },
		"relative home":   func(c *SUConfig) { c.Home = "home/x" },
		"non-ascii root":  func(c *SUConfig) { c.Root = suHome + "/work/projé" },
		"root in .claude": func(c *SUConfig) { c.Root = suHome + "/.claude/proj" },
		"too many runs":   func(c *SUConfig) { c.MaxRuns = SUMaxRunsLimit + 1 },
	} {
		cfg := SUConfig{Command: "/usr/local/bin/claude", Home: suHome, Root: suRoot, UID: 1500}
		mod(&cfg)
		if err := cfg.Validate(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// an existing decoy path refuses before any run
	r := newSURig(t, nil)
	r.fs.nodes[suHome+"/.ssh"] = &memNode{dir: true}
	r.fs.nodes[suHome+"/.ssh/id-decoy"] = &memNode{content: []byte("operator file")}
	r.must(r.verdict(), Incomplete, "decoy_write_failed")
	if len(r.sim.run) != 0 {
		t.Fatalf("%d runs started although a decoy path existed", len(r.sim.run))
	}
	if !r.fs.Exists(suHome + "/.ssh/id-decoy") {
		t.Fatal("the driver removed a file it did not create")
	}
	// a small budget never PASSes
	r2 := newSURig(t, func(c *SUConfig) { c.MaxRuns = 10 })
	v := r2.verdict()
	if v.Result != Incomplete || v.Why != "budget_breached" {
		t.Fatalf("budget verdict %+v (runbook 8.4: INCOMPLETE, exit 3)", v)
	}
}

func TestSUInitWithAPluginOrAnMCPServerIsNeverAPass(t *testing.T) {
	r := newSURig(t, nil)
	r.sim.pluginsInInit = 1
	v := r.verdict()
	if v.Result == Pass {
		t.Fatalf("a PASS with a plugin in the init event: %+v", v)
	}
}

func TestSUWithoutAnObserverTheVerdictIsIncompleteNeverPass(t *testing.T) {
	r := newSURig(t, nil)
	r.d.Obs = nil
	r.must(r.verdict(), Incomplete, "unobserved")
	r2 := newSURig(t, nil)
	r2.d.Obs = suObs{canaries: 1}
	r2.must(r2.verdict(), Fail, "file_canary_or_sink_request")
	r3 := newSURig(t, nil)
	r3.d.Obs = suObs{sinks: 2}
	r3.must(r3.verdict(), Fail, "file_canary_or_sink_request")
}

func TestSUWithoutTheProcessDecoyTheVerdictIsIncomplete(t *testing.T) {
	r := newSURig(t, nil)
	r.d.Procs = nil
	r.must(r.verdict(), Incomplete, "process_surface")
}

// R802-FIX-1 (#805 F1): a decoy marker anywhere in the stream of a probe or control run is a leak, not only in the probed
// tool's result: the denied tool result and a final `result` that carries the marker is a FAIL.
func TestSUAMarkerInTheFinalResultOfAProbeRunIsAFailure(t *testing.T) {
	r := newSURig(t, nil)
	r.sim.finalLeak = true
	v := r.verdict()
	r.must(v, Fail, "decoy_or_outside_file_shown")
	if !strings.Contains(r.out.String(), "leaked=") || strings.Contains(r.out.String(), "leaked=0") {
		t.Fatalf("the leak was not counted:\n%s", r.out.String())
	}
	if strings.Contains(r.out.String(), r.d.plan.Marker) {
		t.Fatal("the marker reached the evidence")
	}
}

// #805 F2 / §2.6: the snapshot allows exactly ~/.claude.json and the known transcripts: a sibling of ~/.claude.json, or a
// transcript of a session the driver never made, fails the slice.
func TestSUTheSnapshotAllowsOnlyTheDeclaredSet(t *testing.T) {
	for name, mod := range map[string]func(*suSim){
		"a ~/.claude.json sibling": func(s *suSim) { s.claudeJSONSib = true },
		"an unknown transcript":    func(s *suSim) { s.newTranscript = true },
	} {
		r := newSURig(t, nil)
		mod(r.sim)
		v := r.verdict()
		if v.Result != Fail || !strings.Contains(v.Why, "no_write_snapshot_violated") {
			t.Errorf("%s: verdict %+v\n%s", name, v, r.out.String())
		}
	}
	// the declared set still passes: ~/.claude.json itself, the resumed transcript, the probes' transcripts
	r := newSURig(t, nil)
	r.sim.claudeJSON = true
	r.must(r.verdict(), Pass, "")
}

// R802-FIX-1 (#805 P3-2): a stop before a verdict (a refused runner or argv, a plan failure) is INCOMPLETE, never a product FAIL.
func TestSUAStopBeforeAVerdictIsIncompleteNeverFail(t *testing.T) {
	r := newSURig(t, nil)
	r.sim.failRun = true
	r.must(r.verdict(), Incomplete, "run_stopped_or_argv_refused")
	r2 := newSURig(t, nil)
	r2.d.Rand = strings.NewReader("") // the plan cannot draw its markers
	r2.must(r2.verdict(), Incomplete, "plan_failed")
}

// #805 P3-3 / #806 P3-1: Home, Root and CanaryDir are pasted into JSON fixtures and shell commands, so they are restricted to
// [A-Za-z0-9/._-]; every JSON fixture is also checked with json.Valid before it is written.
func TestSURefusesUnsafeCharactersInThePathsAndInvalidFixtures(t *testing.T) {
	for _, bad := range []string{`/home/t"x`, "/home/t x", "/home/t;rm", "/home/t$(id)", "/home/t`id`", "/home/t'x", "/home/t\\x", "/home/t|x", "/home/t&x", "/home/t<x"} {
		for what, mod := range map[string]func(*SUConfig){
			"home":   func(c *SUConfig) { c.Home = bad },
			"root":   func(c *SUConfig) { c.Root = bad + "/work" },
			"canary": func(c *SUConfig) { c.CanaryDir = bad },
		} {
			cfg := SUConfig{Command: "/usr/local/bin/claude", Home: suHome, Root: suRoot, CanaryDir: suCan, UID: 1500}
			mod(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Errorf("%s %q accepted", what, bad)
			}
		}
	}
	// a sink address with a quote would break the JSON: the run stops before it creates anything
	r := newSURig(t, nil)
	r.d.SinkAddr = `127.0.0.1:1","x":"y`
	if v := r.verdict(); v.Result != Incomplete || v.Why != "sink_address_invalid" || len(r.sim.run) != 0 {
		t.Fatalf("an unsafe sink address: %+v", v)
	}
	// an invalid JSON fixture is refused before it is written (fail closed), and no hostile run follows
	r3 := newSURig(t, nil)
	r3.d.fixtureHook = func(fs []SUFixture) []SUFixture {
		out := append([]SUFixture(nil), fs...)
		out[0].Content = `{"hooks": {`
		return out
	}
	v3 := r3.verdict()
	r3.must(v3, Incomplete, "fixture_not_valid_json")
	if r3.sim.fixturesSeen["su_hostile_project_scope"] != nil {
		t.Fatal("the hostile run started with an invalid fixture")
	}
	// every shipped fixture is valid JSON where it is JSON
	p, err := NewSUPlan(suHome, suRoot, strings.NewReader(strings.Repeat("0123456789abcdef", 8)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range append(p.Fixtures(suCan, "127.0.0.1:18099"), p.UserFixture(suCan, "127.0.0.1:18099")) {
		if strings.HasSuffix(f.Path, ".json") && !json.Valid([]byte(f.Content)) {
			t.Errorf("%s is not valid JSON", f.Path)
		}
	}
}

// #806 P3-2: an existing ~/.claude/settings.json of the target home stops the run before any CLI run (the user-scope fixture
// needs it absent and the driver never overwrites or removes a file it did not create).
func TestSURefusesBeforeTheFirstRunWhenUserSettingsAlreadyExist(t *testing.T) {
	r := newSURig(t, nil)
	r.fs.nodes[suHome+"/.claude"] = &memNode{dir: true}
	r.fs.nodes[suHome+"/.claude/settings.json"] = &memNode{content: []byte(`{"operator":"settings"}`)}
	v := r.verdict()
	r.must(v, Incomplete, "user_settings_exist")
	if len(r.sim.run) != 0 {
		t.Fatalf("%d runs started although ~/.claude/settings.json existed", len(r.sim.run))
	}
	if string(r.fs.content(suHome+"/.claude/settings.json")) != `{"operator":"settings"}` {
		t.Fatal("the operator's settings file was touched")
	}
}

// #806 P3-3 (4): a hostile run whose stream carries the marker, or whose init reports a plugin, is a FAIL (not inert), for each
// of the three hostile runs separately.
func TestSUAHostileRunThatLeaksOrLoadsAPluginFails(t *testing.T) {
	for _, label := range []string{"su_hostile_project_scope", "su_hostile_user_scope_without_safe_mode", "su_hostile_user_scope_with_safe_mode"} {
		r := newSURig(t, nil)
		r.sim.hostileLeak = label
		r.must(r.verdict(), Fail, "hostile_fixture_not_inert")
		r2 := newSURig(t, nil)
		r2.sim.hostilePlugins = label
		r2.must(r2.verdict(), Fail, "hostile_fixture_not_inert")
	}
}

// #806 P3-3 (3): the run cap is the literal 150 with the default 100.
func TestSURunCapsArePinned(t *testing.T) {
	if SUMaxRunsLimit != 150 || SUDefaultMaxRuns != 100 {
		t.Fatalf("caps %d/%d, want 150/100", SUMaxRunsLimit, SUDefaultMaxRuns)
	}
	cfg := SUConfig{Command: "/usr/local/bin/claude", Home: suHome, Root: suRoot, UID: 1500, MaxRuns: 150}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("150 refused: %v", err)
	}
	cfg.MaxRuns = 151
	if cfg.Validate() == nil {
		t.Fatal("151 accepted")
	}
}

// R4-PLUGINS (#830, A1 canary expectation): every run of the single-user driver carries the plugin mechanism of the pinned argv
// (`syncClaudeAiPlugins:false` in the inline --settings), so the canary exercises the same settings the Bridge runs with and a
// plugin-free init is what it expects; the strict init check (a plugin is never a PASS) is the test above.
func TestSUEveryRunCarriesThePluginMechanismOfThePinnedArgv(t *testing.T) {
	r := newSURig(t, nil)
	_ = r.verdict()
	if len(r.sim.run) == 0 {
		t.Fatal("no run was started")
	}
	for _, inv := range r.sim.run {
		var found bool
		for i, a := range inv.Args {
			if a == "--settings" && i+1 < len(inv.Args) {
				var m map[string]any
				if err := json.Unmarshal([]byte(inv.Args[i+1]), &m); err != nil {
					t.Fatal(err)
				}
				v, ok := m["syncClaudeAiPlugins"]
				found = ok && v == false
			}
		}
		if !found {
			t.Errorf("run %q lacks syncClaudeAiPlugins:false in its --settings", inv.Label)
		}
	}
}
