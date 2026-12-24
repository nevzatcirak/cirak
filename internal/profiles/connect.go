package profiles

// ADR-038 A4 CN1 (D100): the rule that says when a Connect button of the profile page may be enabled, as a function. It is the same rule as the secret form's (the profiles
// socket is on and the ADR-040 same-uid gate is clear: `profilesService.ownerGate`), plus a helper runtime for the two Claude accounts. D100 item 4: the worker-uid rule of D91
// (`workersUIDGate`) does not apply, because the token lands in the same store as a pasted one (the residual is the maintainer's). Nothing in this file reads a secret.

// The three accounts a profile can connect (A4 section 3.4). The routes of CN3 and CN5 take the same three ids.
const (
	AccountClaude      = "claude"       // option A: the long-lived token `claude setup-token` makes, held as claude_oauth_token
	AccountClaudeLogin = "claude_login" // option B: the login file, held as claude_credentials
	AccountGitHub      = "github"       // the device-flow token, held as github_token
)

// ConnectAccounts lists the accounts in the order the card shows them.
var ConnectAccounts = []string{AccountClaude, AccountClaudeLogin, AccountGitHub}

// The closed words of a Connect that is not available, in the order they are tried (the first failing one is the word). ConnectEnabled is not a refusal.
const (
	ConnectEnabled = "enabled"
	WordSocketOff  = "socket_off"        // console.profiles_socket is not configured (or the process is read-only)
	WordSameUser   = "same_user"         // the harness server runs as the Bridge's own uid
	WordOwnerNone  = "owner_unknown"     // who runs it could not be determined: fail closed
	WordNoHelper   = "no_helper_runtime" // a Claude account and no throwaway-container runtime
	WordNoClientID = "no_client_id"      // GitHub only: console.github_client_id (the maintainer's OAuth app, ADR-038 A4 4.1) is not set
	WordNotBuilt   = "not_built"         // the slice that makes this account's Connect (CN3, CN4, CN5) is not in this Bridge
)

// ConnectWords is the closed set a model may carry; the page maps each to a sentence and anything else to WordOwnerNone.
var ConnectWords = []string{ConnectEnabled, WordSocketOff, WordSameUser, WordOwnerNone, WordNoHelper, WordNoClientID, WordNotBuilt}

// ConnectInput is what the rule looks at. OwnerWord is the same-uid gate's answer: "" clear, "same_user" or "owner_unknown"; any other word fails closed as owner_unknown.
type ConnectInput struct {
	SocketOn      bool
	OwnerWord     string
	HelperRuntime bool // a throwaway-container runtime is configured (a rootless Docker daemon for the workspaces)
	Built         bool // the account's Connect exists in this Bridge (ConnectBuilt)
	ClientID      bool // GitHub only: console.github_client_id is set to a valid client id
}

// ConnectBuilt is whether the Connect of an account exists in this Bridge. CN5 builds GitHub's (the device flow, internal/githubflow); Claude waits for CN3 (token) and CN4
// (login) and still says `not_built`. The slice that adds a handler changes this one function and its test.
func ConnectBuilt(account string) bool { return account == AccountGitHub }

// formWord is the first failing word of the secret form's rule: "" when the form is allowed.
func formWord(in ConnectInput) string {
	if !in.SocketOn {
		return WordSocketOff
	}
	switch in.OwnerWord {
	case "":
		return ""
	case WordSameUser:
		return WordSameUser
	}
	return WordOwnerNone
}

// FormWord is the word for the OpenCode key form and the other secret forms (A4 section 7, first column): "" when allowed.
func FormWord(in ConnectInput) string { return formWord(in) }

// ConnectWord is the word of one account's Connect: ConnectEnabled, or the first failing of socket_off, same_user / owner_unknown, no_helper_runtime (the two Claude accounts
// only: GitHub's device flow is spoken by the Bridge itself and needs no helper), then no_client_id (GitHub only: the maintainer's OAuth app is not configured), then not_built. An account nobody knows is not built.
func ConnectWord(account string, in ConnectInput) string {
	known := false
	for _, a := range ConnectAccounts {
		known = known || a == account
	}
	if !known {
		return WordNotBuilt
	}
	if w := formWord(in); w != "" {
		return w
	}
	if (account == AccountClaude || account == AccountClaudeLogin) && !in.HelperRuntime {
		return WordNoHelper
	}
	if account == AccountGitHub && in.Built && !in.ClientID {
		return WordNoClientID
	}
	if !in.Built {
		return WordNotBuilt
	}
	return ConnectEnabled
}

// AccountSecret is the name of the secret an account is held in: the two names A2 HP3 reserves for Claude, and the label of the GitHub login (A4 section 1).
func AccountSecret(account string) string {
	switch account {
	case AccountClaude:
		return "claude_oauth_token"
	case AccountClaudeLogin:
		return "claude_credentials"
	case AccountGitHub:
		return "github_token"
	}
	return ""
}
