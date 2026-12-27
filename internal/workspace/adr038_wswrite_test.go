package workspace

import (
	"os"
	"strings"
	"testing"
)

// WS-WRITE (task #1858, #1880): the record is ADR-038 A8 (D121 numbers it so; the token record of #1867 is A9). It pins the name, the title, that it says its refusals, its
// DESIGN-QUESTIONs and what a run leaves behind, and that the contract and the code point at A8, never at A9.

const wsWriteADR = "../../docs/adr/ADR-038-A8-claude-may-write-and-run-commands-in-a-workspace.md"

func TestTheWorkRightsRecordIsA8AndSaysWhatItMust(t *testing.T) {
	b, err := os.ReadFile(wsWriteADR)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.HasPrefix(s, "# ADR-038 Amendment A8: Claude may write and run commands in a workspace") {
		t.Errorf("title: %q", strings.SplitN(s, "\n", 2)[0])
	}
	for _, w := range []string{ReasonWorkOff, ReasonWorkProxy, ReasonWorkBody, "WS-WRITE-DQ-1", "WS-WRITE-DQ-2", "WS-WRITE-DQ-3", "WS-WRITE-DQ-4", "D121", "D119",
		"guard stays held", "UNKNOWN_OUTCOME", "**D153 (the maintainer, 27 December; LIVE-3-BUILD, task #2141)", "`claudecode.ContainerWorkMode`", "**Deny rules block in every mode, including `bypassPermissions`**", "`/proc/*/environ`",
		"**the CLI's last guard on a session whose boundary is the container is gone**", "What a hostile repository gains against today, honestly", "**`permission_denials` is empty**", "`checkWorkSettingsDoc`", "`testdata/golden`", "`errWorkOnHost`", "D122", "`left_processes`", "fresh \"none\"", "240 minutes", "`group=busy left=N`", "WS-WRITE-DQ-4 (answered by D122, built in #1902)", "EPIPE", "D126", "`names_session`", "NamesSession", "`--continue` and `-c`", "reads the process's own argv", "**cannot be read**", "a copied or renamed Claude binary", "trusted repositories and prompts only", "When the agent is not asked", "never signals what is left of the group", "back** to a container that carries the label", "ADR-038 A9 (#1867, TOKEN-HIDE)", "dontAsk", "No push right", "D123", "No `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB` in a workspace"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	if strings.Contains(s, "/run/secrets/opencode") {
		t.Error("the record still allows the opencode secret mount")
	}
	if _, err := os.Stat("../../docs/adr/ADR-038-A9-claude-may-write-and-run-commands-in-a-workspace.md"); err == nil {
		t.Error("the old A9 file of this record is back")
	}
	for _, f := range []string{"../../docs/CONTRACTS.md", "../adapters/claudecode/env.go", "docker/work.go", "docker/work_test.go"} {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), "ADR-038 A9, D119") || strings.Contains(string(src), "D119, ADR-038 A9") || strings.Contains(string(src), "(ADR-038 A9).") {
			t.Errorf("%s names this record as A9", f)
		}
	}
}

// FIX-1925-2 (review #1961 P2-1, P3-1): A8 6a says what the agent does with a copy the kernel makes non-dumpable and states the empty argv[0] limit.
func TestTheWorkRightsRecordSaysTheNonDumpableCopyAndTheEmptyArgvLimit(t *testing.T) {
	b, err := os.ReadFile(wsWriteADR)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"A copy the kernel makes non-dumpable", "the command line is read when `exe` is denied", "its unreadable cwd counts", "`Cmdline` drops empty elements", "EMPTY `argv[0]`", "a stated limit like the rewrite of argv"} {
		if !strings.Contains(string(b), w) {
			t.Errorf("A8 6a lacks %q", w)
		}
	}
}

// D133 (HOTFIX-GIT, #1951): the record says where the git configuration is, why, what it trusts and from which git version, and what is left unverified.
func TestTheWorkRightsRecordSaysHowGitWorksInWork(t *testing.T) {
	b, err := os.ReadFile(wsWriteADR)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"## 10. Git in /work (D133", "still says \"dubious ownership\" there until the workspace is made again", "`GIT_CONFIG_GLOBAL`", "bound **read-only**", "`/work/*`", "from **git 2.46**", "the image's git is 2.47", "no real person", "A repository's own `user.name` and `user.email` win", "**includes** `/home/ws/.gitconfig` last",
		"UNVERIFIED with two real uids", "#1931"} {
		if !strings.Contains(string(b), w) {
			t.Errorf("the record does not say %q", w)
		}
	}
}
