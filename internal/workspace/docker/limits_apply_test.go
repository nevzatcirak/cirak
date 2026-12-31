package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// LIMITS-2 (ADR-022 A2 5.2): a limit changed in place. Raising is applied at once, lowering memory only to a container that is not running, the sum is checked before a raise of a running
// workspace, the update's body is closed, and the record is written only after the daemon answered.

var base = workspace.Limits{MemoryMiB: 4096, CPUs: 2, PIDs: 1024, DiskGiB: 20} // the template's own values in the rig

func limRig(t *testing.T, want *workspace.Limits, mod func(*Config)) *rig {
	t.Helper()
	r := newRig(t, func(c *Config) {
		c.CheckRoot = func(context.Context, string) error { return nil }
		c.WantedLimits = func(context.Context, workspace.Record) (workspace.Limits, bool) {
			if want == nil || want.IsZero() {
				return workspace.Limits{}, false
			}
			return *want, true
		}
		if mod != nil {
			mod(c)
		}
	})
	if _, err := r.p.Create(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	return r
}

func hostNow(t *testing.T, r *rig) (mem, swap, cpus, pids float64) {
	t.Helper()
	h := hostOf(t, r)
	return h["Memory"].(float64), h["MemorySwap"].(float64), h["NanoCpus"].(float64), h["PidsLimit"].(float64)
}

func updates(r *rig) []string {
	var out []string
	for _, q := range r.d.Requests() {
		if strings.HasSuffix(q.Path, "/update") {
			out = append(out, string(q.Body))
		}
	}
	return out
}

const miB = float64(1 << 20)

func TestARaiseOfARunningWorkspaceIsAppliedAtOnceAndRecordedAfterTheDaemonAnswered(t *testing.T) {
	ctx := context.Background()
	want := base
	r := limRig(t, &want, nil)
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	want = workspace.Limits{MemoryMiB: 6144, CPUs: 4, PIDs: 2048, DiskGiB: 30}
	eff, err := r.p.ApplyWanted(ctx, wsA)
	if err != nil || eff != LimitsApplied {
		t.Fatalf("%v %v", eff, err)
	}
	mem, swap, cpus, pids := hostNow(t, r)
	if mem != 6144*miB || swap != mem || cpus != 4e9 || pids != 2048 {
		t.Errorf("the container: %v %v %v %v", mem, swap, cpus, pids)
	}
	if got := r.st.recs[wsA].Limits; got != want {
		t.Errorf("the record: %+v", got)
	}
	us := updates(r)
	if len(us) != 1 || us[0] != fmt.Sprintf(`{"Memory":%d,"MemorySwap":%d,"NanoCpus":4000000000,"PidsLimit":2048}`, int64(6144)<<20, int64(6144)<<20) {
		t.Errorf("the update bodies: %q", us)
	}
}

func TestALoweringOfMemoryWaitsForAContainerThatRunsAndIsAppliedAtItsNextStart(t *testing.T) {
	ctx := context.Background()
	want := base
	r := limRig(t, &want, nil)
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	want = workspace.Limits{MemoryMiB: 2048, CPUs: 1, PIDs: 256, DiskGiB: 20}
	eff, err := r.p.ApplyWanted(ctx, wsA)
	if err != nil || eff != LimitsWaits {
		t.Fatalf("%v %v", eff, err)
	}
	mem, swap, cpus, pids := hostNow(t, r)
	if mem != 4096*miB || swap != mem || cpus != 1e9 || pids != 256 { // CPUs and processes slow and do not kill: at once; the memory waits
		t.Errorf("the running container: %v %v %v %v", mem, swap, cpus, pids)
	}
	if got := r.st.recs[wsA].Limits; got != (workspace.Limits{MemoryMiB: 4096, CPUs: 1, PIDs: 256, DiskGiB: 20}) {
		t.Errorf("the record says what is applied: %+v", got)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	mem, swap, cpus, pids = hostNow(t, r)
	if mem != 2048*miB || swap != mem || cpus != 1e9 || pids != 256 {
		t.Errorf("after the next start: %v %v %v %v", mem, swap, cpus, pids)
	}
	if got := r.st.recs[wsA].Limits; got != want {
		t.Errorf("the record after the start: %+v", got)
	}
}

func TestAStoppedContainerTakesALoweringAtOnce(t *testing.T) {
	ctx := context.Background()
	want := base
	r := limRig(t, &want, nil)
	want.MemoryMiB = 1024
	eff, err := r.p.ApplyWanted(ctx, wsA)
	if err != nil || eff != LimitsApplied {
		t.Fatalf("%v %v", eff, err)
	}
	if mem, swap, _, _ := hostNow(t, r); mem != 1024*miB || swap != mem {
		t.Errorf("memory %v swap %v", mem, swap)
	}
}

func TestARaiseOfARunningWorkspaceOverTheHostSumIsRefusedBeforeAnythingIsSent(t *testing.T) {
	ctx := context.Background()
	want := base
	r := limRig(t, &want, func(c *Config) { c.HostMemoryMiB = 5000 })
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	want.MemoryMiB = 5001
	if _, err := r.p.ApplyWanted(ctx, wsA); !isHostFull(err) {
		t.Fatalf("%v", err)
	}
	if n := len(updates(r)); n != 0 {
		t.Errorf("%d updates sent", n)
	}
	if got := r.st.recs[wsA].Limits.MemoryMiB; got != 4096 {
		t.Errorf("the record %d", got)
	}
	want.MemoryMiB = 5000 // exactly the bound is allowed
	if eff, err := r.p.ApplyWanted(ctx, wsA); err != nil || eff != LimitsApplied {
		t.Errorf("%v %v", eff, err)
	}
	// the reservation of the refused attempt was given back: another workspace's lowering and a later raise still work
	want.MemoryMiB = 4096
	if _, err := r.p.ApplyWanted(ctx, wsA); err != nil {
		t.Errorf("%v", err)
	}
}

func TestADaemonThatRefusesTheUpdateLeavesTheRecordAsItWas(t *testing.T) {
	ctx := context.Background()
	want := base
	r := limRig(t, &want, nil)
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	r.d.UpdateStatus = 500
	want.MemoryMiB = 8192
	if _, err := r.p.ApplyWanted(ctx, wsA); err == nil {
		t.Fatal("a refused update was reported as done")
	}
	if got := r.st.recs[wsA].Limits; got != base {
		t.Errorf("the record was written before the daemon answered: %+v", got)
	}
	if mem, _, _, _ := hostNow(t, r); mem != 4096*miB {
		t.Errorf("memory %v", mem)
	}
	r.d.UpdateStatus = 0
	if eff, err := r.p.ApplyWanted(ctx, wsA); err != nil || eff != LimitsApplied {
		t.Errorf("the retry: %v %v", eff, err)
	}
}

func TestAStartThatCannotApplyItsWantedLimitsDoesNotStart(t *testing.T) {
	ctx := context.Background()
	want := base
	r := limRig(t, &want, nil)
	want.MemoryMiB = 2048
	r.d.UpdateStatus = 500
	if err := r.p.Start(ctx, wsA); err == nil {
		t.Fatal("started with limits that were not applied")
	}
	if r.d.Running(ContainerName(wsA)) {
		t.Error("the container runs")
	}
}

func TestOnAHostWithoutSwapAccountingTheUpdateSendsMinusOne(t *testing.T) {
	ctx := context.Background()
	want := base
	r := limRig(t, &want, nil)
	r.d.NoSwapLimit = true
	r.p.mu.Lock()
	r.p.ok = false
	r.p.mu.Unlock()
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	want.MemoryMiB = 6144
	if _, err := r.p.ApplyWanted(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	us := updates(r)
	if len(us) != 1 || !strings.Contains(us[0], `"MemorySwap":-1`) {
		t.Errorf("%q", us)
	}
	if _, swap, _, _ := hostNow(t, r); swap != -1 {
		t.Errorf("swap %v", swap)
	}
}

func TestAContainerThatCarriesOtherLimitsThanItsRecordIsBroughtBackToTheWantedOnes(t *testing.T) {
	ctx := context.Background()
	want := base
	r := limRig(t, &want, nil)
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	hostOf(t, r)["Memory"] = float64(2048) * miB // a crash between the daemon's answer and the record, or anyone's change
	hostOf(t, r)["MemorySwap"] = float64(2048) * miB
	if eff, err := r.p.ApplyWanted(ctx, wsA); err != nil || eff != LimitsApplied {
		t.Fatalf("%v %v", eff, err)
	}
	if mem, _, _, _ := hostNow(t, r); mem != 4096*miB {
		t.Errorf("memory %v", mem)
	}
}

func TestNothingWantedOrNothingChangedSendsNothing(t *testing.T) {
	ctx := context.Background()
	for _, w := range []*workspace.Limits{nil, {}, func() *workspace.Limits { b := base; return &b }()} {
		r := limRig(t, w, nil)
		if err := r.p.Start(ctx, wsA); err != nil {
			t.Fatal(err)
		}
		if eff, err := r.p.ApplyWanted(ctx, wsA); err != nil || eff != LimitsSame || len(updates(r)) != 0 {
			t.Errorf("%v: %v %v %q", w, eff, err, updates(r))
		}
	}
	r := limRig(t, &workspace.Limits{MemoryMiB: 4096, CPUs: 2, PIDs: 1024, DiskGiB: 40}, nil) // only the disk's number differs: the record, no update call
	if eff, err := r.p.ApplyWanted(ctx, wsA); err != nil || eff != LimitsApplied || len(updates(r)) != 0 || r.st.recs[wsA].Limits.DiskGiB != 40 {
		t.Errorf("disk only: %v %v %q %+v", eff, err, updates(r), r.st.recs[wsA].Limits)
	}
}

func TestTheUseOfARunningWorkspaceIsReadFromTheOneShotStatsAndNotWhenItIsStopped(t *testing.T) {
	ctx := context.Background()
	r := limRig(t, nil, nil)
	if _, ok, err := r.p.Usage(ctx, wsA); ok || err != nil {
		t.Fatalf("a stopped workspace: %v %v", ok, err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	r.d.StatsMemBytes, r.d.StatsPids = 812<<20, 37
	u, ok, err := r.p.Usage(ctx, wsA)
	if err != nil || !ok || u != (Usage{MemoryMiB: 812 + 1 - 1, PIDs: 37}) { // the fake adds 1 MiB of cache to the usage and reports it as inactive_file
		t.Fatalf("%+v %v %v", u, ok, err)
	}
	r.d.StatsStatus = 500
	if _, _, err := r.p.Usage(ctx, wsA); err == nil {
		t.Error("a failed sample is no use")
	}
}

func TestTheUpdateBodyIsClosed(t *testing.T) {
	good := `{"Memory":4294967296,"MemorySwap":4294967296,"NanoCpus":2000000000,"PidsLimit":1024}`
	if !updateBodyOK([]byte(good)) {
		t.Fatal("a good body is refused")
	}
	for name, b := range map[string]string{
		"empty": ``, "an array": `[]`, "no swap": `{"Memory":4294967296,"NanoCpus":2000000000,"PidsLimit":1024}`, "no pids": `{"Memory":4294967296,"MemorySwap":4294967296,"NanoCpus":2000000000}`,
		"an extra key":         `{"Memory":4294967296,"MemorySwap":4294967296,"NanoCpus":2000000000,"PidsLimit":1024,"CpuShares":2}`,
		"a restart policy":     `{"Memory":4294967296,"MemorySwap":4294967296,"NanoCpus":2000000000,"PidsLimit":1024,"RestartPolicy":{"Name":"always"}}`,
		"memory 0 (unlimited)": `{"Memory":0,"MemorySwap":0,"NanoCpus":2000000000,"PidsLimit":1024}`, "memory over 32 GiB": `{"Memory":34359738369,"MemorySwap":34359738369,"NanoCpus":2000000000,"PidsLimit":1024}`,
		"swap above memory": `{"Memory":4294967296,"MemorySwap":8589934592,"NanoCpus":2000000000,"PidsLimit":1024}`, "swap below memory": `{"Memory":4294967296,"MemorySwap":1,"NanoCpus":2000000000,"PidsLimit":1024}`,
		"cpus 0": `{"Memory":4294967296,"MemorySwap":4294967296,"NanoCpus":0,"PidsLimit":1024}`, "cpus 9": `{"Memory":4294967296,"MemorySwap":4294967296,"NanoCpus":9000000000,"PidsLimit":1024}`,
		"half a cpu": `{"Memory":4294967296,"MemorySwap":4294967296,"NanoCpus":1500000000,"PidsLimit":1024}`, "pids unlimited": `{"Memory":4294967296,"MemorySwap":4294967296,"NanoCpus":2000000000,"PidsLimit":-1}`,
		"pids 0": `{"Memory":4294967296,"MemorySwap":4294967296,"NanoCpus":2000000000,"PidsLimit":0}`, "pids 4097": `{"Memory":4294967296,"MemorySwap":4294967296,"NanoCpus":2000000000,"PidsLimit":4097}`,
		"a fraction": `{"Memory":4294967296.5,"MemorySwap":4294967296,"NanoCpus":2000000000,"PidsLimit":1024}`, "a string": `{"Memory":"4294967296","MemorySwap":4294967296,"NanoCpus":2000000000,"PidsLimit":1024}`,
		"trailing": good + `{}`, "a duplicate is another key's problem": `{"Memory":1,"Memory":2}`,
	} {
		if updateBodyOK([]byte(b)) {
			t.Errorf("%s: %s accepted", name, b)
		}
	}
	if !updateBodyOK([]byte(`{"Memory":4294967296,"MemorySwap":-1,"NanoCpus":8000000000,"PidsLimit":4096}`)) {
		t.Error("no swap accounting (-1) and the maximum values are refused")
	}
	var u UpdateBody
	if err := json.Unmarshal([]byte(good), &u); err != nil || u != (UpdateBody{Memory: 4 << 30, MemorySwap: 4 << 30, NanoCpus: 2e9, PidsLimit: 1024}) {
		t.Errorf("%+v %v", u, err)
	}
}

func TestTheEngineRefusesABadUpdateBodyOrQueryBeforeAnythingIsSent(t *testing.T) {
	ctx := context.Background()
	r := limRig(t, nil, nil)
	before := r.p.eng.Refused()
	defer func() { r.refusedWant = r.p.eng.Refused() }() // the refusals below are the point of this test
	name := ContainerName(wsA)
	for _, c := range []struct {
		body any
		q    map[string][]string
	}{{map[string]any{"Memory": 1 << 30, "Privileged": true}, nil}, {UpdateBody{Memory: 0, MemorySwap: 0, NanoCpus: 1e9, PidsLimit: 10}, nil}, {UpdateBody{Memory: 1 << 30, MemorySwap: 1 << 30, NanoCpus: 1e9, PidsLimit: 10}, map[string][]string{"x": {"1"}}}} {
		if err := r.p.eng.call(ctx, "POST", "/containers/"+name+"/update", c.q, c.body, nil); err != errNotAllowed {
			t.Errorf("%v: %v", c.body, err)
		}
	}
	if err := r.p.eng.call(ctx, "GET", "/containers/"+name+"/stats", map[string][]string{"stream": {"true"}}, nil, nil); err != errNotAllowed {
		t.Errorf("a streaming stats call: %v", err)
	}
	if err := r.p.eng.call(ctx, "GET", "/containers/"+name+"/stats", map[string][]string{"stream": {"false"}, "one-shot": {"true"}, "x": {"1"}}, nil, nil); err != errNotAllowed {
		t.Errorf("a stats call with another parameter: %v", err)
	}
	if err := r.p.eng.call(ctx, "GET", "/containers/"+name+"/stats", nil, nil, nil); err != errNotAllowed {
		t.Errorf("a stats call with no query: %v", err)
	}
	if got := r.p.eng.Refused() - before; got != 6 {
		t.Errorf("%d calls refused", got)
	}
	if n := len(updates(r)); n != 0 {
		t.Errorf("%d updates reached the daemon", n)
	}
}

// FIX-2058 (review #2061 P2-1, P3-4): the raise of a running workspace reserves its new value, and that reservation counts against another start for as long as it is held (until the record
// is put), although the raised workspace's record already runs: the sum takes the larger of the record's value and the reservation.
func TestARaiseInFlightOfARunningWorkspaceCountsAgainstAnotherStart(t *testing.T) {
	ctx := context.Background()
	want := base
	r := limRig(t, &want, func(c *Config) { c.HostMemoryMiB = 10000 })
	b := spec
	b.ID, b.Root = wsB, "/srv/work/other"
	if _, err := r.p.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil { // A runs at 4096
		t.Fatal(err)
	}
	// the reviewer's case: A's raise to 8192 holds its reservation; B (4096) would take the sum to 12288
	a := r.st.recs[wsA]
	a.Limits.MemoryMiB = 8192
	rel, err := r.p.reserveHostMemory(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.reserveHostMemory(ctx, r.st.recs[wsB]); !isHostFull(err) {
		t.Fatalf("B passed while A's raise to 8192 was in flight: %v", err)
	}
	rel()
	// the same through the apply: B is refused while A's raise waits at its record, and allowed once A is put back down to 4096 MiB
	want.MemoryMiB = 8192
	held, release := make(chan struct{}), make(chan struct{})
	r.st.putHook = func(rec workspace.Record) {
		if rec.ID == wsA && rec.Limits.MemoryMiB == 8192 {
			close(held)
			<-release
		}
	}
	done := make(chan error, 1)
	go func() { _, err := r.p.ApplyWanted(ctx, wsA); done <- err }()
	<-held
	r.st.putHook = nil
	if _, err := r.p.reserveHostMemory(ctx, r.st.recs[wsB]); !isHostFull(err) {
		t.Errorf("B passed while A's raise waited at its record: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// a smaller reservation than the record does not lower what the running record counts
	a = r.st.recs[wsA]
	a.Limits.MemoryMiB = 1024
	rel, err = r.p.reserveHostMemory(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.reserveHostMemory(ctx, r.st.recs[wsB]); !isHostFull(err) {
		t.Errorf("B passed against A's smaller reservation although A's record runs at 8192: %v", err)
	}
	rel()
}

// FIX-2058 (review #2061 P3-4, M6): the stats call is one sample, never the stream, and carries no other parameter.
func TestTheStatsQueryIsOneSampleAndNothingElse(t *testing.T) {
	ok := url.Values{"stream": {"false"}, "one-shot": {"true"}}
	if !statsQueryOK(ok) {
		t.Fatal("the one-shot query was refused")
	}
	for _, q := range []url.Values{
		{"stream": {"true"}, "one-shot": {"true"}},
		{"stream": {"1"}, "one-shot": {"true"}},
		{"one-shot": {"true"}},
		{"stream": {"false"}},
		{"stream": {"false", "false"}, "one-shot": {"true"}},
		{"stream": {"false"}, "one-shot": {"true"}, "x": {"1"}},
	} {
		if statsQueryOK(q) {
			t.Errorf("allowed: %v", q)
		}
	}
}

// RESOURCES-BY-JOB part 2 (task #2781): a workspace's disk raised in place is asked against workspace.host_disk_gib first, as a create is; nothing is recorded when it does not fit.
func TestADiskRaiseInPlaceIsCheckedAgainstTheHostSumFirst(t *testing.T) {
	ctx := context.Background()
	want := base
	r := limRig(t, &want, func(c *Config) { c.HostDiskGiB = want.DiskGiB + 10 })
	r.fs.fstype, r.fs.options = "ext4", []string{"rw"} // no project quota: the sum is the bound (under a quota each workspace is bounded by its own)
	want.DiskGiB += 11
	if _, err := r.p.ApplyWanted(ctx, wsA); !isDiskFull(err) {
		t.Fatalf("%v", err)
	}
	if got := r.st.recs[wsA].Limits.DiskGiB; got != base.DiskGiB {
		t.Errorf("the record %d", got)
	}
	want.DiskGiB = base.DiskGiB + 10 // exactly the bound
	if eff, err := r.p.ApplyWanted(ctx, wsA); err != nil || eff != LimitsApplied || r.st.recs[wsA].Limits.DiskGiB != base.DiskGiB+10 {
		t.Errorf("%v %v %d", eff, err, r.st.recs[wsA].Limits.DiskGiB)
	}
}

func isDiskFull(err error) bool {
	var we *workspace.Error
	return errors.As(err, &we) && we.Reason == workspace.ReasonDiskFull
}
