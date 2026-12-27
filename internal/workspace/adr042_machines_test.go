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
		"one-time code", "40 bits at least", "valid 10 minutes", "consumed atomically", "Ed25519", "TLS channel binding", "rotates over the link every 30 days", "**revokes** one",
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
	if n := strings.Count(qs, "**DQ-"); n != 6 {
		t.Errorf("%d questions, want 6 (DQ-1 to DQ-4 and the maintainer's DQ-R1 and DQ-R2 of review #1962)", n)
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
		"**Recommendation: (b)", "**DQ-R2**", "does not present it as decided", "checks that the server's key is the one named by the fingerprint", "five wrong proofs", "compare-and-delete")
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
	if i < 0 || !strings.Contains(qs[i:], "It is the maintainer's") || !strings.Contains(qs[i:], "does not present it as decided") {
		t.Error("DQ-R2 of section 12 does not say that it is the maintainer's and not decided")
	}
}

// Review #2002 (task #2004): the signature of the proof of possession covers a TRANSCRIPT, not the bare nonce. A bare nonce can be relayed by a fake server to the real one (the signature
// and the real public key come back), after which the machine sends the code's proof to the fake and the real server has been a signing oracle.
func TestADR042TheProofOfPossessionSignsATranscriptAndABareNonceIsNotWritten(t *testing.T) {
	s := adr042(t)
	agent := adr042Section(t, s, "## 3. The machine agent")
	adr042Need(t, "the transcript (review #2002 P2-1)", agent, "the server signs a **transcript**, not the bare nonce", "a fixed label, `cirak-machine-join-v1`", "the machine's nonce", "what ties it to this connection",
		"the host name the machine dialed", "the server refuses a name that is not its own", "the machine puts the name it typed into the transcript it verifies", "the TLS exporter of the machine's own session",
		"a relay's session has another exporter", "A signed bare nonce can be relayed", "a signing oracle for chosen bytes", "the label stops the signature from being used for anything else", "Both are options")
	for _, bare := range []string{"the server signs it with the key the fingerprint names", "signs the nonce", "signs the machine's nonce"} {
		if strings.Contains(s, bare) {
			t.Errorf("the bare-nonce form of the proof is written: %q", bare)
		}
	}
	qs := adr042Section(t, s, "## 12. DESIGN-QUESTIONs")
	i := strings.Index(qs, "**DQ-R2:")
	if i < 0 || !strings.Contains(qs[i:], "(b) is acceptable only with the transcript signature") || !strings.Contains(qs[i:], "It is the maintainer's") {
		t.Error("DQ-R2's recommendation does not say that (b) is acceptable only with the transcript signature, or is no longer the maintainer's")
	}
	if !strings.Contains(agent, "acceptable only with the transcript signature above") {
		t.Error("section 3's recommendation of (b) does not say that it needs the transcript signature")
	}
}

// ADR-042 A1 (task #2217): D159 and D160 are written in, DQ-R2 and the host name are NOT, and M1 is checked against the open points.
func TestADR042A1WritesD159AndD160AndLeavesDQR2AndTheHostNameOpen(t *testing.T) {
	s := adr042(t)
	qs := adr042Section(t, s, "## 12. DESIGN-QUESTIONs")
	adr042Need(t, "DQ-1 decided", qs[strings.Index(qs, "**DQ-1:"):strings.Index(qs, "**DQ-2:")], "DECIDED by D159", "Linux first, then the Mac")
	r1 := qs[strings.Index(qs, "**DQ-R1:"):strings.Index(qs, "**DQ-R2:")]
	adr042Need(t, "DQ-R1 decided", r1, "DECIDED by D160", "TLS passthrough", "never appears in the approval list", "Nothing is opened to the internet by this decision")
	r2 := qs[strings.Index(qs, "**DQ-R2:"):]
	adr042Need(t, "DQ-R2 open", r2, "STILL OPEN", "does not present it as decided")
	if strings.Contains(r2, "DECIDED by") {
		t.Error("DQ-R2 is written as decided")
	}
	a1 := adr042Section(t, s, "## 14. A1")
	adr042Need(t, "A1 containers", a1, "**only containers**", "`no_container_runtime`", "no provider that runs a session on the machine's own system", "`machines.provider`", "**never falls back** to running on the host")
	adr042Need(t, "A1 address", a1, "a new address", "IPv4 address", "/64 prefix", "**once**", "**always**", "**refuse**", "ten minutes", "at most 8 waiting entries", "`machine.address_waiting`", "`machine.address_approved`", "`machine.address_refused`", "`machine.address_expired`", "`machine.unpaired_refused`", "`machine.address_unknown`")
	adr042Need(t, "A1 running work", a1, "running work is not cancelled", "no work and no secret")
	adr042Need(t, "A1 proxy protocol", a1, "PROXY protocol", "only from a trusted peer", "refuses to be switched on", "never the proxy's own address", "`machines.trusted_proxies`")
	adr042Need(t, "A1 sources", a1, "https://doc.traefik.io/traefik/reference/routing-configuration/tcp/tls/", "https://doc.traefik.io/traefik/middlewares/tcp/inflightconn/", "https://www.haproxy.org/download/1.8/doc/proxy-protocol.txt", "https://docs.docker.com/engine/swarm/ingress/", "**UNVERIFIED**")
	adr042Need(t, "A1 open points", a1, "DQ-R2", "the host name", "`nodes.nevzatcirak.com`", "not confirmed")
	adr042Need(t, "A1 M1", a1, "M1 depends on none of the open points", "M1.1", "M1.2", "M1.3")
	if strings.Contains(a1, "DQ-R2 is decided") || strings.Contains(a1, "host name is decided") {
		t.Error("an open point is written as decided")
	}
	adr042Need(t, "the head still PROPOSED", s, "Status: **PROPOSED**", "It changes **no D-item**")
}
