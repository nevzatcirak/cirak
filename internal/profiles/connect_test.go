package profiles

import (
	"os"
	"strings"
	"testing"
)

// ADR-038 A4 CN1 (D100 item 4): when a Connect button is enabled is the secret form's rule (the profiles socket is on and the same-user gate is clear) plus a helper
// runtime for the Claude buttons; the worker-uid rule of D91 does not apply. This is the matrix of A4 section 7 as a function: 7 rows by 4 columns, 28 cells, every one
// with the exact word, so that a cell cannot be edited without a test failing. "" is "enabled" for the form; the Connect columns say ConnectEnabled.
type connectRow struct {
	name string
	in   ConnectInput
	// the four columns: the OpenCode key form (as today), Claude Connect and GitHub Connect once their slice is built, and Claude Connect today (nothing is built)
	form, claude, github, today string
	prefix                      string // how the row of the ADR's table begins
}

var connectRows = []connectRow{
	{"the profiles socket is not configured", ConnectInput{SocketOn: false, OwnerWord: "", HelperRuntime: true}, "socket_off", "socket_off", "socket_off", "socket_off", "| The profiles socket is not configured"},
	{"OpenCode runs as the Bridge's own user", ConnectInput{SocketOn: true, OwnerWord: "same_user", HelperRuntime: true}, "same_user", "same_user", "same_user", "same_user", "| The harness server runs as the Bridge's own user |"},
	{"the owner of the harness listener cannot be determined", ConnectInput{SocketOn: true, OwnerWord: "owner_unknown", HelperRuntime: true}, "owner_unknown", "owner_unknown", "owner_unknown", "owner_unknown", "| The owner of the harness server cannot"},
	{"host mode, OpenCode as another user, no helper runtime", ConnectInput{SocketOn: true, OwnerWord: "", HelperRuntime: false}, "", "no_helper_runtime", ConnectEnabled, "no_helper_runtime", "| Host mode, the harness server as another user"},
	{"container mode, OpenCode as another user, a helper runtime", ConnectInput{SocketOn: true, OwnerWord: "", HelperRuntime: true}, "", ConnectEnabled, ConnectEnabled, "not_built", "| Container mode, the harness server as another user"},
	{"the socket off wins over the same user", ConnectInput{SocketOn: false, OwnerWord: "same_user", HelperRuntime: false}, "socket_off", "socket_off", "socket_off", "socket_off", "| The profiles socket off **and**"},
	{"the same user wins over a missing helper runtime", ConnectInput{SocketOn: true, OwnerWord: "same_user", HelperRuntime: false}, "same_user", "same_user", "same_user", "same_user", "| The harness server as the Bridge's own user **and**"},
}

// ADR-038 A4 CN1 (D100 item 4): the matrix of section 7 as a function, every cell with the exact word.
func TestTheConnectMatrixHasEveryCellAsTheRuleGivesIt(t *testing.T) {
	for _, r := range connectRows {
		if got := FormWord(r.in); got != r.form {
			t.Errorf("%s: the OpenCode key form says %q, want %q", r.name, got, r.form)
		}
		built := r.in
		built.Built = true
		if got := ConnectWord(AccountClaude, built); got != r.claude {
			t.Errorf("%s: Claude Connect says %q, want %q", r.name, got, r.claude)
		}
		if got := ConnectWord(AccountClaudeLogin, built); got != r.claude {
			t.Errorf("%s: Claude login Connect says %q, want %q", r.name, got, r.claude)
		}
		if got := ConnectWord(AccountGitHub, built); got != r.github {
			t.Errorf("%s: GitHub Connect says %q, want %q", r.name, got, r.github)
		}
		if got := ConnectWord(AccountClaude, r.in); got != r.today {
			t.Errorf("%s: Claude Connect today says %q, want %q", r.name, got, r.today)
		}
	}
}

// Nothing is built in CN1, so no gate input makes any account say "enabled": the card has no button to draw (no dead button), whatever the deployment.
func TestNoAccountIsBuiltYetSoNoInputEnablesAConnect(t *testing.T) {
	for _, a := range ConnectAccounts {
		if ConnectBuilt(a) {
			t.Errorf("%s is built in CN1", a)
		}
		for _, sock := range []bool{false, true} {
			for _, owner := range []string{"", "same_user", "owner_unknown", "workers_same_user", "anything"} {
				for _, helper := range []bool{false, true} {
					in := ConnectInput{SocketOn: sock, OwnerWord: owner, HelperRuntime: helper, Built: ConnectBuilt(a)}
					if w := ConnectWord(a, in); w == ConnectEnabled || w == "" {
						t.Errorf("%s with %+v says %q", a, in, w)
					}
				}
			}
		}
	}
}

// The worker-uid word of D91 is not one of the Connect words (D100 item 4), a word nobody knows fails closed as the owner gate's, and an account nobody knows is not built.
func TestTheWorkerGateWordIsNotAConnectWordAndUnknownsFailClosed(t *testing.T) {
	in := ConnectInput{SocketOn: true, OwnerWord: "workers_same_user", HelperRuntime: true, Built: true}
	if w := ConnectWord(AccountGitHub, in); w != "owner_unknown" {
		t.Errorf("an owner word nobody knows says %q, want owner_unknown", w)
	}
	if w := ConnectWord("telegram", ConnectInput{SocketOn: true, HelperRuntime: true, Built: true}); w != "not_built" {
		t.Errorf("an unknown account says %q, want not_built", w)
	}
	if w := FormWord(ConnectInput{SocketOn: true, OwnerWord: "workers_same_user"}); w != "owner_unknown" {
		t.Errorf("the form with an owner word nobody knows says %q, want owner_unknown", w)
	}
	for _, w := range ConnectWords {
		if w == "workers_same_user" {
			t.Error("workers_same_user is a Connect word")
		}
	}
}

// The three accounts and the secrets they are held in (A4 section 3.4 and A2 HP3): the reserved Claude names and a GitHub label.
func TestTheAccountsAreHeldInTheSecretsTheStoreAlreadyReserves(t *testing.T) {
	want := map[string]string{AccountClaude: "claude_oauth_token", AccountClaudeLogin: "claude_credentials", AccountGitHub: "github_token"}
	if len(ConnectAccounts) != len(want) {
		t.Fatalf("%d accounts", len(ConnectAccounts))
	}
	for _, a := range ConnectAccounts {
		if got := AccountSecret(a); got != want[a] {
			t.Errorf("%s is held in %q, want %q", a, got, want[a])
		}
		if !ValidSecretName(AccountSecret(a)) {
			t.Errorf("%s: the store would refuse the name %q", a, AccountSecret(a))
		}
	}
}

// The ADR's table is the function's table: its seven rows, in order, say for every cell what FormWord and ConnectWord say, so that neither can be edited alone.
func TestTheMatrixOfTheADRIsTheMatrixOfTheFunction(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A4-connect-accounts-from-the-console.md")
	if err != nil {
		t.Fatal(err)
	}
	sec := string(b)
	sec = sec[strings.Index(sec, "\n## 7. Where each button is allowed"):]
	sec = sec[:strings.Index(sec, "\n## 8.")]
	cell := func(w string) string {
		if w == "" || w == ConnectEnabled {
			return "enabled"
		}
		return "absent (`" + w + "`)"
	}
	var rows []string
	for _, l := range strings.Split(sec, "\n") {
		if strings.HasPrefix(l, "|") && !strings.HasPrefix(l, "| Deployment") && !strings.HasPrefix(l, "|---") {
			rows = append(rows, l)
		}
	}
	if len(rows) != len(connectRows) {
		t.Fatalf("the ADR has %d rows, the function's table %d", len(rows), len(connectRows))
	}
	for i, r := range connectRows {
		c := strings.Split(rows[i], "|")
		if len(c) != 7 || !strings.HasPrefix(rows[i], r.prefix) {
			t.Errorf("row %d does not begin %q or has %d cells: %s", i, r.prefix, len(c), rows[i])
			continue
		}
		built := r.in
		built.Built = true
		gh := ConnectWord(AccountGitHub, r.in)
		today := "`" + r.today + "`"
		if r.today != gh {
			today = "Claude `" + r.today + "`, GitHub `" + gh + "`"
		}
		for col, want := range map[int]string{2: cell(FormWord(r.in)), 3: cell(ConnectWord(AccountClaude, built)), 4: cell(ConnectWord(AccountGitHub, built)), 5: today} {
			if got := strings.TrimSpace(c[col]); got != want {
				t.Errorf("row %d (%s) column %d: the ADR says %q, the function says %q", i, r.name, col, got, want)
			}
		}
	}
}
