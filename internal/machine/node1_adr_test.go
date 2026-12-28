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
	if len(qs) != 9 {
		t.Fatalf("%d questions, want exactly DQ-N1 to DQ-N9", len(qs))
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
	if len(sl) != 8 {
		t.Fatalf("%d slices, want exactly N0 to N7", len(sl))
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
