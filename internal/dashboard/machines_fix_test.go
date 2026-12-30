package dashboard

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nevzatcirak/cirak/internal/machine"
)

// FIX-2578 (task #2587): the review's P3s on the machine pages.

type countingMachines struct {
	fakeMachines
	calls atomic.Int32
}

func (c *countingMachines) Machine(ctx context.Context, id string) (MachineDetail, bool, error) {
	c.calls.Add(1)
	return c.fakeMachines.Machine(ctx, id)
}

// P3-1: the dashboard checks the shape of the id itself and answers 404 without asking the source.
func TestAMachineIDOfAnotherShapeIsNotFoundAndTheSourceIsNotAsked(t *testing.T) {
	for _, p := range []string{"/machines/a/b", "/machines/A..B", "/machines/%2e%2e%2fetc", "/machines/-x", "/machines/" + strings.Repeat("a", 80)} {
		src := &countingMachines{fakeMachines: machinesFixture()}
		h := NewHandlerOptions(NullSource{}, nil, Options{Machines: src})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusNotFound || src.calls.Load() != 0 {
			t.Errorf("%s: %d, the source was asked %d times (want 404 and 0)", p, rec.Code, src.calls.Load())
		}
	}
	src := &countingMachines{fakeMachines: machinesFixture()}
	h := NewHandlerOptions(NullSource{}, nil, Options{Machines: src})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/machines/old-laptop", nil))
	if rec.Code != http.StatusOK || src.calls.Load() != 1 {
		t.Errorf("a good id: %d, asked %d", rec.Code, src.calls.Load())
	}
}

// P3-3: at most four faces in a row, at most sixteen machines.
func TestTheMachineListShowsFourFacesAndSixteenMachines(t *testing.T) {
	rows := []MachineRow{{ID: "m0", Name: "Busy one", State: "on", MemUsedGB: 1, MemForAgentGB: 8, Agents: []string{"kindi", "sinan", "hopper", "popper", "nightingale"}, NewWork: "Yes."}}
	for i := 1; i < 17; i++ {
		rows = append(rows, MachineRow{ID: "m" + strconv.Itoa(i), Name: "Machine " + strconv.Itoa(i), State: "on", NewWork: "Yes."})
	}
	code, body := getMachines(t, fakeMachines{rows: rows}, "/machines")
	if code != 200 {
		t.Fatal(code)
	}
	if n := strings.Count(body, `class="magent"`); n != 4 {
		t.Errorf("%d faces in the row of five agents, want 4", n)
	}
	if strings.Contains(body, `alt="Nightingale"`) {
		t.Error("the fifth agent's face is shown")
	}
	if n := strings.Count(body, `<a class="sname" href="/machines/m`); n != 16 {
		t.Errorf("%d machines listed of 17, want 16", n)
	}
	if strings.Contains(body, "Machine 16") {
		t.Error("the 17th machine is listed")
	}
}

// P3-4: a memory value that is not a finite number reads "Unknown", never NaN, Inf or a bar.
func TestANonFiniteMemoryValueReadsUnknown(t *testing.T) {
	for name, r := range map[string]MachineRow{
		"NaN total": {MemUsedGB: 1, MemForAgentGB: math.NaN()}, "Inf total": {MemUsedGB: 1, MemForAgentGB: math.Inf(1)},
		"NaN used": {MemUsedGB: math.NaN(), MemForAgentGB: 8}, "Inf used": {MemUsedGB: math.Inf(1), MemForAgentGB: 8}, "negative used": {MemUsedGB: -1, MemForAgentGB: 8},
	} {
		text, pct, ok := machineMem(r)
		if text != "Unknown" || ok || pct != 0 {
			t.Errorf("%s: %q %d %v, want Unknown", name, text, pct, ok)
		}
		r.ID, r.Name, r.State, r.NewWork = "m1", "M", "on", "Yes."
		_, body := getMachines(t, fakeMachines{rows: []MachineRow{r}}, "/machines")
		if strings.Contains(body, "NaN") || strings.Contains(body, "Inf") || strings.Contains(body, "<progress") {
			t.Errorf("%s: the page shows the value or a bar", name)
		}
	}
}

// P2-1 (R2578-B): the pages as the approved E-Machines and E-Machine draw them: no square in the machine page's state row, "Working now" is faces only, the held work is a coloured box,
// the chosen removal time is a filled button, and every number is a row of the same table as FIT-8's.
func TestTheMachinePagesAreDrawnAsApproved(t *testing.T) {
	_, one := getMachines(t, machinesFixture(), "/machines/old-laptop")
	if strings.Contains(one, "mstate") {
		t.Error("the machine page's state row has the table's square")
	}
	if !strings.Contains(one, `<p class="label pj-sub">Not seen for 6 days</p>`) {
		t.Error("the state row is not the plain muted line")
	}
	_, list := getMachines(t, machinesFixture(), "/machines")
	cell := list[strings.Index(list, `<span class="mfaces">`):]
	cell = cell[:strings.Index(cell, "</td>")]
	if strings.Contains(strings.ReplaceAll(cell, `alt="Kindi"`, ""), "Kindi") {
		t.Errorf("Working now shows a name beside the face: %s", cell)
	}
	if !strings.Contains(cell, `alt="Kindi"`) {
		t.Error("a face has no name for a screen reader")
	}
}

func init() {
	fit8Table = append(fit8Table,
		fit8Row{fit8Base, ".mopts li", "flex", "1 1 auto", "E-Machine: the choices share the row"},
		fit8Row{fit8Base, ".mopts li", "padding", "0 14px", "E-Machine: 0 14px"},
		fit8Row{fit8Base, ".mheld", "background", "var(--surface-low)", "E-Machine: the box #F0F4F4"},
		fit8Row{fit8Base, ".mheld", "padding", "14px var(--space-4)", "E-Machine: 14px 16px"},
		fit8Row{fit8Base, ".magent", "margin-left", "-8px", "E-Machines: faces overlap by 8px"},
		fit8Row{fit8Base, ".magent", "border", "2px solid var(--bg)", "E-Machines: a 2px ring"},
		fit8Row{fit8Base, ".mbar", "height", "12px", "E-Machines: the bar is 12px"},
		fit8Row{fit8Desk, "main.machines", "max-width", "calc(1184px + 2 * var(--side))", "E-Machines: content at most 1184px with 48px edges"},
	)
}

// The memory bar is drawn in the primary colour in both engines' pseudo-elements (a default would be green).
func TestTheMemoryBarIsPrimaryInBothEngines(t *testing.T) {
	css := v3CSS(t)
	for _, w := range []string{".mbar::-webkit-progress-value { background: var(--primary); }", ".mbar::-moz-progress-bar { background: var(--primary); }"} {
		if !strings.Contains(css, w) {
			t.Errorf("stylesheet lacks %q", w)
		}
	}
}

// The dashboard's copy of the id pattern says what the registry says, on a corpus of good and bad ids.
func TestTheMachineIDPatternIsTheRegistrys(t *testing.T) {
	for _, id := range []string{"server", "office-pc", "a", "0", "m1", "a-b", "-x", "A", "A..B", "a/b", "a b", "", "%2e%2e", "a.b", "a_b", strings.Repeat("a", 32), strings.Repeat("a", 33), "é", "a\n"} {
		if validMachineID(id) != machine.ValidMachineID(id) {
			t.Errorf("%q: dashboard %v, registry %v", id, validMachineID(id), machine.ValidMachineID(id))
		}
	}
}
