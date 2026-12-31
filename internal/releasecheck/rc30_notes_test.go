package releasecheck

import (
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// NOTES-30 (task #2937): the rc.30 part of docs/RELEASE_NOTES.md is written for a person, in the shape of rc.29's, and every setting it names exists.

func rc30Part(t *testing.T) string {
	t.Helper()
	src := read(t, releaseNotes)
	i, j := strings.Index(src, "\n## v0.1.0-rc.30"), strings.Index(src, "\n## v0.1.0-rc.29")
	if i < 0 || j < i {
		t.Fatal("the rc.30 part must come before rc.29")
	}
	return src[i:j]
}

func TestTheRc30PartHasTheFiveHeadingsInOrderAndSaysTheWayUpFirst(t *testing.T) {
	part := rc30Part(t)
	last := -1
	for _, h := range []string{"### Before you upgrade", "### What you will see", "### What is off in this release", "### Going back to rc.29", "### Known limits"} {
		i := strings.Index(part, h)
		if i < 0 || i < last {
			t.Fatalf("the rc.30 part lacks %q, or has it out of order", h)
		}
		last = i
	}
	up := part[strings.Index(part, "### Before you upgrade"):strings.Index(part, "### What you will see")]
	for _, w := range []string{"From rc.29, `cirak upgrade --channel rc` asks the new program first", "staying on", "nothing was stopped or replaced", "Nothing is switched on by the upgrade",
		"`settings.dir` (`CIRAK_SETTINGS_DIR`)", "`console.settings_socket` (`CIRAK_CONSOLE_SETTINGS_SOCKET`)", "`console.locked_keys` (`CIRAK_CONSOLE_LOCKED_KEYS`)", "Unset: nothing can be written", "Unset: there is no such socket",
		"`limits.claude_worker_max_turns` (300)", "`limits.claude_worker_run_max` (3h)", "`limits.claude_worker_max_budget_usd` (none)", "ExecStartPre=-... config overlay-guard", "at most 60 seconds"} {
		if !strings.Contains(up, w) {
			t.Errorf("the way up does not say %q", w)
		}
	}
}

func TestTheRc30PartSaysEachThingAPersonWillFind(t *testing.T) {
	part := rc30Part(t)
	for _, w := range []string{
		"**Settings changed from the console.**", "`set_where_started`", "`locked_by_operator`", "`second_yes_needed`", "Every change takes a restart", "`cirak config overlay-guard`", "puts the previous settings file back", "There is no button in the console that changes a setting yet",
		"**A project can be removed.**", "`repo.bundle`", "`worktree.diff`", "`untracked.tar`", "`manifest.json`", "\"nothing was removed\"", "bigger than 2 GiB", "a project whose workspaces are gone already can be removed",
		"**A project's own publishing key.**", "never falls back to the common key", "`key_exposed`", "within 366 days",
		"**The console in Turkish.**", "\"Türkçe\"", "else from your browser's language, else English",
		"**The workspaces page by project.**", "\"Working\", \"Ready\" or \"Asleep\"",
		"**Archived agents.**", "\"Download its work\"", "\"Delete this archive\"",
		"**A run starts only when the memory is there.**", "\"Nothing was started\"", "1 GB: one, 2 GB: two, 4 GB and more: four",
		"**Longer runs for agents that work.**", "300 turns, 3 hours",
		"**A finished run survives a restart, and a run's cost is its own.**", "The Bridge restarted while this run worked",
		"**A working agent can publish.**", "**What stops publishing is said early.**",
		"**A workspace nobody cloned into can be removed", "`work-files.tar`",
		"**The settings with a menu at the side.**", "From 1000 pixels wide",
		"**The login page**", "**Several users**", "**A file for an agent**", "**Kubernetes workspaces**", "**your own machines**",
		"`nested_repository`",
	} {
		if !strings.Contains(part, w) {
			t.Errorf("the rc.30 part does not say %q", w)
		}
	}
	if strings.Contains(rc29Part(t), "nobody cloned into") {
		t.Error("the paragraph of the workspace nobody cloned into was added to rc.29 after it was cut: it belongs to rc.30")
	}
}

func TestTheRc30PartHoldsNoInnerName(t *testing.T) {
	part := rc30Part(t)
	for _, re := range []string{`ADR-\d+`, `\bD\d{2,3}\b`, `(?i)task #\d+`, `#\d{3,5}`, `internal/`, `\.go:\d+`, `UNVERIFIED`, `\bHP\d\b`, `\bS\d[ab]?\b`, `\b(MRG|MSG|NODE|FIT|DF|K8S|DOCKER|CLONE-KEY|SETTINGS|LANG|PROJECT|MEMORY|RUN|FREEZE)-[A-Z0-9]`} {
		if m := regexp.MustCompile(re).FindString(part); m != "" {
			t.Errorf("the rc.30 part holds an inner name: %q", m)
		}
	}
}

func TestTheRc30PartNamesOnlySettingsThatExistAndTheFreeOnesItNamesAreFree(t *testing.T) {
	part := rc30Part(t)
	paths := map[string]bool{}
	for _, k := range config.Keys {
		paths[k.Path] = true
	}
	n := 0
	for _, m := range regexp.MustCompile("`((?:acl|projects|lifecycle|overlay|writer|token|machines|workspace|console|server|auth|harness|publish|node|settings|limits|liveness|dashboard|doctor)\\.[a-z_.]+)`").FindAllStringSubmatch(part, -1) {
		n++
		if !paths[m[1]] {
			t.Errorf("the rc.30 part names a setting that does not exist: %s", m[1])
		}
	}
	if n < 15 {
		t.Errorf("the rc.30 part names %d settings", n)
	}
	// every setting the part says the console may change is of the free class, and each one that widens is one the code knows widens
	for _, k := range []string{"harness.claude.model", "harness.claude.lang", "console.github_client_id", "console.agent_workspaces", "token.expires", "dashboard.redact_extra", "liveness.no_progress_s", "liveness.tool_long_s",
		"liveness.monitor_max_s", "doctor.acknowledge", "server.read_only", "harness.claude.deny_paths", "harness.claude.worker_mcp_deny", "workspace.start_min_free_gib", "limits.claude_worker_min_free"} {
		if c, ok := config.ClassOf(k); !ok || c.Class != config.ClassFree {
			t.Errorf("%s is not a free setting", k)
		}
	}
	for _, k := range []string{"server.read_only", "workspace.start_min_free_gib", "limits.claude_worker_min_free", "harness.claude.deny_paths", "harness.claude.worker_mcp_deny"} {
		found := false
		for _, f := range config.FreeKeysWithADirection {
			found = found || f == k
		}
		if !found {
			t.Errorf("%s widens in one direction and the code does not say so", k)
		}
	}
	for _, k := range []string{"settings.dir", "console.settings_socket", "console.locked_keys"} {
		if c, ok := config.ClassOf(k); !ok || c.Class == config.ClassFree {
			t.Errorf("%s is the operator's only, and is not", k)
		}
	}
	for _, w := range []string{config.ChangePinned, config.ChangeLocked, config.ChangeSecondYes} {
		if !strings.Contains(part, "`"+w+"`") {
			t.Errorf("the notes do not name the refusal %s", w)
		}
	}
}
