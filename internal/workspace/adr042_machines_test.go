package workspace

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// Task #1937 (ADR-042): the record of workspaces on several machines. A record only: these pins keep its facts, its refusals and its questions from being edited away.

func adr042(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../docs/adr/ADR-042-workspaces-on-several-machines.md")
	if err != nil {
		t.Fatal(err)
	}
	return wrapRe.ReplaceAllString(string(b), "${1} ${2}") // the record's lines are wrapped inside sentences: a phrase is one phrase wherever its line breaks
}

var wrapRe = regexp.MustCompile(`([^\n])[ ]*\n[ ]*([^\n#|\- ])`)

func adr042Need(t *testing.T, where, s string, words ...string) {
	t.Helper()
	for _, w := range words {
		if !strings.Contains(s, w) {
			t.Errorf("%s lacks %q", where, w)
		}
	}
}

func adr042Section(t *testing.T, s, heading string) string {
	t.Helper()
	i := strings.Index(s, "\n"+heading)
	if i < 0 {
		t.Fatalf("no section %q", heading)
	}
	rest := s[i+1:]
	if j := strings.Index(rest[3:], "\n## "); j >= 0 {
		rest = rest[:j+3]
	}
	return rest
}

func TestADR042TheRecordHasItsSectionsAndChangesNoDItem(t *testing.T) {
	s := adr042(t)
	adr042Need(t, "the head", s, "# ADR-042: Workspaces on several machines", "Status: **PROPOSED**", "task #1937", "**no code, nothing built**", "D131", "D128", "D129", "D130", "It changes **no D-item**")
	for _, h := range []string{"## 1.", "## 2. Facts", "## 3. The machine agent", "## 4. Where a workspace lives", "## 5. A machine that sleeps", "## 6. Secrets", "## 7. Platforms", "## 8. Limits", "## 9. The seam for several users", "## 10. Compared honestly", "## 11. Slices", "## 12. DESIGN-QUESTIONs"} {
		if !strings.Contains(s, "\n"+h) {
			t.Errorf("no section %q", h)
		}
	}
	// every fact row is marked
	facts := adr042Section(t, s, "## 2. Facts")
	for _, row := range strings.Split(facts, "\n") {
		if strings.HasPrefix(row, "| F") && !strings.Contains(row, "**VERIFIED**") && !strings.Contains(row, "**UNVERIFIED**") {
			t.Errorf("a fact row is not marked: %.60s", row)
		}
	}
}

func TestADR042TheLinkIsOutboundClosedAndNeverTheDockerSocket(t *testing.T) {
	s := adr042(t)
	agent := adr042Section(t, s, "## 3. The machine agent")
	adr042Need(t, "section 3", agent, "`cirak machine join <server> --code <code>`", "one HTTPS connection, HTTP/2, on port 443, opened by the machine", "before it is parsed", "heartbeat every 15 seconds", "**separate** host name and port",
		"one-time code", "the code is 128 bits, copied and never typed", "valid 10 minutes", "consumed atomically", "Ed25519", "TLS channel binding", "rotates over the link every 30 days", "**revokes** one",
		"**There is no frame that means \"run this", "the Docker socket is never exposed, forwarded or mentioned on the link", "builds the command line itself",
		"**The machine's own policy is the ceiling.**", "What a compromised central Cirak can do to a machine", "What a compromised machine can do to Cirak and to other machines",
		"the server never forwards a request from one machine to another", "`workspace id -> machine id`", "`Spec.Root` stays the server's path")
}

func TestADR042SecretsGoOnlyToAllowedMachinesByFrameInMemory(t *testing.T) {
	s := adr042(t)
	adr042Need(t, "section 6", adr042Section(t, s, "## 6. Secrets"), "per profile", "The default is the server only", "only to machines allowed for that profile", "by frame at the moment a run starts", "in memory", "never written to the machine's disk")
	adr042Need(t, "section 5", adr042Section(t, s, "## 5. A machine that sleeps"), "`unreachable`", "**not** `stopped`", "**UNKNOWN_OUTCOME**", "the session's **guard**", "`resume <run id> since <byte offset>`", "run **by the machine's agent**")
}

func TestADR042SeveralUsersAreRefusedUntilFiveConditionsAndTheTermsAreQuoted(t *testing.T) {
	s := adr042(t)
	users := adr042Section(t, s, "## 9. The seam for several users")
	adr042Need(t, "section 9", users, "Slice **M0**", "`owner`", "`OwnerOf`", "`owners_not_supported`", "**Isolation.**", "**Quota.**", "**Identity.**", "**Audit.**", "**Secrets.**", "refused at start",
		"per-person tokens only", "a login per person", "not a legal reading")
	facts := adr042Section(t, s, "## 2. Facts")
	adr042Need(t, "the quotes", facts, "You may not share your Account login information, Anthropic API key, or Account credentials with anyone else", "or make your Account available to anyone else.",
		"developers may not collect, store, or intermediate Claude.ai credentials or session tokens", "Your login may only be used by one person", "not on the page I read", "Always free for personal use")
}

func TestADR042TheComparisonNamesWhatIsBorrowedAndTheQuestionsStayQuestions(t *testing.T) {
	s := adr042(t)
	cmp := adr042Section(t, s, "## 10. Compared honestly")
	for _, w := range []string{"A Docker context over SSH", "Kubernetes with nodes at home", "GitHub's self-hosted runner", "Coder's provisioners and agents", "What we borrow"} {
		adr042Need(t, "section 10", cmp, w)
	}
	adr042Need(t, "section 7", adr042Section(t, s, "## 7. Platforms"), "**Recommendation: the machine agent always runs on Linux.**", "inside a Linux virtual machine on macOS", "inside a WSL2 distribution on Windows", "`daemon_not_rootless`", "**UNVERIFIED, to be probed in the macOS slice:**")
	adr042Need(t, "section 11", adr042Section(t, s, "## 11. Slices"), "**M0 (no link): the owner seam**", "**M1: one second Linux machine, tested on the server itself.**", "**M3: the Mac**", "**M4: Windows through WSL2.**", "**M5 (not before the five conditions of section 9):**", "nothing is built before the maintainer records the D-item")
	qs := adr042Section(t, s, "## 12. DESIGN-QUESTIONs")
	adr042Need(t, "section 12", qs, "**DQ-1:", "**DQ-2:", "**DQ-3:", "**DQ-4:", "*Recommendation:*")
	if n := strings.Count(qs, "**DQ-"); n != 10 {
		t.Errorf("%d questions, want 10 (DQ-1 to DQ-4, the maintainer's DQ-R1 and DQ-R2 of review #1962 and DQ-A1 to DQ-A4 of review #2220)", n)
	}
	for _, bad := range []string{"sk-ant-", "oat01", "Bearer sk"} {
		if strings.Contains(s, bad) {
			t.Errorf("a secret-shaped string: %q", bad)
		}
	}
}

// Review #1962 (task #1975): the three P2 and the P3s of the record's security. The old sentence that said a fake server teaches a machine nothing it can reuse is gone (the code is what
// leaks), the pairing names its three options and leaves the choice to the maintainer, the listener's topology and the binding rule are said, and a VM with a shared Mac home is refused.
func TestADR042TheReviewOfThePairingTheListenerAndTheMacVMIsAnswered(t *testing.T) {
	s := adr042(t)
	// the old claim may be named only with its correction attached (review #1987 P3-4): every "learns nothing it can reuse" is "... from a fake server, but **the code is what leaks**"
	if n, ok := strings.Count(s, "learns nothing it can reuse"), strings.Count(s, "learns nothing it can reuse from a fake server, but **the code is what leaks**"); n != ok {
		t.Errorf("the claim that a fake server teaches a machine nothing is stated without its correction (%d of %d)", n-ok, n)
	}
	agent := adr042Section(t, s, "## 3. The machine agent")
	adr042Need(t, "pairing (P2-1, P3-1)", agent, "the code is what leaks", "an *offline oracle*", "2^40", "(a) a code of 128 bits or more", "(b) the fingerprint in the join command", "(c) a password-authenticated key exchange",
		"**Recommendation: (b)", "**DQ-R2**", "DECIDED by D163", "checks that the server's key is the one named by the fingerprint", "five wrong proofs", "compare-and-delete")
	adr042Need(t, "the listener (P2-2)", agent, "the Bridge's own TLS endpoint, with no terminating proxy in front of it", "`ExportKeyingMaterial`", "fail closed", "`channel_binding_mismatch`", "`machines.channel_binding: off`", "never a silent fallback")
	adr042Need(t, "before the key is known (P3-2)", agent, "At most 8 connections per address", "handshake and first-request timeout of 10 seconds", "nothing else is read or allocated for an unauthenticated peer")
	adr042Need(t, "data streams (P3-3)", agent, "unguessable (128 bits), single use and bound to the authenticated control session", "`workspace id -> machine id`")
	adr042Need(t, "key theft (P3-4)", agent, "one live control connection per machine key", "`machine_key_second_connection`", "0600 file", "the Keychain is the better home")
	adr042Need(t, "images and the parts volume (P3-5)", agent, "the machine pulls **by digest**", "no pull frame exists", "`image_missing`")
	adr042Need(t, "transcripts (P3-6)", s, "`claude/` (config and transcripts) lives **on the machine**", "`transcript.admit`", "`holders`", "`transcript.read`")
	adr042Need(t, "the bundle (P3-7)", adr042Section(t, s, "## 4. Where a workspace lives"), "`core.hooksPath=/dev/null`", "`transfer.fsckObjects`", "a compromised server chose")
	adr042Need(t, "secrets by frame (P3-8)", adr042Section(t, s, "## 6. Secrets"), "first frame of the `run` data stream", "never a control call", "**proposed**, PR #1867")
	if strings.Contains(agent, "and `secrets.grant`") {
		t.Error("secrets.grant is back in the control list beside the by-frame rule")
	}
	vm := adr042Section(t, s, "## 7. Platforms")
	adr042Need(t, "the Mac VM (P2-3)", vm, "**with no host mounts**", "Colima mounts the Mac's home directory", "`host_mount_visible`", "**an M3 probe**", "`/mnt/mac`", "**OrbStack is not a supported Mac VM**", "**UNVERIFIED**")
	facts := adr042Section(t, s, "## 2. Facts")
	adr042Need(t, "facts", facts, "ExportKeyingMaterial", "review #1962", "Lima's default is not stated")
	qs := adr042Section(t, s, "## 12. DESIGN-QUESTIONs")
	adr042Need(t, "the maintainer's questions (D19)", qs, "**DQ-R1:", "second internet-facing listener", "**DQ-R2:", "how must a person prove it is their Cirak when pairing")
}

// Review #1987 (task #1995): (b) is a proof of possession, not a look at a public key; what the binding's "off" gives up is said truly; OrbStack is carried through; the broken sentence is
// whole; the lockout and the trust in transcript.admit are said; and the maintainer's DQ-R2 is the maintainer's in section 12 too.
func TestADR042TheFingerprintIsAProofOfPossessionAndTheReview1987Answers(t *testing.T) {
	s := adr042(t)
	agent := adr042Section(t, s, "## 3. The machine agent")
	adr042Need(t, "proof of possession (P2-1)", agent, "as a proof of possession and not a look at a public key", "sends a fresh nonce of its own", "verifies the signature under a key whose fingerprint is the one in the join command",
		"only then sends anything derived from the code", "a public key can be shown by anyone")
	adr042Need(t, "what off gives up (P3-1)", agent, "the terminator is trusted with the whole link, the Claude token frame included", "refuse the token frame while the binding is off", "a per-frame MAC key derived from the handshake", "options, not decided")
	adr042Need(t, "the lockout (P3-4 of #1962)", agent, "**The first connection wins**", "locks it out until the owner revokes and pairs again")
	adr042Need(t, "transcript.admit (P3-6 of #1962)", s, "**The server trusts the machine's answer to `transcript.admit`**")
	for _, bad := range []string{"adds a credential on every The bundle", "an OrbStack machine", "the order of ease is OrbStack or Colima", "(Colima or OrbStack)"} {
		if strings.Contains(s, bad) {
			t.Errorf("a sentence of the old text is back: %q", bad)
		}
	}
	adr042Need(t, "the bundle sentence is whole (P3-7)", adr042Section(t, s, "## 4. Where a workspace lives"), "adds a credential on every machine. The bundle is data a compromised server chose")
	vm := adr042Section(t, s, "## 7. Platforms")
	adr042Need(t, "OrbStack carried through (P3-2)", vm, "Colima or Lima", "OrbStack only after an off-switch is found")
	adr042Need(t, "DQ-2 follows (P3-2)", adr042Section(t, s, "## 12. DESIGN-QUESTIONs"), "(Colima or Lima; OrbStack only after an off-switch is found)")
	qs := adr042Section(t, s, "## 12. DESIGN-QUESTIONs")
	i := strings.Index(qs, "**DQ-R2:")
	if i < 0 || !strings.Contains(qs[i:], "DECIDED by D163") || !strings.Contains(qs[i:], "nodes.nevzatcirak.com") || !strings.Contains(qs[i:], "last approval") {
		t.Error("DQ-R2 of section 12 does not say that D163 decided it (the fingerprint, the code of 128 bits, the last approval, the host name)")
	}
}

// Review #2002 (task #2004): the signature of the proof of possession covers a TRANSCRIPT, not the bare nonce. A bare nonce can be relayed by a fake server to the real one (the signature
// and the real public key come back), after which the machine sends the code's proof to the fake and the real server has been a signing oracle.
func TestADR042TheProofOfPossessionSignsATranscriptAndABareNonceIsNotWritten(t *testing.T) {
	s := adr042(t)
	agent := adr042Section(t, s, "## 3. The machine agent")
	adr042Need(t, "the transcript (review #2002 P2-1)", agent, "the server signs a **transcript**, not the bare nonce", "a fixed label, `cirak-machine-join-v1`", "the machine's nonce", "what ties it to this connection",
		"the host name the machine dialed", "the server refuses a name that is not its own", "the machine puts the name it typed into the transcript it verifies", "the TLS exporter of the machine's own session",
		"a relay's session has another exporter", "A signed bare nonce can be relayed", "a signing oracle for chosen bytes", "the label stops the signature from being used for anything else", "M1.2 uses the host name dialed")
	for _, bare := range []string{"the server signs it with the key the fingerprint names", "signs the nonce", "signs the machine's nonce"} {
		if strings.Contains(s, bare) {
			t.Errorf("the bare-nonce form of the proof is written: %q", bare)
		}
	}
	qs := adr042Section(t, s, "## 12. DESIGN-QUESTIONs")
	i := strings.Index(qs, "**DQ-R2:")
	if i < 0 || !strings.Contains(qs[i:], "(b) is acceptable only with the transcript signature") || !strings.Contains(qs[i:], "DECIDED by D163") {
		t.Error("DQ-R2's recommendation does not say that (b) is acceptable only with the transcript signature, or that D163 decided it")
	}
	if !strings.Contains(agent, "acceptable only with the transcript signature above") {
		t.Error("section 3's recommendation of (b) does not say that it needs the transcript signature")
	}
}

// ADR-042 A1 (task #2217, fixed by task #2222 after review #2220): D159 and D160 are written in, and ONLY what the maintainer said is written as decided. Every number and name that is the record's own
// sits in a subsection whose heading says "proposed by this record, for the maintainer's yes"; DQ-R2, the host name, DQ-2, DQ-4 and the questions of review #2220 are open.
const adr042Marker = "proposed by this record, for the maintainer's yes"

func adr042Subsections(a1 string) map[string]string {
	out := map[string]string{}
	parts := strings.Split(a1, "\n### ")
	for _, p := range parts[1:] {
		head := p
		if j := strings.Index(p, "\n"); j >= 0 {
			head = p[:j]
		}
		out[head] = p
	}
	return out
}

func TestADR042A1WritesD159AndD160AndSeparatesWhatIsDecidedFromWhatIsProposed(t *testing.T) {
	s := adr042(t)
	qs := adr042Section(t, s, "## 12. DESIGN-QUESTIONs")
	adr042Need(t, "DQ-1 decided", qs[strings.Index(qs, "**DQ-1:"):strings.Index(qs, "**DQ-2:")], "DECIDED by D159", "Linux first, then the Mac")
	r1 := qs[strings.Index(qs, "**DQ-R1:"):strings.Index(qs, "**DQ-R2:")]
	adr042Need(t, "DQ-R1 decided", r1, "DECIDED by D160", "TLS passthrough", "never appears in the approval list", "Nothing is opened to the internet by this decision")
	r2 := qs[strings.Index(qs, "**DQ-R2:"):]
	adr042Need(t, "DQ-R2 decided by D163", r2, "DECIDED by D163", "the server key's fingerprint in the join command", "a code of 128 bits", "The host name for the machines is `nodes.nevzatcirak.com`", "Still his: DQ-4, DQ-A4")
	if strings.Contains(qs[strings.Index(qs, "**DQ-R2:"):strings.Index(qs, "**DQ-4:")], "STILL OPEN") {
		t.Error("DQ-R2 is still written as open after D163")
	}
	// the questions of review #2220 are open, each with a recommendation, and are the maintainer's
	for _, q := range []string{"**DQ-A1:", "**DQ-A2:", "**DQ-A3:", "**DQ-A4:"} {
		i := strings.Index(qs, q)
		if i < 0 {
			t.Errorf("no %s", q)
			continue
		}
		rest := qs[i+1:]
		if j := strings.Index(rest, "\n- **"); j >= 0 {
			rest = rest[:j]
		}
		adr042Need(t, q, rest, "*Recommendation:*", "maintainer's")
	}
	a1 := adr042Section(t, s, "## 14. A1")
	subs := adr042Subsections(a1)
	var decided string
	for h, body := range subs {
		if strings.HasPrefix(h, "14.1 ") {
			decided = body
			if strings.Contains(h, "proposed") {
				t.Error("14.1 is headed as a proposal")
			}
		}
	}
	if decided == "" {
		t.Fatal("no 14.1")
	}
	// decided points come first, and say what they are
	adr042Need(t, "14.1", decided, "D159", "D160", "only containers", "TLS passthrough", "never appears in the approval list", "once, always, or refuse", "no work and no secret", "PROXY protocol", "Nothing is opened to the internet", "DQ-R2", "the host name", "open")
	if strings.Index(a1, "### 14.1 ") > strings.Index(a1, "### 14.2 ") {
		t.Error("the decided points do not come first")
	}
	// none of the record's own numbers or names is in the decided block
	own := []string{"/64", "24 hours", "ten minutes", "at most 8", "2 per machine", "30 seconds", "`address_waiting`", "`machine.address_waiting`", "`machine.address_approved`", "`machine.address_refused`", "`machine.address_expired`", "`machine.unpaired_refused`", "`machine.address_unknown`", "`machines.trusted_proxies`", "256 bytes", "`LOCAL`", "rootless", "`no_container_runtime`", "`machines.provider`", "M1.1", "M1.2", "M1.3", "IPv4-mapped"}
	for _, w := range own {
		if strings.Contains(decided, w) {
			t.Errorf("14.1 (decided) holds the record's own %q", w)
		}
	}
	// every subsection that holds one of them says "proposed by this record, for the maintainer's yes" in its heading
	for h, body := range subs {
		if strings.HasPrefix(h, "14.1 ") {
			continue
		}
		for _, w := range own {
			if strings.Contains(body, w) && !strings.Contains(h, adr042Marker) {
				t.Errorf("subsection %q holds %q and is not marked %q", h, w, adr042Marker)
				break
			}
		}
	}
	// the proposal marker is present in at least the five subsections that propose
	if n := strings.Count(a1, "\n### 14."); n < 7 || strings.Count(a1, adr042Marker) < 5 {
		t.Errorf("%d subsections, marker %d times", n, strings.Count(a1, adr042Marker))
	}
	// DQ-R2, the host name, DQ-2 and DQ-4 are never named in a paragraph that does not say open, proposed or not decided
	for _, para := range strings.Split(strings.ReplaceAll(a1, "\n- ", "\n\n- "), "\n\n") {
		low := strings.ToLower(para)
		if !(strings.Contains(para, "DQ-R2") || strings.Contains(low, "host name") || strings.Contains(para, "nodes.nevzatcirak.com")) || strings.Contains(para, "D163") {
			continue // D163 (the maintainer, 2026-12-28) decided DQ-R2 and the host name: a paragraph that names D163 says so
		}
		if !(strings.Contains(low, "open") || strings.Contains(low, "proposed") || strings.Contains(low, "not decided") || strings.Contains(low, "not confirmed")) {
			t.Errorf("a paragraph names DQ-R2 or the host name without saying that it is open: %.80s", para)
		}
		if strings.Contains(low, "is decided") || strings.Contains(low, "is settled") || strings.Contains(low, "is confirmed") || strings.Contains(low, "was decided") {
			t.Errorf("an open point is written as decided: %.80s", para)
		}
	}
	// the rootless requirement is DQ-2's, not a consequence of D159
	adr042Need(t, "14.2", a1, "DQ-2", "never falls back", "no provider that runs a session on the machine's own system")
	if strings.Contains(a1, "because of D159") || strings.Contains(a1, "a consequence of D159") {
		t.Error("the rootless requirement is written as D159's consequence")
	}
	adr042Need(t, "section 3 overridden", s, "section 14 overrides this line")
	adr042Need(t, "head", s, "Status: **PROPOSED**", "It changes **no D-item**")
}

// P2-2, P2-3 and the P3s of review #2220: the gaps of the approval, written as proposals.
func TestADR042A1AnswersTheStolenKeySharedAddressesAndThePs(t *testing.T) {
	s := adr042(t)
	a1 := adr042Section(t, s, "## 14. A1")
	adr042Need(t, "stolen key (P2-2)", a1, "this was not me: revoke the machine", "suspends the machine", "one live connection per machine key", "the Bridge, not the machine, enforces the back-off", "a speed bump, not a second factor")
	adr042Need(t, "shared addresses (P2-3)", a1, "unused approval ends by itself", "last use", "the ninth replaces the oldest unused one and says so", "shared address", "NAT")
	adr042Need(t, "P3-4", a1, "TCP only", "roaming")
	adr042Need(t, "P3-6", a1, "dedicated address or a Unix socket", "layer 1", "sees one address")
	adr042Need(t, "audit (P3)", a1, "per machine and address", "only after the signature proves the key")
	adr042Need(t, "P3-7", a1, "departs from the specification")
	adr042Need(t, "DQ-A4 not chosen", a1, "This record does not choose.**")
	adr042Need(t, "P3-8", a1, "DQ-4", "the join line", "SSH tunnel", "direct", "every local user and process")
	if strings.Contains(a1, "M1 depends on none of the open points") {
		t.Error("the claim that M1 depends on none of the open points is back")
	}
	adr042Need(t, "the claim is bounded", a1, "M1.1 and M1.3 depend on none of the open points")
	// the earlier checks that still hold
	adr042Need(t, "sources", a1, "https://doc.traefik.io/traefik/reference/routing-configuration/tcp/tls/", "https://doc.traefik.io/traefik/middlewares/tcp/inflightconn/", "https://www.haproxy.org/download/1.8/doc/proxy-protocol.txt", "https://docs.docker.com/engine/swarm/ingress/", "**UNVERIFIED**")
}

// FIX-2285 (D164, review #2290 P2-1): the last approval binds the key as well as the name, and the record says what was left.
func TestADR042D164TheApprovalBindsTheKey(t *testing.T) {
	s := adr042(t)
	sec := adr042Section(t, s, "## 16. As built: M1.2a")
	adr042Need(t, "section 16, D164", sec, "**D164**", "carries the full fingerprint of the key of the entry that was shown", "`machines_approve_key_differs`", "`ShortFingerprint`", "the `machine_paired` audit line holds the fingerprint",
		"`--code -`", "`CIRAK_MACHINE_JOIN_CODE`", "`PreflightJoined`", "`Pairing.CancelCodes(owner)`", "only a wrong proof **against a live code** counts", "**Left, said**")
}
