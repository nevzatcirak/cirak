package dashboard

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// CONSOLE-MACHINES: the pages of a person's own machines, on invented data, read from a source the second-machine slice fills.

type fakeMachines struct {
	rows []MachineRow
	one  map[string]MachineDetail
	err  error
}

func (f fakeMachines) Machines(context.Context) ([]MachineRow, error) { return f.rows, f.err }
func (f fakeMachines) Machine(_ context.Context, id string) (MachineDetail, bool, error) {
	m, ok := f.one[id]
	return m, ok, f.err
}

func machinesFixture() fakeMachines {
	rows := []MachineRow{
		{ID: "server", Name: "The server", OS: "Linux", Cores: 4, State: "on", MemUsedGB: 5.5, MemForAgentGB: 8, Agents: []string{"kindi"}, NewWork: "Yes, one more agent fits"},
		{ID: "office-pc", Name: "Office PC", OS: "Linux", Cores: 4, CoresTotal: 16, State: "on", MemUsedGB: 3, MemForAgentGB: 8, Agents: []string{"hopper"}, NewWork: "Yes, first choice for payments-api"},
		{ID: "macbook", Name: "MacBook", OS: "Mac", Cores: 4, CoresTotal: 10, State: "busy", MemUsedGB: 2, MemForAgentGB: 8, Agents: []string{"popper"}, NewWork: "No, it is busy. Its agent goes on."},
		{ID: "old-laptop", Name: "Old laptop", OS: "Linux", Cores: 2, State: "away", AwayDays: 6, RemoveInDays: 24, NewWork: "No."},
	}
	old := MachineDetail{MachineRow: rows[3], RemoveAfterDays: 30, Held: []MachineHeld{{Agent: "popper", Files: 2}}}
	return fakeMachines{rows: rows, one: map[string]MachineDetail{"old-laptop": old, "server": {MachineRow: rows[0]}}}
}

func getMachines(t *testing.T, src MachinesSource, path string) (int, string) {
	t.Helper()
	h := NewHandlerOptions(NullSource{}, nil, Options{Machines: src})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Code, rec.Body.String()
}

func TestMachinesAreHiddenUntilASourceTellsThem(t *testing.T) {
	for _, p := range []string{"/machines", "/machines/server"} {
		if code, _ := getMachines(t, nil, p); code != http.StatusNotFound {
			t.Errorf("%s without a source = %d, want 404", p, code)
		}
	}
	if _, body := getMachines(t, nil, "/settings"); strings.Contains(body, "Machines") {
		t.Error("Settings names Machines without a source")
	}
	if _, body := getMachines(t, machinesFixture(), "/settings"); !strings.Contains(body, `href="/machines"`) || !strings.Contains(body, "4 machines") {
		t.Errorf("Settings has no Machines row with the count: %s", body)
	}
	for _, p := range []string{"/", "/projects", "/history"} {
		if _, body := getMachines(t, machinesFixture(), p); strings.Contains(body, `href="/machines"`) {
			t.Errorf("%s has a Machines item in the menu: the way in is Settings", p)
		}
	}
}

func TestTheMachinesListSaysWhatEMachinesSays(t *testing.T) {
	code, body := getMachines(t, machinesFixture(), "/machines")
	if code != http.StatusOK {
		t.Fatalf("code %d", code)
	}
	for _, w := range []string{
		"New work goes to the machine that has room and already knows the project.",
		"The server", "Linux, 4 cores", "Linux, 4 of 16 cores", "Mac, 4 of 10 cores", "Linux, 2 cores",
		">On<", ">Busy<", "Not seen for 6 days", "5.5 of 8 GB", "3 of 8 GB", "2 of 8 GB", "Unknown",
		"Yes, one more agent fits", "No, it is busy. Its agent goes on.", "No. Removed in 24 days if it stays away.",
		"Machine</th>", "Memory for agents", "Working now", "New work",
		"A removed machine can come back: it asks again, and works after your yes. Files that were not published stay on that computer until its owner deletes them.",
		`href="/machines/old-laptop"`, `src="/faces/kindi.svg"`, `<progress`,
	} {
		if !strings.Contains(body, w) {
			t.Errorf("the list does not say %q", w)
		}
	}
	for _, w := range []string{"<button", "<form", "Add a machine", ">Remove<", ">Keep it<"} {
		if strings.Contains(body, w) {
			t.Errorf("the list has %q: the writes are not here yet", w)
		}
	}
	if !strings.Contains(body, `aria-current="page"`) || !strings.Contains(body, `href="/settings" aria-current="page"`) {
		t.Error("Settings is the current place of the Machines pages")
	}
}

func TestOneMachineSaysWhenItIsRemovedAndWhatStaysOnIt(t *testing.T) {
	code, body := getMachines(t, machinesFixture(), "/machines/old-laptop")
	if code != http.StatusOK {
		t.Fatalf("code %d", code)
	}
	for _, w := range []string{
		"Old laptop", "Not seen for 6 days", "Remove it when it stays away for", "7 days", "30 days", "90 days", "Never",
		`<li class="btn btn--primary" aria-current="true">30 days</li>`, `<li class="btn">7 days</li>`, `<section class="mheld"><strong>One agent has work there</strong>`, "In 24 days. You are told a week before.",
		"Memory for agents", "Unknown", "Processor", "Linux, 2 cores",
		"One agent has work there", "Popper changed 2 files that are not published. They stay on that computer, also after it is removed.",
		`<a href="/machines">Machines</a>`,
	} {
		if !strings.Contains(body, w) {
			t.Errorf("the page does not say %q", w)
		}
	}
	if code, _ := getMachines(t, machinesFixture(), "/machines/nobody"); code != http.StatusNotFound {
		t.Errorf("an unknown machine = %d, want 404", code)
	}
	if _, body := getMachines(t, machinesFixture(), "/machines/server"); strings.Contains(body, "has work there") || strings.Contains(body, "You are told") {
		t.Error("a machine with no held work and no removal date says neither")
	}
}

func TestAMachineNameIsTextAndAFailedReadChangesNothing(t *testing.T) {
	f := machinesFixture()
	f.rows[0].Name = `<script>alert(1)</script>`
	if _, body := getMachines(t, f, "/machines"); strings.Contains(body, "<script>alert") {
		t.Error("a machine's name is written as markup")
	}
	code, body := getMachines(t, fakeMachines{err: errors.New("x")}, "/machines")
	if code != http.StatusServiceUnavailable || !strings.Contains(body, "could not be read just now. Nothing was changed.") {
		t.Errorf("a failed read: %d", code)
	}
	if _, body := getMachines(t, fakeMachines{err: errors.New("x")}, "/settings"); !strings.Contains(body, "Could not be read just now") {
		t.Error("Settings says a state nobody read")
	}
}

func TestOnlyAMachineThatStaysAwayHasARemovalDateAndOnlyChangedFilesStay(t *testing.T) {
	f := machinesFixture()
	f.rows[0].RemoveInDays = 9 // a machine that is on: the date means nothing
	f.rows[1].MemUsedGB = 12   // above what agents may use: the bar stops at the end
	_, body := getMachines(t, f, "/machines")
	if strings.Contains(body, "Removed in 9") {
		t.Error("a machine that is on has a removal date")
	}
	if !strings.Contains(body, `value="100"`) || strings.Contains(body, `value="150"`) {
		t.Error("the memory bar does not stop at 100")
	}
	d := f.one["server"]
	d.Held = []MachineHeld{{Agent: "popper", Files: 0}}
	d.RemoveInDays = 9
	f.one["server"] = d
	_, one := getMachines(t, f, "/machines/server")
	if strings.Contains(one, "has work there") || strings.Contains(one, "changed 0 files") || strings.Contains(one, "In 9 days") {
		t.Error("the page of a machine that is on speaks of removal, or of work that is not there")
	}
}
