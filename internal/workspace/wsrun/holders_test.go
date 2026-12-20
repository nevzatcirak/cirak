package wsrun

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/workspace/wsagent"
)

type noProcs struct{}

func (noProcs) PIDs() ([]int, error)          { return nil, nil }
func (noProcs) Owner(int) (uint32, error)     { return 0, nil }
func (noProcs) Exe(int) (string, error)       { return "", nil }
func (noProcs) Cwd(int) (string, error)       { return "", nil }
func (noProcs) Cmdline(int) ([]string, error) { return nil, nil }
func (noProcs) Comm(int) (string, error)      { return "", nil }

// ADR-038 A1 AG1: `cirak-ws-run holders <dir> <nonce>` is the workspace agent's answer to the Bridge's holder question.
func TestTheWrapperAnswersTheHolderQuestionOnlyWithAnAgent(t *testing.T) {
	const nonce = "00112233445566778899aabbccddeeff"
	var out, errb bytes.Buffer
	if code := Run([]string{"holders", "/work", nonce}, Options{Stdout: &out, Stderr: &errb}); code != 125 || out.Len() != 0 {
		t.Fatalf("no agent: exit %d, out %q", code, out.String())
	}
	ag := &wsagent.Agent{Scan: claudecode.HolderScan{FS: noProcs{}, UID: 1000, Families: []string{"/opt/cirak/bin"}}, Self: 1, Now: time.Now}
	out.Reset()
	if code := Run([]string{"holders", "/work", nonce}, Options{Stdout: &out, Agent: ag}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	var a wsagent.Answer
	if err := json.Unmarshal(out.Bytes(), &a); err != nil || a.Verdict != wsagent.VerdictNone || a.Nonce != nonce || a.Dir != "/work" {
		t.Fatalf("answer %q: %v", out.String(), err)
	}
	out.Reset()
	if code := Run([]string{"holders", "work", nonce}, Options{Stdout: &out, Agent: ag}); code != 125 || out.Len() != 0 {
		t.Fatalf("bad question: exit %d, out %q", code, out.String())
	}
}
