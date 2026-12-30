package machine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// NODE-N3 (ADR-042 A2 section 4, slice N6 with N4's load frame): placement by what a machine reports, behind a setting that is off, for the owner's machines only, nothing of a login in any frame, a machine
// that is away gets nothing. Fake agents on loopback; the reports are values the test moves.

const gib = uint64(1) << 30

func goodLoad() Load {
	return Load{MemoryTotal: 16 * gib, MemoryAvailable: 8 * gib, CPUCores: 8, CPUUsed: 0.1, AgentsCPU: 0.05, AgentsMemory: gib, DiskFree: 200 * gib, Arch: "amd64", AgentsRunning: 1, Docker: "ok", Power: "mains", Accept: "always"}
}

type placeRig struct {
	*rig
	mu    sync.Mutex
	loads map[string]Load
	stops map[string]func()
}

func newPlaceRig(t *testing.T, ids ...string) *placeRig {
	t.Helper()
	pr := &placeRig{rig: newRig(t, ids...), loads: map[string]Load{}, stops: map[string]func(){}}
	for _, id := range ids {
		pr.loads[id] = goodLoad()
	}
	return pr
}

// up connects the machine with an agent that reports what the test says, every 10 ms, and waits for the first report to be seen.
func (pr *placeRig) up(id string) {
	pr.t.Helper()
	a := pr.agent(id, newFake("docker"), nil)
	a.load = func() Load { pr.mu.Lock(); defer pr.mu.Unlock(); return pr.loads[id] }
	a.loadEvery = 10 * time.Millisecond
	pr.stops[id] = pr.serve(a)
	pr.waitLoad(id, func(Load) bool { return true })
}

func (pr *placeRig) set(id string, f func(*Load)) {
	pr.t.Helper()
	pr.mu.Lock()
	l := pr.loads[id]
	f(&l)
	pr.loads[id] = l
	pr.mu.Unlock()
}

func (pr *placeRig) waitLoad(id string, ok func(Load) bool) {
	pr.t.Helper()
	for i := 0; i < 300; i++ {
		if l, seen := pr.hub.Load(id); seen && ok(l) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	pr.t.Fatalf("no report of %s that fits", id)
}

func (pr *placeRig) place(req PlaceRequest) PlaceResult {
	pr.t.Helper()
	if req.Owner == "" {
		req.Owner = "default"
	}
	return pr.hub.Place(req)
}

func TestPlacementIsOffUntilItIsSwitchedOnAndThenPlaces(t *testing.T) {
	pr := newPlaceRig(t, "mac")
	pr.up("mac")
	if got := pr.place(PlaceRequest{}); !got.Off || got.Machine != "" || got.Waiting {
		t.Fatalf("off by default: %+v", got)
	}
	pr.hub.SetPlacement(true)
	if got := pr.place(PlaceRequest{}); got.Off || got.Machine != "mac" {
		t.Fatalf("on: %+v", got)
	}
	pr.hub.SetPlacement(false)
	if got := pr.place(PlaceRequest{}); !got.Off {
		t.Fatalf("off again: %+v", got)
	}
}

func TestEveryLimitHasItsWordAndTheFirstThatFailsIsTheReason(t *testing.T) {
	type tc struct {
		name string
		load func(*Load)
		req  func(*PlaceRequest)
		want string
	}
	cases := []tc{
		{"accept never", func(l *Load) { l.Accept = "never" }, nil, WhyPaused},
		{"idle with work running", func(l *Load) { l.Accept = "idle"; l.AgentsRunning = 2 }, nil, WhyPaused},
		{"battery and only on mains", func(l *Load) { l.Power = "battery"; l.Share = &Share{OnlyOnMains: true} }, nil, WhyPaused},
		{"docker down", func(l *Load) { l.Docker = "down" }, nil, WhyDocker},
		{"docker rootful", func(l *Load) { l.Docker = "rootful_refused" }, nil, WhyDocker},
		{"arch", nil, func(r *PlaceRequest) { r.Arch = "arm64" }, WhyArch},
		{"memory", nil, func(r *PlaceRequest) { r.MemoryNeed = 9 * gib }, WhyNoRoomMemory},
		{"memory inside the share", func(l *Load) { l.Share = &Share{Memory: 4 * gib}; l.AgentsMemory = 3 * gib }, func(r *PlaceRequest) { r.MemoryNeed = 2 * gib }, WhyNoRoomMemory},
		{"disk", nil, func(r *PlaceRequest) { r.DiskNeed = 201 * gib }, WhyNoRoomDisk},
		{"the share's number of workspaces", func(l *Load) { l.Share = &Share{Workspaces: 2}; l.AgentsRunning = 2 }, nil, WhyShareFull},
		{"busy by the person's own use", func(l *Load) { l.CPUUsed = 0.95; l.AgentsCPU = 0.05 }, nil, WhyBusy},
		// the order: the first that fails is the word
		{"paused before docker", func(l *Load) { l.Accept = "never"; l.Docker = "down" }, nil, WhyPaused},
		{"docker before arch", func(l *Load) { l.Docker = "down" }, func(r *PlaceRequest) { r.Arch = "arm64" }, WhyDocker},
		{"arch before memory", nil, func(r *PlaceRequest) { r.Arch = "arm64"; r.MemoryNeed = 99 * gib }, WhyArch},
		{"memory before disk", nil, func(r *PlaceRequest) { r.MemoryNeed = 99 * gib; r.DiskNeed = 999 * gib }, WhyNoRoomMemory},
		{"disk inside the share", func(l *Load) { l.Share = &Share{Disk: 10 * gib} }, func(r *PlaceRequest) { r.DiskNeed = 20 * gib }, WhyNoRoomDisk},
		{"disk before share", func(l *Load) { l.Share = &Share{Workspaces: 1}; l.AgentsRunning = 1 }, func(r *PlaceRequest) { r.DiskNeed = 999 * gib }, WhyNoRoomDisk},
		{"share before busy", func(l *Load) { l.Share = &Share{Workspaces: 1}; l.AgentsRunning = 1; l.CPUUsed = 0.95; l.AgentsCPU = 0 }, nil, WhyShareFull},
		{"only the machines the project names", nil, func(r *PlaceRequest) { r.Only = []string{"other"} }, WhyNotAllowed},
		{"not the owner's", nil, func(r *PlaceRequest) { r.Owner = "someone-else" }, WhyNotAllowed},
		{"not allowed before paused", func(l *Load) { l.Accept = "never" }, func(r *PlaceRequest) { r.Only = []string{"other"} }, WhyNotAllowed},
	}
	for _, c := range cases {
		pr := newPlaceRig(t, "mac")
		pr.hub.SetPlacement(true)
		if c.load != nil {
			pr.set("mac", c.load)
		}
		pr.up("mac")
		if c.name == "busy by the person's own use" { // busy needs three samples in a row: they come every 10 ms
			pr.waitBusy("mac", true)
		}
		var req PlaceRequest
		if c.req != nil {
			c.req(&req)
		}
		got := pr.place(req)
		if !got.Waiting || got.Machine != "" || len(got.Why) != 1 || got.Why[0].Machine != "mac" || got.Why[0].Reason != c.want {
			t.Errorf("%s: %+v, want the word %s", c.name, got, c.want)
		}
	}
}

func (pr *placeRig) waitBusy(id string, want bool) {
	pr.t.Helper()
	for i := 0; i < 300; i++ {
		if pr.hub.isBusy(id) == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	pr.t.Fatalf("%s busy did not become %v", id, want)
}

func TestAMachineThatIsAwayOrNeverReportedGetsNothing(t *testing.T) {
	pr := newPlaceRig(t, "mac", "pc")
	pr.hub.SetPlacement(true)
	pr.up("mac")
	// pc never connected: away. mac is fine
	got := pr.place(PlaceRequest{})
	if got.Machine != "mac" {
		t.Fatalf("%+v", got)
	}
	pr.stops["mac"]() // the link ends
	pr.waitConnected("mac", false)
	got = pr.place(PlaceRequest{})
	if !got.Waiting || got.Machine != "" || len(got.Why) != 2 {
		t.Fatalf("%+v", got)
	}
	for _, w := range got.Why {
		if w.Reason != WhyAway {
			t.Errorf("%s is %s, want away", w.Machine, w.Reason)
		}
	}
	if got.RetryAfterS != 300 {
		t.Errorf("retry_after_s %d for machines that are away", got.RetryAfterS)
	}
}

func TestAWaitHasPlainWordsForEachMachineAndHoldsNothing(t *testing.T) {
	pr := newPlaceRig(t, "mac", "pc")
	pr.hub.SetPlacement(true)
	pr.set("mac", func(l *Load) { l.CPUUsed = 0.95; l.AgentsCPU = 0 })
	pr.set("pc", func(l *Load) { l.MemoryAvailable = gib })
	pr.up("mac")
	pr.up("pc")
	pr.waitBusy("mac", true)
	start := time.Now()
	got := pr.place(PlaceRequest{MemoryNeed: 4 * gib})
	if time.Since(start) > time.Second {
		t.Fatal("the call was held")
	}
	if !got.Waiting {
		t.Fatalf("%+v", got)
	}
	sort.Slice(got.Why, func(i, j int) bool { return got.Why[i].Machine < got.Why[j].Machine })
	if got.RetryAfterS != 60 {
		t.Errorf("retry_after_s %d for a busy machine", got.RetryAfterS)
	}
	want := []MachineWhy{{"mac", WhyBusy, "mac is busy"}, {"pc", WhyNoRoomMemory, "pc has no room for memory"}}
	if !reflect.DeepEqual(got.Why, want) {
		t.Fatalf("%+v", got.Why)
	}
}

func TestTheOrderIsTheProjectsCopyThenMostRoomThenName(t *testing.T) {
	pr := newPlaceRig(t, "a", "b", "c")
	pr.hub.SetPlacement(true)
	pr.set("a", func(l *Load) { l.MemoryAvailable = 4 * gib })
	pr.set("b", func(l *Load) { l.MemoryAvailable = 12 * gib })
	pr.set("c", func(l *Load) { l.MemoryAvailable = 12 * gib })
	for _, id := range []string{"a", "b", "c"} {
		pr.up(id)
	}
	if got := pr.place(PlaceRequest{}); got.Machine != "b" { // most room, tie by name
		t.Fatalf("room then name: %+v", got)
	}
	if got := pr.place(PlaceRequest{HasCopy: func(id string) bool { return id == "a" }}); got.Machine != "a" { // the copy before room
		t.Fatalf("the copy: %+v", got)
	}
	// room is what the share allows, not what the computer has
	pr.set("b", func(l *Load) { l.Share = &Share{Memory: 5 * gib}; l.AgentsMemory = 0 })
	pr.waitLoad("b", func(l Load) bool { return l.Share != nil })
	if got := pr.place(PlaceRequest{}); got.Machine != "c" {
		t.Fatalf("the share's room: %+v", got)
	}
}

func TestBusyIsTheComputersUseMinusTheAgentsOwnWithHysteresis(t *testing.T) {
	var b busyTrack
	step := func(used, agents float64) bool { return b.observe(used, agents) }
	for i := 0; i < 2; i++ { // two samples at 0.80 are not enough
		if step(0.85, 0.05) {
			t.Fatal("busy after fewer than three samples")
		}
	}
	if !step(0.85, 0.05) {
		t.Fatal("not busy at the third sample at 0.80 or more")
	}
	if !step(0.70, 0.05) { // between the two: stays
		t.Fatal("it flapped inside the band")
	}
	for i := 0; i < 3; i++ { // three samples at 0.60 or less are not enough to be free
		if !step(0.65, 0.05) {
			t.Fatal("free after fewer than four samples")
		}
	}
	for i := 0; i < 4; i++ {
		step(0.30, 0.05)
	}
	if step(0.30, 0.05) {
		t.Fatal("still busy after four samples at 0.60 or less")
	}
	// three low samples, one in the band, then low again: the count of four starts again
	var e busyTrack
	for i := 0; i < 3; i++ {
		e.observe(0.9, 0)
	}
	for i := 0; i < 3; i++ {
		e.observe(0.1, 0)
	}
	e.observe(0.7, 0)
	for i := 0; i < 3; i++ {
		if !e.observe(0.1, 0) {
			t.Fatal("free after three samples that followed one in the band")
		}
	}
	if e.observe(0.1, 0) {
		t.Fatal("still busy after four in a row")
	}
	// a sample in between starts the count again
	var c busyTrack
	for i := 0; i < 2; i++ {
		c.observe(0.9, 0)
	}
	c.observe(0.5, 0)
	if c.observe(0.9, 0) {
		t.Fatal("the count did not start again")
	}
	// the agents' own use is not the person's: two agents at full speed on a computer that is otherwise idle
	var d busyTrack
	for i := 0; i < 10; i++ {
		if d.observe(0.95, 0.95) {
			t.Fatal("the agents' own use made the machine busy")
		}
	}
	// and never negative: agents above the whole is a lie and counts as zero
	for i := 0; i < 10; i++ {
		if d.observe(0.1, 0.9) {
			t.Fatal("busy from a negative")
		}
	}
}

func TestEveryNumberOfAReportIsClampedAndTheHubKeepsOnlyTheClamped(t *testing.T) {
	l := Load{MemoryTotal: 8 * gib, MemoryAvailable: 64 * gib, CPUCores: 100000, CPUUsed: 7, AgentsCPU: -3, AgentsMemory: 99 * gib, DiskFree: 1 << 60, Arch: "amd64", AgentsRunning: 1 << 30, Docker: "ok", Power: "mains", Accept: "always",
		Share: &Share{Memory: 99 * gib, Cores: 99999, Disk: 1 << 60, Workspaces: 1 << 30}}
	c := l.clamped()
	if c.MemoryAvailable != 8*gib || c.AgentsMemory != 8*gib {
		t.Errorf("memory: %d %d", c.MemoryAvailable, c.AgentsMemory)
	}
	if c.CPUUsed != 1 || c.AgentsCPU != 0 || c.CPUCores > 1024 || c.CPUCores < 1 {
		t.Errorf("cpu: %+v", c)
	}
	if c.DiskFree > 1<<50 || c.AgentsRunning > 1000 {
		t.Errorf("disk %d running %d", c.DiskFree, c.AgentsRunning)
	}
	if c.Share == nil || c.Share.Memory != 8*gib || c.Share.Cores > c.CPUCores || c.Share.Workspaces > 1000 || c.Share.Disk > 1<<50 {
		t.Errorf("share: %+v", c.Share)
	}
	if l.MemoryAvailable != 64*gib { // the report itself is not changed
		t.Error("clamped changed its receiver")
	}
	g := goodLoad()
	if g.clamped().Share != nil || !reflect.DeepEqual(g.clamped(), g) {
		t.Errorf("a good report changed: %+v", g.clamped())
	}
	// the lie reaches the hub clamped
	pr := newPlaceRig(t, "mac")
	pr.set("mac", func(x *Load) { x.MemoryAvailable = 99 * gib; x.CPUUsed = 5 })
	pr.up("mac")
	got, _ := pr.hub.Load("mac")
	if got.MemoryAvailable != 16*gib || got.CPUUsed != 1 {
		t.Fatalf("the hub kept %+v", got)
	}
}

func TestTheLoadFrameIsClosedAndCarriesNoLogin(t *testing.T) {
	read := func(d Direction, line string) error {
		_, err := ReadFrame(bufio.NewReaderSize(strings.NewReader(line+"\n"), MaxFrame+2), d)
		return err
	}
	good, _ := json.Marshal(Frame{T: tLoad, Load: ptr(goodLoad())})
	if err := read(FromMachine, string(good)); err != nil {
		t.Fatalf("a good report: %v", err)
	}
	if err := read(FromServer, string(good)); err == nil {
		t.Error("the server sent a load frame and it was accepted")
	}
	for name, mut := range map[string]func(map[string]any){
		"a token in the report": func(m map[string]any) { m["load"].(map[string]any)["token"] = "sk-ant-x" },
		"a token beside it":     func(m map[string]any) { m["token"] = "sk-ant-x" },
		"a path":                func(m map[string]any) { m["load"].(map[string]any)["path"] = "/home" },
		"another frame's field": func(m map[string]any) { m["call"] = "list" },
		"a bad arch":            func(m map[string]any) { m["load"].(map[string]any)["arch"] = "riscv" },
		"a bad docker word":     func(m map[string]any) { m["load"].(map[string]any)["docker"] = "maybe" },
		"a bad power word":      func(m map[string]any) { m["load"].(map[string]any)["power"] = "solar" },
		"a bad accept word":     func(m map[string]any) { m["load"].(map[string]any)["accept"] = "sometimes" },
		"a negative size":       func(m map[string]any) { m["load"].(map[string]any)["disk_free"] = -1 },
		"no load":               func(m map[string]any) { delete(m, "load") },
	} {
		var m map[string]any
		_ = json.Unmarshal(good, &m)
		mut(m)
		b, _ := json.Marshal(m)
		if err := read(FromMachine, string(b)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// a heartbeat or a hello that carries a load is not a heartbeat or a hello
	for _, f := range []Frame{{T: tHeartbeat, Load: ptr(goodLoad())}, {T: tHello, Version: Version, Machine: "mac", Load: ptr(goodLoad())}} {
		if f.Validate(FromMachine) == nil {
			t.Errorf("%s with a load was accepted", f.T)
		}
	}
	// at most 1 KiB, every field of the biggest report
	big := Load{MemoryTotal: 1 << 50, MemoryAvailable: 1 << 50, CPUCores: 1024, CPUUsed: 0.123456789012345, AgentsCPU: 0.123456789012345, AgentsMemory: 1 << 50, DiskFree: 1 << 50, Arch: "amd64", AgentsRunning: 1000,
		Docker: "rootful_refused", Power: "battery", Accept: "always", Share: &Share{Memory: 1 << 50, Cores: 1024, Disk: 1 << 50, Workspaces: 1000, OnlyOnMains: true}}
	b, err := encode(Frame{T: tLoad, Load: &big})
	if err != nil || len(b) > 1024 {
		t.Fatalf("the biggest report is %d bytes (%v)", len(b), err)
	}
	// the set of fields is pinned: a field added is a decision
	var names []string
	for _, ty := range []reflect.Type{reflect.TypeOf(Load{}), reflect.TypeOf(Share{})} {
		for i := 0; i < ty.NumField(); i++ {
			names = append(names, ty.Name()+"."+strings.Split(ty.Field(i).Tag.Get("json"), ",")[0])
		}
	}
	sort.Strings(names)
	want := "Load.accept Load.agents_cpu Load.agents_memory Load.agents_running Load.arch Load.cpu_cores Load.cpu_used Load.disk_free Load.docker Load.memory_available Load.memory_total Load.power Load.share Share.cores Share.disk Share.memory Share.only_on_mains Share.workspaces"
	if strings.Join(names, " ") != want {
		t.Fatalf("the fields are %v", names)
	}
}

func ptr[T any](v T) *T { return &v }

func TestAnAgentReportsAfterTheHelloAndTheServerSendsNoLoad(t *testing.T) {
	pr := newPlaceRig(t, "mac")
	pr.up("mac")
	// the machine's reports reach the hub on the control stream and are seen as that machine's only
	l, ok := pr.hub.Load("mac")
	if !ok || l.Arch != "amd64" || l.MemoryTotal != 16*gib {
		t.Fatalf("%+v %v", l, ok)
	}
	if _, ok := pr.hub.Load("nobody"); ok {
		t.Fatal("a report of a machine that is not there")
	}
	// the report is gone with the session: a machine that comes back has none until it sends one
	pr.stops["mac"]()
	pr.waitConnected("mac", false)
	if _, ok := pr.hub.Load("mac"); ok {
		t.Fatal("the report of an ended session is still there")
	}
	_ = bytes.MinRead
	_ = context.Background
}

func TestAConnectedMachineThatHasNotReportedYetWaitsAndAnInvalidReportIsNeverSent(t *testing.T) {
	pr := newPlaceRig(t, "mac")
	pr.hub.SetPlacement(true)
	a := pr.agent("mac", newFake("docker"), nil) // no report source at all
	pr.serve(a)
	got := pr.place(PlaceRequest{})
	if !got.Waiting || len(got.Why) != 1 || got.Why[0].Reason != WhyNoReport || got.Why[0].Sentence != "mac has not reported yet" || got.RetryAfterS != 60 {
		t.Fatalf("%+v", got)
	}
	// a source that gives a word outside the set: the agent does not send it (it would close the link), and stays connected
	pr2 := newPlaceRig(t, "pc")
	pr2.set("pc", func(l *Load) { l.Docker = "maybe" })
	b := pr2.agent("pc", newFake("docker"), nil)
	b.load = func() Load { pr2.mu.Lock(); defer pr2.mu.Unlock(); return pr2.loads["pc"] }
	b.loadEvery = 10 * time.Millisecond
	pr2.serve(b)
	time.Sleep(200 * time.Millisecond)
	if !pr2.hub.Connected("pc") {
		t.Fatal("the invalid report closed the link")
	}
	if _, ok := pr2.hub.Load("pc"); ok {
		t.Fatal("an invalid report was kept")
	}
}

// FIX-2608 (R2608-A P2-1): an absent person is nobody. The zero value of the owner is not the fixed owner: it is refused, for every machine, whatever its state.
func TestAnEmptyOwnerIsRefusedForEveryMachineAndNoOtherSpellingOfTheFixedOwnerIsOffered(t *testing.T) {
	pr := newPlaceRig(t, "mac", "pc")
	pr.hub.SetPlacement(true)
	pr.up("mac") // pc is away
	got := pr.hub.Place(PlaceRequest{})
	if !got.Waiting || got.Machine != "" || len(got.Why) != 2 {
		t.Fatalf("an empty owner: %+v", got)
	}
	for _, w := range got.Why {
		if w.Reason != WhyNotAllowed {
			t.Errorf("%s: %s, want not_allowed (also for the machine that is away)", w.Machine, w.Reason)
		}
	}
	for _, o := range []string{"", " ", "DEFAULT", "elif"} {
		if got := pr.hub.Place(PlaceRequest{Owner: o}); got.Machine != "" {
			t.Errorf("owner %q was offered %q", o, got.Machine)
		}
	}
	if got := pr.hub.Place(PlaceRequest{Owner: "default"}); got.Machine != "mac" {
		t.Errorf("the fixed owner is not offered their own machine: %+v", got)
	}
}

// P3-2: the hub keeps a clamped report whether or not placement is on (one per session, nothing is done with it); P3-3: the busy count counts reports, not seconds.
func TestAReportIsKeptWhilePlacementIsOffAndNothingIsDoneWithIt(t *testing.T) {
	pr := newPlaceRig(t, "mac")
	pr.up("mac")
	if _, ok := pr.hub.Load("mac"); !ok {
		t.Fatal("the report is not kept while placement is off")
	}
	if got := pr.hub.Place(PlaceRequest{Owner: "default"}); !got.Off || got.Machine != "" || got.Waiting || len(got.Why) != 0 {
		t.Fatalf("placement is off and still answered: %+v", got)
	}
}
