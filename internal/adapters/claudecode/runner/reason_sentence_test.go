package runner

import (
	"errors"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/reasontext"
)

// LIVE-1 (task #2120): a send_prompt whose workspace could not be started (START-23: Manager.Prompt starts a stopped one) told the closed word only. It is told in its sentence now.
func TestAStartRefusalIsToldInItsPlainSentence(t *testing.T) {
	for word, want := range map[string]string{
		"workspace_host_full":    "workspace.host_memory_mib",
		"workspace_disk_full":    "workspace.host_disk_gib",
		"workspace_quota":        "max_workspaces",
		"workspace_storage":      "free space",
		"workspace_unavailable":  "cirak doctor",
		"workspace_session_held": "Close that claude",
	} {
		if got := StartRefusalText(word); !strings.HasPrefix(got, word+": ") || !strings.Contains(got, want) {
			t.Errorf("%s: %q", word, got)
		}
	}
	if got := StartRefusalText("a_word_with_no_sentence"); got != "a_word_with_no_sentence" {
		t.Errorf("a closed word without a sentence: %q", got)
	}
}

type refusedHostFull struct{ d *reasontext.Detail }

func (e refusedHostFull) Error() string                          { return "refused workspace_host_full" }
func (e refusedHostFull) StartRefusedWord() string               { return "workspace_host_full" }
func (e refusedHostFull) StartRefusedDetail() *reasontext.Detail { return e.d }

// A run, and a create, the spawner refuses for the host's memory say the numbers and the running workspaces the refusal carries.
func TestARunAndACreateRefusedForTheHostsMemorySayTheNumbers(t *testing.T) {
	d := &reasontext.Detail{Used: 4096, Own: 1536, Bound: 5000, Names: []string{"cirak/main"}}
	h, _, w := wsHarness(t, nil)
	fakeRights(h, "work")
	w.wsSession(t, "sub", rootUUID)
	h.sp.failure = refusedHostFull{d}
	x, _, err := h.send(rootUUID, "a prompt", "key-hostfull-000001")
	if err != nil {
		t.Fatalf("the send itself was refused: %v", err)
	}
	y := h.wait(x.ID)
	for _, want := range []string{"workspace_host_full: ", "come to 4096 MiB", "Running now: cirak/main", "stop a workspace"} {
		if y.State != "failed" || !strings.Contains(y.Error, want) {
			t.Errorf("the refused run lacks %q: %q %q", want, y.State, y.Error)
		}
	}
	c := newCreateHarness(t, newUUID1, newUUID2)
	c.sp.failure = refusedHostFull{d}
	o := await(t, c.start(c.w.root))
	if o.err == nil || !strings.Contains(o.err.Error(), "bound of 5000 MiB") || !strings.Contains(o.err.Error(), "No session was made") || o.res.Started {
		t.Errorf("the create: %v %+v", o.err, o.res)
	}
}

type preflightHostFull struct{ refusedHostFull }

// preflightText (the container check of a send to a stopped workspace, START-23) tells the sentence with its numbers too.
func TestThePreflightRefusalSaysTheSentenceWithItsNumbers(t *testing.T) {
	got := preflightText(preflightHostFull{refusedHostFull{&reasontext.Detail{Used: 1, Own: 2, Bound: 2}}})
	if !strings.Contains(got, "come to 1 MiB, this one needs 2 MiB") {
		t.Errorf("%q", got)
	}
	if got := preflightText(errors.New("x")); got != "the wrapper failed validation" {
		t.Errorf("another error: %q", got)
	}
}
