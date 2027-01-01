package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// CI-TIME (#3079): three tests wait for a rootless daemon that never comes up, and the script waits 20 s (40 questions, 0.5 s apart) in each world: 60 s of a package that runs into the 10 minute
// limit of `go test`. The two settings are taken from the environment like the script's other values; the DEFAULT (what a person's run does) stays 40 x 0.5 s, a value that is not a plain number is
// not used, and the loop reads the settings.

// waitSettings runs the script's own lines that fix WAIT_TRIES and WAIT_STEP with the given environment and returns what they end as.
func waitSettings(t *testing.T, env ...string) (tries, step string) {
	t.Helper()
	b, err := os.ReadFile(scriptPath(t))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, "WAIT_TRIES=${WAIT_TRIES:-")
	j := strings.Index(src, "case $WAIT_STEP in")
	if i < 0 || j < i {
		t.Fatal("the script does not fix WAIT_TRIES and WAIT_STEP")
	}
	k := strings.Index(src[j:], "\n")
	lines := src[i : j+k]
	cmd := exec.Command("bash", "-c", lines+"\nprintf '%s %s' \"$WAIT_TRIES\" \"$WAIT_STEP\"")
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	f := strings.Fields(string(out))
	if len(f) != 2 {
		t.Fatalf("the lines answered %q", out)
	}
	return f[0], f[1]
}

func TestHostScriptWaitsFortyTimesHalfASecondUnlessToldOtherwiseAndRefusesValuesThatAreNotNumbers(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		env        []string
		tries, stp string
	}{
		{nil, "40", "0.5"}, // a person's run
		{[]string{"WAIT_TRIES=3", "WAIT_STEP=0.01"}, "3", "0.01"}, // a test's
		{[]string{"WAIT_TRIES=0", "WAIT_STEP=0"}, "0", "0"},
		{[]string{"WAIT_TRIES=abc", "WAIT_STEP=abc"}, "40", "0.5"},
		{[]string{"WAIT_TRIES=-1", "WAIT_STEP=-1"}, "40", "0.5"},
		{[]string{"WAIT_TRIES=007", "WAIT_STEP=1.2.3"}, "40", "0.5"},
		{[]string{"WAIT_TRIES=401", "WAIT_STEP=."}, "40", "0.5"},
		{[]string{"WAIT_TRIES=400", "WAIT_STEP=2"}, "400", "2"},
		{[]string{"WAIT_TRIES=", "WAIT_STEP="}, "40", "0.5"},
		{[]string{"WAIT_TRIES=3;touch /tmp/x", "WAIT_STEP=$(id)"}, "40", "0.5"},
	} {
		if tries, stp := waitSettings(t, tc.env...); tries != tc.tries || stp != tc.stp {
			t.Errorf("%v: %s x %s, want %s x %s", tc.env, tries, stp, tc.tries, tc.stp)
		}
	}
	b, err := os.ReadFile(scriptPath(t))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `for i in $(seq 1 "$WAIT_TRIES"); do daemon_up && break; sleep "$WAIT_STEP"; done`) {
		t.Error("the wait after the start does not use the two settings")
	}
}

func TestHostScriptThatFindsNoDaemonEndsInSecondsWhenTheWaitIsShort(t *testing.T) {
	t.Parallel()
	h := newHostWorld(t)
	h.setenv("STUB_DAEMON_NO_START=1")
	start := time.Now()
	out, code := h.run("apply")
	if code == 0 || !strings.Contains(out, "did not come up") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if d := time.Since(start); d > 15*time.Second {
		t.Errorf("the run took %v with a wait of 3 x 10 ms: the settings are not used", d)
	}
	h.assertSafe()
}
