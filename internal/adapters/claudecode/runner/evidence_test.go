package runner

import (
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// ADR-041 T4: the runner writes the start evidence of a run on its turn_end, on success as well as on a refusal.
func TestRunnerStoresTheStartEvidenceOnASuccessfulRun(t *testing.T) {
	h := newHarness(t, nil)
	x := h.mustSend(1, "go", "key-0001-evd1")
	c := h.next(1)
	c.emit(h.initLine(1))
	c.emit(h.resultLine(1, nil))
	c.finish(Exit{Code: 0})
	h.wait(x.ID)
	rs, err := h.hist.Read(uuidN(1))
	if err != nil {
		t.Fatal(err)
	}
	var end *claudecode.Record
	for i := range rs.Records {
		if rs.Records[i].Kind == claudecode.KindTurnEnd {
			end = &rs.Records[i]
		}
	}
	if end == nil || end.Evidence == nil {
		t.Fatalf("no start evidence on the turn_end of a successful run: %+v", end)
	}
	e := end.Evidence
	if !e.OK || !e.ModeOK || !e.LoginOK || !e.ListsKnown || e.Plugins != 0 || e.MCP != 0 || e.Tools != 3 || !e.ToolsOK || e.Login != "none" {
		t.Fatalf("evidence %+v", *e)
	}
}
