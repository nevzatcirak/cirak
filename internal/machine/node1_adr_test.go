package machine

import (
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
	if len(qs) < 7 {
		t.Fatalf("%d questions, want at least 7", len(qs))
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
	if len(sl) < 7 {
		t.Fatalf("%d slices, want at least 7", len(sl))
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
