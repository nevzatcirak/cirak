package machine

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// NODE-1 (task #2372, D180 and D181): the amendment ADR-042 A2 is a design; nothing of it is built. This test holds the record to what it says it rests on (the numbers of the
// protocol and the shape of the frames that exist today) and to the shape of the record itself: the four items of the task, D181's four answers, every question with a recommendation,
// every slice with its tests.

const nodeADR = "../../docs/adr/ADR-042-A2-the-node-form.md"

func readNodeADR(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(nodeADR)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTheNodeRecordRestsOnTheNumbersThatAreBuilt(t *testing.T) {
	s := readNodeADR(t)
	if HeartbeatEvery != 15*time.Second || HeartbeatLimit != 45*time.Second {
		t.Fatalf("the heartbeat is %v and the limit %v: the record says 15 s and 45 s", HeartbeatEvery, HeartbeatLimit)
	}
	for _, w := range []string{"every 15 seconds", "45 seconds", "carries nothing", "loopback", "ErrNotLoopback", "machine run` is not built"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	// the heartbeat frame of today carries no field but its type: the record's claim, checked against the validator
	hb := Frame{T: tHeartbeat}
	if err := hb.Validate(FromMachine); err != nil {
		t.Errorf("an empty heartbeat is not valid today: %v", err)
	}
	if err := (Frame{T: tHeartbeat, Result: []byte(`{"load":1}`)}).Validate(FromMachine); err == nil {
		t.Error("a heartbeat with a payload is valid today: the record says it carries nothing")
	}
}

func TestTheNodeRecordAnswersTheFourItemsAndD181(t *testing.T) {
	s := readNodeADR(t)
	for _, w := range []string{
		"## 1. The node form", "## 2. The join text", "## 3. Away, removal and the way back", "## 4. Placement",
		"D180", "D181", "chosen for each machine", "7 days, 30 days, 90 days, or never", "one-time setup code", "one Cirak, one cluster", "approved",
		"setup code", "Host header", "DNS rebinding", "CSRF", "lockout", "cirak node password reset", "ssh -L",
		"away 45 seconds", "offline 10 minutes", "30 days", "notice from day 7", "wants to come back", "deletes nothing",
		"minus the agents' own", "Docker Desktop", "already has the project's copy", "most room", "No job moves while it runs", "closed reason",
	} {
		if !strings.Contains(s, w) {
			t.Errorf("the record lacks %q", w)
		}
	}
}

func TestEveryQuestionOfTheNodeRecordHasARecommendationAndEverySliceItsTests(t *testing.T) {
	s := readNodeADR(t)
	qs := regexp.MustCompile(`(?m)^- \*\*DQ-N(\d+):`).FindAllStringSubmatch(s, -1)
	if len(qs) != 11 {
		t.Fatalf("%d questions, want exactly DQ-N1 to DQ-N11", len(qs))
	}
	for _, q := range qs {
		i := strings.Index(s, "**DQ-N"+q[1]+":")
		end := len(s)
		if j := strings.Index(s[i+1:], "\n- **DQ-N"); j >= 0 {
			end = i + 1 + j
		} else if j := strings.Index(s[i:], "\n\n"); j >= 0 {
			end = i + j
		}
		if !strings.Contains(s[i:end], "*Recommendation:*") {
			t.Errorf("DQ-N%s has no recommendation", q[1])
		}
	}
	sl := regexp.MustCompile(`(?m)^- \*\*N(\d):`).FindAllStringSubmatch(s, -1)
	if len(sl) != 9 {
		t.Fatalf("%d slices, want exactly N0 to N8", len(sl))
	}
	for _, m := range sl {
		i := strings.Index(s, "**N"+m[1]+":")
		end := len(s)
		if j := strings.Index(s[i+1:], "\n- **N"); j >= 0 {
			end = i + 1 + j
		} else if j := strings.Index(s[i:], "\n\n"); j >= 0 {
			end = i + j
		}
		if !strings.Contains(s[i:end], "Tests:") {
			t.Errorf("slice N%s names no tests", m[1])
		}
	}
}

func TestTheNodeRecordIsMarkedAsADesignAndTheMainRecordPointsToIt(t *testing.T) {
	s := readNodeADR(t)
	for _, w := range []string{"**PROPOSED**", "no product code", "nothing of it is built", "VERIFIED", "UNVERIFIED"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	b, err := os.ReadFile("../../docs/adr/ADR-042-workspaces-on-several-machines.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "ADR-042-A2-the-node-form.md") {
		t.Error("ADR-042 does not point to its amendment A2")
	}
}

// FIX-2393 (task #2410, the four P2 and the P3 of review #2403): the record's counts are exact, its numbers are the same wherever they appear, and what the review found is said where it belongs.

func nodeSection(t *testing.T, s, heading string) string {
	t.Helper()
	i := strings.Index(s, heading)
	if i < 0 {
		t.Fatalf("no section %q", heading)
	}
	rest := s[i+len(heading):]
	if j := strings.Index(rest, "\n## "); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func TestTheSlicesAndTheQuestionsAreCountedInOrderAndTheNumbersAgree(t *testing.T) {
	s := readNodeADR(t)
	for i, m := range regexp.MustCompile(`(?m)^- \*\*N(\d):`).FindAllStringSubmatch(s, -1) {
		if m[1] != fmt.Sprint(i) {
			t.Errorf("slice %d is called N%s", i, m[1])
		}
	}
	for i, m := range regexp.MustCompile(`(?m)^- \*\*DQ-N(\d+):`).FindAllStringSubmatch(s, -1) {
		if m[1] != fmt.Sprint(i+1) {
			t.Errorf("question %d is called DQ-N%s", i+1, m[1])
		}
	}
	// the numbers of the record are the same wherever they appear
	for _, c := range []struct {
		re   string
		want string
		min  int
	}{
		{`busy at ([0-9.]+) or more`, "0.80", 1},
		{`free again at ([0-9.]+) or less`, "0.60", 1},
		{`(\d+)-day tombstone`, "180", 1},
		{`tombstone\*\* of (\d+) days`, "180", 1},
		{`(\d+) days end the tombstone`, "180", 1},
		{`for \*\*(\d+) days\*\* \(proposed\)`, "180", 1},
		{`\*\*(\d+) days, (\d+) days, (\d+) days, or never\*\*`, "", 1},
	} {
		ms := regexp.MustCompile(c.re).FindAllStringSubmatch(s, -1)
		if len(ms) < c.min {
			t.Errorf("%q is not in the record", c.re)
		}
		for _, m := range ms {
			if c.want != "" && m[1] != c.want {
				t.Errorf("%q: %s, want %s", c.re, m[1], c.want)
			}
			if c.want == "" && (m[1] != "7" || m[2] != "30" || m[3] != "90") {
				t.Errorf("the removal choices are %v", m[1:])
			}
		}
	}
	if n := strings.Count(s, "7|30|90|never"); n != 1 {
		t.Errorf("the command's choices appear %d times", n)
	}
}

func TestTheRecordSaysWhatReview2403Found(t *testing.T) {
	s := readNodeADR(t)
	page := nodeSection(t, s, "## 1. The node form")
	way := nodeSection(t, s, "## 3. Away, removal and the way back")
	place := nodeSection(t, s, "## 4. Placement")
	attacks := nodeSection(t, s, "## 5. Attacks")
	slices := nodeSection(t, s, "## 7. Slices")
	dq := nodeSection(t, s, "## 8. DESIGN-QUESTIONs")
	dqOf := func(n string) string {
		i := strings.Index(dq, "**DQ-N"+n+":")
		if i < 0 {
			t.Fatalf("no DQ-N%s", n)
		}
		rest := dq[i+1:]
		if j := strings.Index(rest, "\n- **DQ-N"); j >= 0 {
			rest = rest[:j]
		}
		return rest
	}
	for name, c := range map[string]struct{ in, w string }{
		// P2-1: the first step without a terminal
		"where the code is for a person with buttons": {page, "Containers, this container, Logs"},
		"a run path with no command line":             {page, "port field"},
		"N7 pins the run path with no command line":   {slices, "no command line"},
		// P2-2: Docker before 28
		"Docker 28 in the page":     {page, "28.0.0"},
		"Docker 28 in the table":    {attacks, "28.0.0"},
		"Docker 28 in DQ-N2":        {dqOf("2"), "28.0.0"},
		"Docker 28 in the doctor":   {slices, "older than 28"},
		"the new question":          {dqOf("9"), "*Recommendation:* refuse"},
		"the new question's origin": {dqOf("9"), "DQ-R2393-1"},
		// P2-3: the lockout
		"which requests count":     {page, "passed the Host, Origin and CSRF checks"},
		"the reset is the way out": {page, "the owner's way out"},
		"the lockout is in DQ-N2":  {dqOf("2"), "lockout"},
		"the reset's cost is said": {page, "deletes the password"},
		// P2-4: remove and forget
		"remove and forget":          {way, "Remove and forget"},
		"a stolen computer wants it": {way, "stolen"},
		"remove and forget in DQ-N1": {dqOf("1"), "Remove and forget"},
		"remove and forget in N5":    {slices, "Remove and forget"},
		// P3
		"the cookie goes to every program on localhost": {page, "every program on `localhost`"},
		"the Secure cookie is tested per browser":       {slices, "`__Host-`"},
		"any port":                     {page, "any port"},
		"the 421 line is rate-limited": {page, "at most one audit line"},
		"busy has one unit":            {place, "`cpu_used`"},
		"busy is never negative":       {place, "max(0,"},
		"a not-owner machine's memory": {place, "a failed start"},
		"pbkdf2 signature is verified": {dqOf("6"), "**VERIFIED** on pkg.go.dev"},
		"pbkdf2 count is not":          {dqOf("6"), "iteration count"},
	} {
		if !strings.Contains(c.in, c.w) {
			t.Errorf("%s: %q is missing", name, c.w)
		}
	}
	if strings.Contains(place, "busy = load1") || strings.Contains(place, "`load1`") {
		t.Error("busy still takes the one-minute load average against a 15-second share")
	}
	if strings.Contains(page, "(with the port)") {
		t.Error("the Host allowlist still says it checks the port")
	}
}

// NODE-2 (task #2422, D184 item 3 and D185): Docker Desktop on a Mac or a Windows computer is a node's daemon, as the named exception to the rootless rule; the record says how safe it can be made,
// what was read and when, how the node knows, what sharing such a computer means, and what the page says at the first start. P2-A and the P3s of review #2415 part 2 are taken in.

func TestTheRecordDecidesDockerDesktopAsAnExceptionAndSaysWhatWasRead(t *testing.T) {
	s := readNodeADR(t)
	dd := nodeSection(t, s, "## 9. Docker Desktop as a node")
	for name, w := range map[string]string{
		"the decision":                       "**Decided (D184 item 3, the maintainer, 29 December):**",
		"the named exception":                "**the named exception** to the rootless-daemon-only rule of ADR-042 (DQ-2, DQ-A3)",
		"Mac and Windows only":               "**Docker Desktop on Mac and Windows only: a Linux machine keeps the rootless rule.**",
		"full rights, said":                  "Cirak then holds full rights over that computer's Docker",
		"the date of the reading":            "read on 2026-12-29",
		"the ECI page":                       "https://docs.docker.com/enterprise/security/hardened-desktop/enhanced-container-isolation/",
		"the settings page":                  "https://docs.docker.com/desktop/settings-and-maintenance/settings/",
		"the Mac permissions page":           "https://docs.docker.com/desktop/setup/install/mac-permission-requirements/",
		"the Windows permissions page":       "https://docs.docker.com/desktop/setup/install/windows-permission-requirements/",
		"the images page":                    "https://docs.docker.com/desktop/use-desktop/images/",
		"ECI uses user namespaces":           "all containers leverage Linux user namespaces for stronger isolation",
		"ECI blocks the socket":              "By default, ECI blocks bind mounting the Docker Engine socket",
		"ECI is Business only":               "Business customers only",
		"ECI plan is not on its page":        "the ECI page itself names no plan",
		"Mac shared folders":                 "`/Users`, `/Volumes`, `/private`, `/tmp` and `/var/folders`",
		"Windows WSL 2 sharing":              "NOT STATED for WSL 2",
		"memory default":                     "Defaults to 50% of your host's memory",
		"WSL 2 limits":                       "WSL 2 utility VM",
		"sleep is not stated":                "the pages say nothing about the computer sleeping",
		"resource saver":                     "Resource saver",
		"original permissions":               "retain their original permissions",
		"only the filter holds it":           "**Only the filter holds the Docker socket; the node never does.**",
		"no bind of the person's folders":    "no bind mount of the computer's own folders",
		"no privileged":                      "- no `Privileged`, no `CapAdd`, no host network,",
		"no host namespaces":                 "`PidMode`, `IpcMode`, `UsernsMode` and `UTSMode`",
		"no devices":                         "no device",
		"the socket into a workspace":        "the socket itself (`/var/run/docker.sock`, the Mac's `~/.docker/run/docker.sock`) into a workspace",
		"volumes only":                       "named volumes only",
		"a broken filter, said":              "**A broken filter could**",
		"a broken node, said":                "**A broken node (without the filter) could**",
		"the setting that names it":          "`node.docker: desktop`",
		"linuxkit":                           "`-linuxkit`",
		"the name is not stated":             "the pages do not show the value `Docker Desktop` for `OperatingSystem` or `Name`",
		"what a person could fake":           "What a person could fake",
		"first start words":                  "**Docker Desktop on this computer**",
		"first start: your folders":          "It cannot reach your own folders",
		"first start: shared folders":        "Docker Desktop shares some of your folders with its virtual machine",
		"first start: sleep":                 "When this computer sleeps, agents stop and your main Cirak shows it as away.",
		"sharing needs its own yes":          "**Sharing this computer needs its own yes from its owner**",
		"the sharing sentence":               "Other people's builds and tests will run in Docker on this computer. They use its processor, memory and disk, never your folders. No agent and no login of anybody runs there. You can see what they store in Docker.",
		"never a Claude account":             "never a Claude account",
		"no guest login on a shared machine": "**build, test and running the app only; no agent; no login at all**",
		"ECI on blocks the filter":           "with ECI on, the filter's own mount of the socket is blocked",
	} {
		if !strings.Contains(dd, w) {
			t.Errorf("%s: %q is missing from section 9", name, w)
		}
	}
	dq := nodeSection(t, s, "## 8. DESIGN-QUESTIONs")
	i := strings.Index(dq, "**DQ-N4:")
	j := strings.Index(dq, "\n- **DQ-N5:")
	if i < 0 || j < i || !strings.Contains(dq[i:j], "DECIDED (D184 item 3)") {
		t.Error("DQ-N4 is not marked as decided by D184 item 3")
	}
	if strings.Contains(dq[i:j], "do not relax") {
		t.Error("DQ-N4 still recommends not to relax the daemon rule")
	}
	n8 := regexp.MustCompile(`(?m)^- \*\*N8:[^\n]*(\n  [^\n]*)*`).FindString(nodeSection(t, s, "## 7. Slices"))
	if !strings.Contains(n8, "Tests:") || !strings.Contains(n8, "Docker Desktop") {
		t.Errorf("slice N8 is missing or has no tests: %q", n8)
	}
	b, err := os.ReadFile("../../docs/adr/ADR-042-workspaces-on-several-machines.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "Docker Desktop on Mac and Windows is the named exception") {
		t.Error("ADR-042 does not point to the Docker Desktop exception")
	}
}

func TestTheRecordTakesInP2AAndTheP3sOfReview2415(t *testing.T) {
	s := readNodeADR(t)
	page := nodeSection(t, s, "## 1. The node form")
	dq := nodeSection(t, s, "## 8. DESIGN-QUESTIONs")
	for name, c := range map[string]struct{ in, w string }{
		"the port field is unverified":           {page, "**UNVERIFIED:** the pages read name a container name, a port, volumes and environment variables for Docker Desktop's run dialog and **no host-address field**"},
		"the hands-on check":                     {nodeSection(t, s, "## 7. Slices"), "starts with a hands-on check of Docker Desktop's run dialog"},
		"what the page does without a field":     {page, "refuses to serve the first password to a request whose `Host` is not loopback"},
		"DQ-N10":                                 {dq, "**DQ-N10: the no-terminal run path if Docker Desktop's dialog has no address field (C's DQ-R2393-2).**"},
		"cookie: __Host- does not isolate":       {page, "`__Host-` does **not** isolate by port"},
		"cookie: the two real choices":           {page, "a host name that only the node answers to"},
		"CSRF is not a wall against a neighbour": {page, "a neighbour on the same network fails none of the Host, Origin and CSRF checks that a browser page fails"},
		// the sentences a phrase test could not hold before (review #2415 P3-B): the whole sentence
		"refused requests never count":   {page, "a request those checks refuse (a forged Host, another page's POST) never counts toward the lockout"},
		"a stolen computer wants forget": {nodeSection(t, s, "## 3. Away, removal and the way back"), "**A stolen or lost computer wants *Remove and forget*:**"},
		"Docker 28 is not a wall":        {page, "**Docker Engine older than 28.0.0 does not keep even the `127.0.0.1:` wall:**"},
	} {
		if !strings.Contains(c.in, c.w) {
			t.Errorf("%s: %q is missing", name, c.w)
		}
	}
	if strings.Contains(page, "N2 tests `__Host-` with `Secure` on the browsers the desk names") {
		t.Error("the old claim that `__Host-` answers the leak to other programs on localhost is still there")
	}
}

// NODE-3 part 1 (task #2447, D186): no credential is ever sent to a machine; the person signs in there once, asked by the first container (ADR-038 A18); a machine is its owner's own
// at v0.1.0; using another person's machine (D176, D-Share) comes after, and runs build, test and the app only, no agent and no login. ADR-042 section 6 and 9 and DQ-3 are corrected.

func TestTheRecordsSayD186NoCredentialIsEverSentToAMachine(t *testing.T) {
	s := readNodeADR(t)
	hdr := s[:strings.Index(s, "## 1. The node form")]
	dd := nodeSection(t, s, "## 9. Docker Desktop as a node")
	for name, c := range map[string]struct{ in, w string }{
		"header: D186":                       {hdr, "**D186 (the maintainer, 29 December; it widens D185):** no **sign-in** token is ever sent to a machine"},
		"header: the key exception":          {hdr, "an API key typed in the console is passed on **in memory only** to that person's own machine, never stored or logged by Cirak, and never to a machine somebody else shares"},
		"header: asked by the container":     {hdr, "the first container asks the person to sign in on that machine"},
		"header: own machine only":           {hdr, "A machine is its owner's own at v0.1.0"},
		"header: after v0.1.0":               {hdr, "using another person's machine, D176 and the sharing screen come after v0.1.0"},
		"9.6: the table row":                 {dd, "a machine somebody else shares: **build, test and running the app only; no agent; no login at all**, after v0.1.0"},
		"9.6: DQ-SU-13 answered":             {dd, "**DQ-SU-13 of ADR-044 is answered: no**"},
		"9.6: API keys":                      {dd, "typed in the console, passed on to that machine, **not stored or logged by Cirak**"},
		"9.6: the volume of a person":        {dd, "a lasting volume of that person on that machine"},
		"9.6: Claude by Anthropic":           {dd, "the unmodified `claude` in the container finishes it"},
		"9.6: no default of the maintainer":  {dd, "The maintainer's keys are never another person's default"},
		"9.6: A18":                           {dd, "ADR-038 A18"},
		"9.5: the first container":           {dd, "This machine needs your sign-in: your main Cirak sends no sign-in token to it."},
		"9.5: the order":                     {dd, "built after N8 and A18's slice"},
		"9.6: no sign-in token":              {dd, "**Cirak sends a node no sign-in token at all**"},
		"9.6: the one key exception":         {dd, "**not stored or logged by Cirak**, in memory only, and only to that person's own machine, never to a machine somebody else shares"},
		"N8: the key frame is the exception": {nodeSection(t, s, "## 7. Slices"), "no frame to a node carries a sign-in token (a frame with a sign-in token field is refused); the one named exception is the API-key frame"},
		"DQ-N1: D187":                        {nodeSection(t, s, "## 8. DESIGN-QUESTIONs"), "Decided by D187 (29 December)"},
		"N5: D187":                           {nodeSection(t, s, "## 7. Slices"), "(decided by D187, 29 December)"},
		"9.6: the volume is written there":   {dd, "It is written into a lasting volume of that person on that machine"},
		"N8: the first container":            {nodeSection(t, s, "## 7. Slices"), "the first container on a machine with no login of the person's shows \"This machine needs your sign-in\""},
	} {
		if !strings.Contains(c.in, c.w) {
			t.Errorf("%s: %q is missing", name, c.w)
		}
	}
	if strings.Contains(dd, "the guest's login volume") || strings.Contains(dd, "Other people's agents will run") {
		t.Error("section 9.6 still has a guest's agent and a guest's login on the owner's machine")
	}
	b, err := os.ReadFile("../../docs/adr/ADR-042-workspaces-on-several-machines.md")
	if err != nil {
		t.Fatal(err)
	}
	a := string(b)
	for _, old := range []string{"no credential is ever sent to a machine", "no secrets frame beyond the one token by frame", "carries a credential", "sends a node no credential"} {
		if strings.Contains(a, old) || strings.Contains(s, old) {
			t.Errorf("the old phrase %q is still in a record", old)
		}
	}
	for name, w := range map[string]string{
		"the grant is superseded":        "**Superseded by D186 (29 December): no sign-in token is ever sent to a machine.**",
		"the key travels in memory only": "passed on in memory only, to that person's own machine, never stored or logged by Cirak and never to a machine somebody else shares",
		"Grants is superseded":           "- **Superseded by D186:** **Grants.**",
		"Revoking is superseded":         "- **Superseded by D186:** **Revoking.**",
		"M1 has no token frame":          "no secrets frame at all (D186: no sign-in token goes to a machine",
		"each person is superseded":      "- **Superseded by D186 for the storing of a token:** **Each person brings their own Claude login",
		"DQ-3 recommendation":            "*Recommendation, superseded by D186 (nobody's token is stored, so there is nothing to wait for):*",
		"no token by frame":              "the token-by-frame way below is **not built and not to be built** for a login",
		"asked from the person":          "the login is asked **from the person on that machine**",
		"section 9 is corrected":         "**Corrected by D186 (29 December):** Cirak holds no person's Claude token at all",
		"DQ-3 is answered":               "**Answered by D185 and D186:** Cirak stores no person's token, so the reading by a lawyer is not a condition of storing one",
		"a shared machine, no agent":     "a machine somebody else shares runs **build, test and the app only, no agent and no login**, after v0.1.0",
	} {
		if !strings.Contains(a, w) {
			t.Errorf("ADR-042: %s: %q is missing", name, w)
		}
	}
}
