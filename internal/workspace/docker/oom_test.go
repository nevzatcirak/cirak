package docker

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/docker/dockerfake"
)

// OOM-SENTENCE (ADR-022 A2 5.5), FIX-2267 (review #2272 P2-1): the signal is the daemon's own `oom` event of the workspace's container in the run's window, one per kill (the container's
// OOMKilled flag stays true until the next start, so a second kill in the same container was silent), together with a SIGKILL end, the same container start and no stop of the
// Bridge's own between. Every other case says nothing about memory.
func TestOnlyAnOOMEventInTheRunsWindowOfASIGKILLedRunSaysOutOfMemory(t *testing.T) {
	kill := func(r *execRig, at time.Time) {
		r.d.Mu.Lock()
		c := r.d.Containers[ContainerName(wsA)]
		c.OOMKilled = true
		c.OOMEvents = append(c.OOMEvents, at)
		r.d.Mu.Unlock()
	}
	limit := func(t *testing.T, r *execRig) int {
		rec, err := r.p.known(context.Background(), wsA)
		if err != nil {
			t.Fatal(err)
		}
		l, ok := r.p.limitsOf(rec)
		if !ok || l.MemoryMiB == 0 {
			t.Fatalf("the rig has no memory limit: %+v", l)
		}
		return l.MemoryMiB
	}
	cases := map[string]struct {
		mode    string
		before  func(r *execRig) // before the run
		between func(r *execRig) // during the run
		want    bool
		// killed (OUT-OF-MEMORY, task #2753): the run went on and ended by itself, and a process of the workspace was ended for memory in its window (live: `npm install` exit 137)
		killed bool
	}{
		"a kill in the run":     {mode: "oom", between: func(r *execRig) { kill(r, time.Now()) }, want: true},
		"no kill":               {mode: "oom"},
		"a kill before the run": {mode: "oom", before: func(r *execRig) { kill(r, time.Now().Add(-time.Minute)) }},
		// review #2272 P2-1: the person raised the memory after the first kill (in place: no new start, the flag stays true), and the next run was killed again
		"a second kill with the flag true already": {mode: "oom", before: func(r *execRig) { kill(r, time.Now().Add(-time.Minute)) }, between: func(r *execRig) { kill(r, time.Now()) }, want: true},
		"another container's kill": {mode: "oom", between: func(r *execRig) {
			r.d.Mu.Lock()
			r.d.OtherOOM = append(r.d.OtherOOM, dockerfake.OOMEvent{Container: ContainerName(wsB), At: time.Now()})
			r.d.Mu.Unlock()
		}},
		"a stop of the Bridge's own": {mode: "oom", between: func(r *execRig) { kill(r, time.Now()); r.p.stopped(wsA) }},
		"the container started again": {mode: "oom", between: func(r *execRig) {
			kill(r, time.Now())
			r.d.Mu.Lock()
			r.d.Containers[ContainerName(wsA)].StartedAt = "2027-01-01T00:00:00Z"
			r.d.Mu.Unlock()
		}},
		"no SIGKILL, a kill":                       {mode: "claude", between: func(r *execRig) { kill(r, time.Now()) }, killed: true},
		"no SIGKILL, no kill":                      {mode: "claude"},
		"no SIGKILL, a kill before the run":        {mode: "claude", before: func(r *execRig) { kill(r, time.Now().Add(-time.Minute)) }},
		"no SIGKILL, a kill and the Bridge's stop": {mode: "claude", between: func(r *execRig) { kill(r, time.Now()); r.p.stopped(wsA) }},
	}
	for name, c := range cases {
		r := workOutsideRig(t)
		if c.before != nil {
			c.before(r)
		}
		var between func()
		if c.between != nil {
			between = func() { c.between(r) }
		}
		x, _ := workRun(t, r, c.mode, between)
		if x.Unknown {
			t.Fatalf("%s: the run was not proven ended: %+v", name, x)
		}
		if x.OutOfMemory != c.want || x.MemoryKilled != c.killed {
			t.Errorf("%s: %+v", name, x)
		}
		if (c.want || c.killed) && x.MemoryMiB != limit(t, r) {
			t.Errorf("%s: the limit %d, want %d", name, x.MemoryMiB, limit(t, r))
		}
		if !c.want && !c.killed && x.MemoryMiB != 0 {
			t.Errorf("%s: a limit without the sentence: %+v", name, x)
		}
		if c.mode == "oom" && x.Signal != "killed" {
			t.Errorf("%s: the helper did not end by SIGKILL: %+v", name, x)
		}
	}
}

// The daemon that cannot say the container's start at the run's start, or cannot give its events at the end: nothing is ever said about memory for that run.
func TestADaemonThatCannotSayItsEventsSaysNothingAboutMemory(t *testing.T) {
	r := workOutsideRig(t)
	r.d.Mu.Lock()
	c := r.d.Containers[ContainerName(wsA)]
	c.OOMEvents = append(c.OOMEvents, time.Now())
	started := c.StartedAt
	r.d.Mu.Unlock()
	w := oomWatch{startedAt: started, stops: r.p.stopsOf(wsA), since: time.Now().Add(-time.Minute)} // what watchOOM gives when the inspect fails (ok false)
	if _, ok := r.p.outOfMemory(context.Background(), wsA, w); ok {
		t.Fatal("a run without the start's inspect said out of memory")
	}
	w.ok = true
	if _, ok := r.p.outOfMemory(context.Background(), wsA, w); !ok {
		t.Fatal("the same window with the start known said nothing")
	}
	r.d.Mu.Lock()
	r.d.EventsStatus = 500
	r.d.Mu.Unlock()
	if _, ok := r.p.outOfMemory(context.Background(), wsA, w); ok {
		t.Fatal("an events call that failed said out of memory")
	}
}

// The Bridge's own Stop counts as its kill: it is counted before the stop is asked for.
func TestTheBridgesStopIsCountedBeforeTheDaemonIsAsked(t *testing.T) {
	r := workOutsideRig(t)
	before := r.p.stopsOf(wsA)
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if r.p.stopsOf(wsA) != before+1 {
		t.Fatalf("%d -> %d", before, r.p.stopsOf(wsA))
	}
}

// The events call is one closed query: a window of whole seconds that has ended, and the filters type=container, event=oom and one harness container of a workspace; the
// engine refuses any other before sending it (the stream without an end would hold the connection, and another container's or another kind's events are not the Bridge's to read).
func TestTheEventsCallIsOneClosedQuery(t *testing.T) {
	f := func(m map[string][]string) string { b, _ := json.Marshal(m); return string(b) }
	good := map[string][]string{"type": {"container"}, "event": {"oom"}, "container": {ContainerName(wsA)}}
	q := func(since, until int64, filters string) url.Values {
		return url.Values{"since": {strconv.FormatInt(since, 10)}, "until": {strconv.FormatInt(until, 10)}, "filters": {filters}}
	}
	if !eventsQueryOK(q(100, 102, f(good))) {
		t.Fatal("the provider's own query is refused")
	}
	bad := map[string]url.Values{
		"no until":           {"since": {"100"}, "filters": {f(good)}},
		"a fourth parameter": func() url.Values { v := q(100, 102, f(good)); v.Set("x", "1"); return v }(),
		"two sinces":         func() url.Values { v := q(100, 102, f(good)); v.Add("since", "1"); return v }(),
		"until before since": q(102, 100, f(good)),
		"a fraction":         {"since": {"100.5"}, "until": {"102"}, "filters": {f(good)}},
		"a negative since":   {"since": {"-1"}, "until": {"102"}, "filters": {f(good)}},
		"another event":      q(100, 102, f(map[string][]string{"type": {"container"}, "event": {"die"}, "container": {ContainerName(wsA)}})),
		"two events":         q(100, 102, f(map[string][]string{"type": {"container"}, "event": {"oom", "die"}, "container": {ContainerName(wsA)}})),
		"another type":       q(100, 102, f(map[string][]string{"type": {"image"}, "event": {"oom"}, "container": {ContainerName(wsA)}})),
		"a proxy":            q(100, 102, f(map[string][]string{"type": {"container"}, "event": {"oom"}, "container": {"cirak-px-" + string(wsA)}})),
		"every container":    q(100, 102, f(map[string][]string{"type": {"container"}, "event": {"oom"}})),
		"two containers":     q(100, 102, f(map[string][]string{"type": {"container"}, "event": {"oom"}, "container": {ContainerName(wsA), ContainerName(wsB)}})),
		"a fourth filter":    q(100, 102, f(map[string][]string{"type": {"container"}, "event": {"oom"}, "container": {ContainerName(wsA)}, "label": {"x"}})),
		"filters not JSON":   q(100, 102, "type=container"),
		"a long window":      q(100, 100+eventsMaxWindow+1, f(good)),
	}
	for name, v := range bad {
		if eventsQueryOK(v) {
			t.Errorf("%s: allowed", name)
		}
	}
	e := NewEngine(filepath.Join(t.TempDir(), "none.sock"), func(net.Conn) error { t.Fatal("a refused call was sent"); return nil })
	if _, err := e.OOMEvents(context.Background(), "cirak-px-"+string(wsA), time.Unix(100, 0), time.Unix(101, 0)); err == nil || e.Refused() != 1 {
		t.Fatalf("another container's events: %v %d", err, e.Refused())
	}
}

// The engine checks every event the daemon sends again, whatever the daemon filtered: only an `oom` event of a container, of the one named, inside [from, to] to the nanosecond
// counts; the window is asked in whole seconds, the start rounded down and the end rounded up; an answer that is not a stream of JSON objects is an error.
func TestTheEngineChecksEveryOOMEventAgain(t *testing.T) {
	name := ContainerName(wsA)
	from, to := time.Unix(1000, 500), time.Unix(1010, 200)
	ev := func(typ, action, who string, at time.Time) string {
		b, _ := json.Marshal(map[string]any{"Type": typ, "Action": action, "Actor": map[string]any{"Attributes": map[string]string{"name": who}}, "timeNano": at.UnixNano()})
		return string(b) + "\n"
	}
	var body, query string
	sock := filepath.Join(t.TempDir(), "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { query = r.URL.RawQuery; _, _ = w.Write([]byte(body)) })}
	go func() { _ = srv.Serve(l) }()
	defer srv.Close()
	e := NewEngine(sock, func(net.Conn) error { return nil })
	count := func(b string) (int, error) { body = b; return e.OOMEvents(context.Background(), name, from, to) }
	if n, err := count(ev("container", "oom", name, from) + ev("container", "oom", name, to) + ev("container", "oom", name, time.Unix(1005, 0))); n != 3 || err != nil {
		t.Fatalf("three kills in the window: %d %v", n, err)
	}
	if v, _ := url.ParseQuery(query); v.Get("since") != "1000" || v.Get("until") != "1011" {
		t.Errorf("the window asked: %s", query)
	}
	for what, b := range map[string]string{
		"another container":         ev("container", "oom", ContainerName(wsB), from),
		"another action":            ev("container", "die", name, from),
		"another type":              ev("network", "oom", name, from),
		"before the window":         ev("container", "oom", name, from.Add(-time.Nanosecond)),
		"after the window":          ev("container", "oom", name, to.Add(time.Nanosecond)),
		"in the second, not window": ev("container", "oom", name, time.Unix(1000, 0)),
	} {
		if n, err := count(b); n != 0 || err != nil {
			t.Errorf("%s: %d %v", what, n, err)
		}
	}
	if _, err := count(ev("container", "oom", name, from) + "not json"); err == nil {
		t.Error("an answer that cannot be read")
	}
	body = ""
	if _, err := e.OOMEvents(context.Background(), name, from, time.Unix(1010, 0)); err != nil || !strings.Contains(query, "until=1010") {
		t.Errorf("an end on the second is not rounded up: %s %v", query, err)
	}
}
