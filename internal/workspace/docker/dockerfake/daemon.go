// Package dockerfake is the fake Docker Engine API of the workspace provider's tests (ADR-038 W2, W4, A1, A3): a daemon over a Unix socket that records every request, answers
// the allowlisted calls and runs the REAL wrapper (wsrun) and agent (wsagent) in-process for an exec. It is a TEST helper: nothing but a _test.go file may import it (the
// release binaries do not contain it; TestNoProductionCodeImportsTheFakeDaemon pins both). It cannot import the docker package (the docker package's own tests import it), so
// the few names it needs from the provider are given in Paths.
package dockerfake

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// A fake Docker Engine API over a Unix socket: ADR-038 W2 is tested against it and nothing else (no live daemon; that is W7). It records every request so a test can say
// what the provider sent, in which order, and what it never sent (a DELETE, a start, an image pull).

// Paths are the provider's names the fake must know: the Engine API version prefix and the in-container paths of the wrapper, the Claude CLI, the agent and the apps volume.
// A test passes the docker package's own constants, so the fake never has a copy of them.
type Paths struct{ APIVersion, WrapperPath, ClaudePath, AgentPath, AppsMount string }

type Request struct {
	Method, Path, Query string
	Body                []byte
}

type Container struct {
	Name   string
	Labels map[string]string
	Image  string
	State  string // created, running, exited, dead
	Body   map[string]any
	// ExitCode is what a container that has ended answers (State.ExitCode of its inspect).
	ExitCode int
	// StartedAt is the RFC 3339 time of the last start ("" for a container that never ran): State.StartedAt of its inspect. A test sets it to say when a start happened.
	StartedAt string
	// OOMKilled is State.OOMKilled of its inspect: the daemon's flag that the kernel ended a process of the container for memory since its last start (OOM-SENTENCE).
	OOMKilled bool
	// OOMEvents are the times of the daemon's `oom` events of the container (FIX-2267): one per out-of-memory kill, kept across kills, answered by GET /events.
	OOMEvents []time.Time
}

// OOMEvent is an `oom` event of a container the test names (one that is not in Containers, or another's).
type OOMEvent struct {
	Container string
	At        time.Time
}

type Daemon struct {
	t          *testing.T
	P          Paths
	Socket     string
	Mu         sync.Mutex
	Reqs       []Request
	Containers map[string]*Container
	stopCh     map[string]chan struct{} // closed when the container stops (ContainerDone)
	Networks   map[string]map[string]any
	Connected  map[string][]string // network name -> the containers connected to it after creation
	Rootless   bool
	// OtherOOM are `oom` events of other containers: the daemon answers them only to a query that filters for them.
	OtherOOM []OOMEvent
	// EventsStatus, when not 0, is the status GET /events answers with.
	EventsStatus int
	ImageUser    string
	ImageUserOf  map[string]string // an image's own user by its reference, over ImageUser (a test that needs the proxy's image to differ from the worker's)
	NoImage      bool
	FailAll      bool
	// ImageStays makes the image's own command a long-lived one (an operator's `sleep infinity` image); the default is a Debian image, whose `bash` ends at once without a terminal.
	ImageStays bool
	// OldWrapper makes the volume's wrapper one that has no `idle` command: a container whose main process is `cirak-ws-run idle` ends at once with the wrapper's refusal, 125.
	OldWrapper bool
	// Clean answers a cleaner container (WS-CLEAN: its command is the wrapper's `clean <word>`): it is called with the word and the mounts of the create body when the container is
	// started, and its result is the exit code the container ends with (a negative one: it does not end); nil ends it at once with 0 and touches nothing.
	Clean func(word string, mounts []map[string]any) int
	// Export answers an export helper container (WS-DELETE-2: its command is the wrapper's `export <max-bytes>`): called with the bound and the mounts of the create body when it is started;
	// the result is its exit code (a negative one: it does not end); nil ends it at once with 0.
	Export func(max string, mounts []map[string]any) int
	// ExportAgent answers the export of one agent (AGENT-ARCHIVE: the wrapper's `export <max-bytes> <agent>`): called with those two words and the mounts; nil answers 0.
	ExportAgent func(args []string, mounts []map[string]any) int
	// Bundle answers a bundle helper container (PUB-1: its command is the wrapper's `bundle <agent> <base> <max-bytes>`): called with those three words and the mounts; nil answers 0.
	Bundle func(args []string, mounts []map[string]any) int
	// CatchUp answers a catch-up helper container (BRANCH-CATCH-UP: `catchup <agent> <branch> <last> <tip>`): called with those four words and the mounts; nil answers 0.
	CatchUp func(args []string, mounts []map[string]any) int
	FailOn  string // "METHOD /path-suffix": answer 500 to that request
	// FailOnFirst (FREEZE, task #2749) limits FailOn to the first N matching requests (0: every one); the later ones are answered as usual.
	FailOnFirst    int
	failedOn       int
	FailExecStart  bool // the start of every exec answers 500
	ForgetFinished bool // UP2: a relay exec that has ended is gone for the exec inspect (404) while the container still lists its id, as a daemon that prunes finished instances does
	// ServeCode (ADR-038 A1 CS2) answers the wrapper's `serve-code <seconds>` exec instead of the real wrapper: it writes to the exec's stdout and stderr and returns the exit code when
	// the exec ends; nil runs the real wrapper (which attaches to whatever RelayDial answers for 127.0.0.1:8080).
	ServeCode func(args []string, stdout, stderr io.Writer, done <-chan struct{}) int
	// GitExec (CHANGED-LINES-2) answers an exec whose program is "git": the argv as sent, the working directory mapped onto the host as the binds map it, the exec's own environment. A
	// test runs the real git there on a fake repository; nil answers 127 (no git in the image).
	GitExec        func(argv []string, dir string, env []string, stdout, stderr io.Writer) int
	RelayDial      func(network, addr string) (net.Conn, error) // UP1: what the relay of an exec dials (the container's own loopback port, answered by a listener of the test)
	TopDropRunning int                                          // the next n process lists leave out the rows of the execs that run (a run that starts at that moment: the list is read between its create and its process)
	AfterTop       func()                                       // called after a process list was answered (a test changes the daemon's state between the two reads of a look)
	TopExtra       []TopRow                                     // rows added to every process list (top.go)
	TopNoInit      bool                                         // the process lists leave out the container's first process
	TopFail        bool                                         // the process list answers 500
	PidSeq         int                                          // the synthetic pids of the execs (top.go)
	NoExecIDs      bool                                         // the daemon's container inspect has no ExecIDs key (it cannot list the exec instances)
	AfterInspect   func()                                       // called after an inspect read the container's state and before it answers (the lock is released around it): what the caller sees is then stale
	OnStop         func()                                       // called when a workspace container's stop arrives, before the container changes state
	BackingFS      string
	// Task #1755: the daemon's Engine API range, "major.minor" (empty: Docker 29.2's, 1.44 to 1.52). A versioned call outside it is answered 400 before any route, as a real
	// daemon does; the unversioned GET /version answers the range, or VersionBody verbatim when set. FailInfo400 answers 400 to GET /info for another reason.
	APIMin, APIMax string
	VersionBody    string
	FailInfo400    bool
	UpdateStatus   int    // LIMITS-2: a status other than 0 answers every update with it (the daemon refused or failed)
	StatsMemBytes  uint64 // LIMITS-2: what the stats of any container say of its memory and processes
	StatsPids      uint64
	StatsStatus    int  // a status other than 0 answers every stats call with it
	NoSwapLimit    bool // LIMITS-1 (FIX-2022-2): a host whose kernel has no swap accounting: GET /info says SwapLimit false and a create with a memory limit is stored with MemorySwap -1, as moby's verifyPlatformContainerResources does
	Srv            *http.Server
	// W4: exec. execs are the exec instances; claudeMode and probeMode are the helper's behaviour for the claude child and for bubblewrap; execScript, when set,
	// replaces the wrapper (a stream that ends without the wrapper's marker, a busy group); execRunning makes inspect say the instance still runs.
	Execs       map[string]*Exec
	ClaudeMode  string
	ProbeMode   string
	ExecScript  func(stdout, stderr, raw io.Writer) int
	ExecRunning bool
	// AG1: the holder question (`cirak-ws-agent holders <dir> <nonce>`). agentMode "" runs the REAL agent over agentFS (nil: a /proc with no candidate); other modes
	// are a hostile or broken agent: silent, exit1 (a good answer and exit 1), malformed, stale, replay, unknown.
	AgentMode string
	AgentHook func() // called once while a holder question runs (its exec is running), then cleared
	AgentFS   claudecode.ProcFS
	AppBig    map[string]bool // VP1: a probe that exits 0 and prints more than the provider reads
	AppExit   map[string]int  // VP1: the exit code of an app's probe by program path (absent: 0); a failing probe writes DAEMONSECRET to stderr
}

type Exec struct {
	Pid       int // the pid the daemon reports for the exec's process (synthetic: the wrapper runs in this test process); see top.go
	Container string
	Body      map[string]any
	Running   bool
	Exit      int
	Started   bool
}

func New(t *testing.T, p Paths) *Daemon {
	t.Helper()
	dir, err := os.MkdirTemp("", "fd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	d := &Daemon{t: t, P: p, Socket: filepath.Join(dir, "d.sock"), Containers: map[string]*Container{}, Networks: map[string]map[string]any{}, Connected: map[string][]string{}, Execs: map[string]*Exec{}, ClaudeMode: "claude", ProbeMode: "true", Rootless: true, ImageUser: "10001", BackingFS: "xfs"}
	ln, err := net.Listen("unix", d.Socket)
	if err != nil {
		t.Fatal(err)
	}
	d.Srv = &http.Server{Handler: http.HandlerFunc(d.Serve)}
	go func() { _ = d.Srv.Serve(ln) }()
	t.Cleanup(func() { _ = d.Srv.Shutdown(context.Background()) })
	// F1 (review #1162): at the end of EVERY test, every request the fake saw is one of the allowlisted calls of section 7, written out here and not taken from the
	// provider, and no delete and no prune was ever sent.
	t.Cleanup(func() {
		for _, r := range d.Requests() {
			key := r.Method + " " + strings.TrimPrefix(r.Path, "/"+d.P.APIVersion)
			ok := false
			for _, re := range testAllowed {
				ok = ok || re.MatchString(key)
			}
			if strings.HasSuffix(r.Path, "/top") && r.Query != "ps_args=-eo+pid%2Cppid%2Cstat%2Cnlwp%2Clstart" {
				ok = false
			}
			if strings.HasSuffix(r.Path, "/stats") && r.Query != "one-shot=true&stream=false" || strings.HasSuffix(r.Path, "/update") && (r.Query != "" || !updateBodyShape(r.Body)) { // LIMITS-2, written out here
				ok = false
			}
			if key == "GET /events" { // FIX-2267, written out here: one harness container's oom events in a window that has ended
				v, err := url.ParseQuery(r.Query)
				ok = err == nil && len(v) == 3 && reEventsWindow.MatchString(v.Get("since")) && reEventsWindow.MatchString(v.Get("until")) &&
					reEventsFilters.MatchString(v.Get("filters"))
			}
			if !ok || strings.Contains(r.Path, "prune") || r.Query != "" && r.Method == "DELETE" {
				t.Errorf("the daemon was sent a call that is not on the allowlist: %s", key)
			}
		}
	})
	return d
}

var testAllowed = []*regexp.Regexp{
	regexp.MustCompile(`^GET /info$`),
	regexp.MustCompile(`^GET /version$`), // task #1755: the daemon's range, unversioned
	regexp.MustCompile(`^GET /images/[a-z0-9][a-z0-9._:/@-]*/json$`),
	regexp.MustCompile(`^POST /networks/create$`),
	regexp.MustCompile(`^POST /containers/create$`),
	regexp.MustCompile(`^POST /containers/cirak-(ws|px|clean|export)-ws_[a-z2-7]{26}/(start|stop)$`),
	regexp.MustCompile(`^GET /containers/json$`),
	regexp.MustCompile(`^GET /containers/cirak-(ws|px|clean|export)-ws_[a-z2-7]{26}/json$`),
	regexp.MustCompile(`^GET /networks/cirak-(ws|eg)-ws_[a-z2-7]{26}$`),
	regexp.MustCompile(`^POST /networks/cirak-eg-ws_[a-z2-7]{26}/connect$`),
	regexp.MustCompile(`^DELETE /containers/cirak-(ws|px|clean|export)-ws_[a-z2-7]{26}$`),
	regexp.MustCompile(`^DELETE /networks/cirak-(ws|eg)-ws_[a-z2-7]{26}$`),
	// WS-UPGRADE slice 2 (ADR-038 A15): a workspace's harness container under its two transitional names: inspect, remove, and the rename between the workspace's own three names
	regexp.MustCompile(`^GET /containers/cirak-ws-ws_[a-z2-7]{26}-(new|old)/json$`),
	regexp.MustCompile(`^DELETE /containers/cirak-ws-ws_[a-z2-7]{26}-(new|old)$`),
	regexp.MustCompile(`^POST /containers/cirak-ws-ws_[a-z2-7]{26}(-new|-old)?/rename$`),
	// W4: exec in the workspace's own harness container, its start and its inspect; never resize, never the proxy, never another container
	regexp.MustCompile(`^POST /containers/cirak-ws-ws_[a-z2-7]{26}/exec$`),
	regexp.MustCompile(`^POST /exec/[0-9a-f]{64}/start$`),
	regexp.MustCompile(`^GET /exec/[0-9a-f]{64}/json$`),
	regexp.MustCompile(`^POST /containers/cirak-ws-ws_[a-z2-7]{26}/update$`),          // LIMITS-2: the limits of a workspace's harness container, in place (the body is checked below)
	regexp.MustCompile(`^GET /containers/cirak-ws-ws_[a-z2-7]{26}/stats$`),            // LIMITS-2: one sample, for the use against the limit (the query is checked below)
	regexp.MustCompile(`^GET /containers/cirak-ws-ws_[a-z2-7]{26}/top$`),              // ADR-038 A7: the reap witness; the query is checked below, written out here
	regexp.MustCompile(`^POST /containers/cirak-ws-ws_[a-z2-7]{26}/(pause|unpause)$`), // FREEZE (task #2749): the workspace's own harness container, no query and no body
}

var reVersioned = regexp.MustCompile(`^/v([0-9]+\.[0-9]+)/`)

func (d *Daemon) apiRange() (string, string) {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	min, max := d.APIMin, d.APIMax
	if min == "" {
		min = "1.44"
	}
	if max == "" {
		max = "1.52"
	}
	return min, max
}

// apiLess compares two "major.minor" versions as numbers (1.9 < 1.44 < 1.100).
func apiLess(a, b string) bool {
	am, an, _ := strings.Cut(a, ".")
	bm, bn, _ := strings.Cut(b, ".")
	x, _ := strconv.Atoi(am)
	y, _ := strconv.Atoi(bm)
	if x != y {
		return x < y
	}
	p, _ := strconv.Atoi(an)
	q, _ := strconv.Atoi(bn)
	return p < q
}

func (d *Daemon) Requests() []Request {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	return append([]Request(nil), d.Reqs...)
}

func (d *Daemon) Count(method, pathContains string) int {
	n := 0
	for _, r := range d.Requests() {
		if r.Method == method && strings.Contains(r.Path, pathContains) {
			n++
		}
	}
	return n
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (d *Daemon) Serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	d.Mu.Lock()
	d.Reqs = append(d.Reqs, Request{r.Method, r.URL.Path, r.URL.RawQuery, body})
	d.Mu.Unlock()
	if h := d.OnStop; h != nil && r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/"+d.P.APIVersion+"/containers/cirak-ws-") && strings.HasSuffix(r.URL.Path, "/stop") {
		h()
	}
	if d.FailOn != "" && r.Method+" "+strings.TrimPrefix(r.URL.Path, "/"+d.P.APIVersion) == d.FailOn {
		d.Mu.Lock()
		d.failedOn++
		fail := d.FailOnFirst == 0 || d.failedOn <= d.FailOnFirst
		d.Mu.Unlock()
		if fail {
			writeJSON(w, 500, map[string]string{"message": "DAEMONSECRET: forced failure"})
			return
		}
	}
	if d.FailAll {
		writeJSON(w, 500, map[string]string{"message": "DAEMONSECRET: boom at /var/lib/docker/overlay2/xyz"})
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/version" {
		if d.VersionBody != "" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, d.VersionBody)
			return
		}
		min, max := d.apiRange()
		writeJSON(w, 200, map[string]any{"Version": "fake", "ApiVersion": max, "MinAPIVersion": min})
		return
	}
	if m := reVersioned.FindStringSubmatch(r.URL.Path); m != nil {
		min, max := d.apiRange()
		switch {
		case apiLess(m[1], min):
			writeJSON(w, 400, map[string]string{"message": "client version " + m[1] + " is too old. Minimum supported API version is " + min})
			return
		case apiLess(max, m[1]):
			writeJSON(w, 400, map[string]string{"message": "client version " + m[1] + " is too new. Maximum supported API version is " + max})
			return
		}
	}
	p := strings.TrimPrefix(r.URL.Path, "/"+d.P.APIVersion)
	if d.FailInfo400 && r.Method == http.MethodGet && p == "/info" {
		writeJSON(w, 400, map[string]string{"message": "DAEMONSECRET: bad request"})
		return
	}
	if d.ServeExec(w, r, p, body) {
		return
	}
	d.Mu.Lock()
	defer d.Mu.Unlock()
	switch {
	case r.Method == http.MethodGet && p == "/events":
		d.events(w, r)
	case r.Method == http.MethodGet && p == "/info":
		sec := []string{"name=seccomp,profile=builtin"}
		if d.Rootless {
			sec = append(sec, "name=rootless")
		}
		writeJSON(w, 200, map[string]any{"SecurityOptions": sec, "SwapLimit": !d.NoSwapLimit, "DriverStatus": [][]string{{"Backing Filesystem", d.BackingFS}}})
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/images/") && strings.HasSuffix(p, "/json"):
		if d.NoImage {
			writeJSON(w, 404, map[string]string{"message": "No such image: SECRETREF"})
			return
		}
		user := d.ImageUser
		if u, ok := d.ImageUserOf[strings.TrimSuffix(strings.TrimPrefix(p, "/images/"), "/json")]; ok {
			user = u
		}
		writeJSON(w, 200, map[string]any{"Config": map[string]any{"User": user}})
	case r.Method == http.MethodPost && p == "/networks/create":
		var b map[string]any
		_ = json.Unmarshal(body, &b)
		name, _ := b["Name"].(string)
		if _, dup := d.Networks[name]; dup {
			writeJSON(w, 409, map[string]string{"message": "exists"})
			return
		}
		d.Networks[name] = b
		writeJSON(w, 201, map[string]string{"Id": "net-" + name})
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/networks/") && strings.HasSuffix(p, "/connect"):
		n := strings.TrimSuffix(strings.TrimPrefix(p, "/networks/"), "/connect")
		var b map[string]any
		_ = json.Unmarshal(body, &b)
		c, _ := b["Container"].(string)
		if _, ok := d.Networks[n]; !ok || d.Containers[c] == nil {
			writeJSON(w, 404, map[string]string{"message": "no such network or container"})
			return
		}
		d.Connected[n] = append(d.Connected[n], c)
		w.WriteHeader(200)
	case r.Method == http.MethodDelete && strings.HasPrefix(p, "/containers/"):
		name := strings.TrimPrefix(p, "/containers/")
		c := d.Containers[name]
		if c == nil {
			writeJSON(w, 404, map[string]string{"message": "no such container"})
			return
		}
		if c.State == "running" {
			writeJSON(w, 409, map[string]string{"message": "you cannot remove a running container"})
			return
		}
		delete(d.Containers, name)
		w.WriteHeader(204)
	case r.Method == http.MethodDelete && strings.HasPrefix(p, "/networks/"):
		name := strings.TrimPrefix(p, "/networks/")
		if _, ok := d.Networks[name]; !ok {
			writeJSON(w, 404, map[string]string{"message": "no such network"})
			return
		}
		delete(d.Networks, name)
		w.WriteHeader(204)
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/networks/"):
		n, ok := d.Networks[strings.TrimPrefix(p, "/networks/")]
		if !ok {
			writeJSON(w, 404, map[string]string{"message": "no such network"})
			return
		}
		writeJSON(w, 200, map[string]any{"Name": n["Name"], "Internal": n["Internal"], "Labels": n["Labels"]})
	case r.Method == http.MethodPost && p == "/containers/create":
		name := r.URL.Query().Get("name")
		if _, dup := d.Containers[name]; dup {
			writeJSON(w, 409, map[string]string{"message": "name in use"})
			return
		}
		var b map[string]any
		_ = json.Unmarshal(body, &b)
		labels := map[string]string{}
		if l, ok := b["Labels"].(map[string]any); ok {
			for k, v := range l {
				labels[k], _ = v.(string)
			}
		}
		img, _ := b["Image"].(string)
		if hc, ok := b["HostConfig"].(map[string]any); ok && d.NoSwapLimit { // moby: Memory > 0, MemorySwap != -1 and no swap accounting: "Memory limited without swap", MemorySwap = -1
			if m, _ := hc["Memory"].(float64); m > 0 && hc["MemorySwap"] != float64(-1) {
				hc["MemorySwap"] = -1
			}
		}
		d.Containers[name] = &Container{Name: name, Labels: labels, Image: img, State: "created", Body: b}
		writeJSON(w, 201, map[string]string{"Id": "c-" + name})
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/update"):
		c := d.Containers[strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/update")]
		if c == nil {
			writeJSON(w, 404, map[string]string{"message": "no such container"})
			return
		}
		if d.UpdateStatus != 0 {
			writeJSON(w, d.UpdateStatus, map[string]string{"message": "SECRETREF update refused"})
			return
		}
		var u map[string]float64
		if json.Unmarshal(body, &u) != nil {
			writeJSON(w, 400, map[string]string{"message": "bad body"})
			return
		}
		if sw := u["MemorySwap"]; sw > 0 && sw < u["Memory"] { // moby: "Minimum memoryswap limit should be larger than memory limit"
			writeJSON(w, 400, map[string]string{"message": "memoryswap smaller than memory"})
			return
		}
		hc, _ := c.Body["HostConfig"].(map[string]any)
		if hc == nil {
			hc = map[string]any{}
			c.Body["HostConfig"] = hc
		}
		for _, k := range []string{"Memory", "MemorySwap", "NanoCpus", "PidsLimit"} {
			if v, ok := u[k]; ok {
				hc[k] = v
			}
		}
		if m, _ := hc["Memory"].(float64); d.NoSwapLimit && m > 0 { // moby: no swap accounting, the swap is stored as -1
			hc["MemorySwap"] = float64(-1)
		}
		writeJSON(w, 200, map[string]any{"Warnings": []string{}})
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/stats"):
		if d.Containers[strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/stats")] == nil {
			writeJSON(w, 404, map[string]string{"message": "no such container"})
			return
		}
		if d.StatsStatus != 0 {
			writeJSON(w, d.StatsStatus, map[string]string{"message": "SECRETREF stats failed"})
			return
		}
		writeJSON(w, 200, map[string]any{"memory_stats": map[string]any{"usage": d.StatsMemBytes + 1<<20, "stats": map[string]uint64{"inactive_file": 1 << 20}}, "pids_stats": map[string]uint64{"current": d.StatsPids}})
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/rename"):
		from, to := strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/rename"), r.URL.Query().Get("name")
		c := d.Containers[from]
		if c == nil {
			writeJSON(w, 404, map[string]string{"message": "no such container"})
			return
		}
		if _, dup := d.Containers[to]; dup || to == "" {
			writeJSON(w, 409, map[string]string{"message": "name in use"})
			return
		}
		delete(d.Containers, from)
		c.Name = to
		d.Containers[to] = c
		w.WriteHeader(204)
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/start"):
		c := d.Containers[strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/start")]
		if c == nil {
			writeJSON(w, 404, map[string]string{"message": "no such container"})
			return
		}
		if c.State == "running" {
			w.WriteHeader(304)
			return
		}
		if c.State == "paused" {
			writeJSON(w, 409, map[string]string{"message": "container is paused"})
			return
		}
		c.State = "running"
		c.StartedAt = time.Now().UTC().Format(time.RFC3339Nano)
		if code, ends := d.endsAtOnce(c); ends { // IDLE-MAIN: a body with no long-lived command ends right after its start, as a daemon's container does
			c.State, c.ExitCode = "exited", code
			d.closeStop(c.Name)
		}
		w.WriteHeader(204)
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/stop"):
		c := d.Containers[strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/stop")]
		if c == nil {
			writeJSON(w, 404, map[string]string{"message": "no such container"})
			return
		}
		if c.State == "paused" {
			writeJSON(w, 409, map[string]string{"message": "container is paused"})
			return
		}
		if c.State != "running" {
			w.WriteHeader(304)
			return
		}
		c.State = "exited"
		d.closeStop(c.Name)
		w.WriteHeader(204)
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/containers/") && (strings.HasSuffix(p, "/pause") || strings.HasSuffix(p, "/unpause")): // FREEZE (task #2749)
		verb := "pause"
		if strings.HasSuffix(p, "/unpause") {
			verb = "unpause"
		}
		c := d.Containers[strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/"+verb)]
		switch {
		case c == nil:
			writeJSON(w, 404, map[string]string{"message": "no such container"})
		case verb == "pause" && c.State != "running":
			writeJSON(w, 409, map[string]string{"message": "container is not running"})
		case verb == "unpause" && c.State != "paused":
			writeJSON(w, 409, map[string]string{"message": "container is not paused"})
		case verb == "pause":
			c.State = "paused"
			w.WriteHeader(204)
		default:
			c.State = "running"
			w.WriteHeader(204)
		}
	case r.Method == http.MethodGet && p == "/containers/json":
		var filters map[string][]string
		_ = json.Unmarshal([]byte(r.URL.Query().Get("filters")), &filters)
		var out []map[string]any
		for _, c := range d.Containers {
			ok := true
			for _, l := range filters["label"] {
				k, v, _ := strings.Cut(l, "=")
				if c.Labels[k] != v {
					ok = false
				}
			}
			if ok {
				out = append(out, map[string]any{"Id": "c-" + c.Name, "Names": []string{"/" + c.Name}, "Labels": c.Labels, "State": c.State})
			}
		}
		writeJSON(w, 200, out)
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/json"):
		c := d.Containers[strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/json")]
		if c == nil {
			writeJSON(w, 404, map[string]string{"message": "no such container"})
			return
		}
		out := map[string]any{"Id": "c-" + c.Name, "Config": map[string]any{"Labels": c.Labels, "User": c.Body["User"], "Cmd": c.Body["Cmd"], "Entrypoint": c.Body["Entrypoint"], "Env": c.Body["Env"]}, "State": d.stateOf(c)}
		if hc, ok := c.Body["HostConfig"].(map[string]any); ok { // what a daemon reports of the settings the container was created with
			rep := map[string]any{}
			for _, k := range []string{"Privileged", "CapAdd", "CapDrop", "SecurityOpt", "ReadonlyRootfs", "NetworkMode", "PidMode", "IpcMode", "UsernsMode", "Devices", "Binds", "Tmpfs", "Memory", "MemorySwap", "NanoCpus", "PidsLimit"} {
				if v, ok := hc[k]; ok {
					rep[k] = v
				}
			}
			out["HostConfig"] = rep
		}
		var mounts []any // the mount points as a daemon reports them, from the create body's mounts
		if hc, ok := c.Body["HostConfig"].(map[string]any); ok {
			ms, _ := hc["Mounts"].([]any)
			for _, m := range ms {
				mm, _ := m.(map[string]any)
				ro, _ := mm["ReadOnly"].(bool)
				mounts = append(mounts, map[string]any{"Type": mm["Type"], "Source": mm["Source"], "Destination": mm["Target"], "RW": !ro})
			}
		}
		out["Mounts"] = mounts
		if !d.NoExecIDs {
			var ids []string
			for id, e := range d.Execs {
				if e == nil || e.Container == c.Name { // a nil entry is an id the container lists and the exec inspect does not know
					ids = append(ids, id)
				}
			}
			if len(ids) == 0 {
				out["ExecIDs"] = nil // the daemon says null for none
			} else {
				out["ExecIDs"] = ids
			}
		}
		if h := d.AfterInspect; h != nil {
			d.Mu.Unlock()
			h()
			d.Mu.Lock()
		}
		writeJSON(w, 200, out)
	default:
		writeJSON(w, 405, map[string]string{"message": "not supported by the fake: " + r.Method + " " + url.PathEscape(p)})
	}
}

// plantNetwork puts a network of that name into the daemon (a leftover, or a foreign one).
func (d *Daemon) PlantNetwork(name string, internal bool, labels map[string]string) {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	d.Networks[name] = map[string]any{"Name": name, "Internal": internal, "Labels": labelsAny(labels)}
}

func labelsAny(l map[string]string) map[string]any {
	out := map[string]any{}
	for k, v := range l {
		out[k] = v
	}
	return out
}

// plant puts a container the provider did not create (an orphan) into the daemon.
func (d *Daemon) Plant(name, workspace, bridge, state string) {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	d.Containers[name] = &Container{Name: name, Labels: map[string]string{"cirak.workspace": workspace, "cirak.bridge": bridge}, State: state}
}

func (d *Daemon) SetState(name, state string) {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	if c := d.Containers[name]; c != nil {
		c.State = state
		if state != "running" {
			d.closeStop(name)
		}
	}
}

// closeStop ends the fake long-running processes of a container (d.Mu held).
func (d *Daemon) closeStop(name string) {
	d.killProcs(name)
	if ch, ok := d.stopCh[name]; ok {
		close(ch)
		delete(d.stopCh, name)
	}
}

// killProcs ends the real processes that the container's execs started (the marked ones of top.go: a leftover of a run, a `setsid` one included): a container that stops takes every
// process in it with it (D122: the stop of a workspace ends what a run left behind). d.Mu is held.
func (d *Daemon) killProcs(name string) {
	ids := map[string]bool{}
	for id, e := range d.Execs {
		if e != nil && e.Container == name {
			ids[id] = true
		}
	}
	if len(ids) == 0 {
		return
	}
	for _, pr := range realProcs() {
		if ids[pr.exec] {
			_ = syscall.Kill(pr.pid, syscall.SIGKILL)
		}
	}
}

// plantProxy puts an egress proxy container the provider did not create (an orphan of the proxy kind).
func (d *Daemon) PlantProxy(name, workspace, bridge, state string) {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	d.Containers[name] = &Container{Name: name, Labels: map[string]string{"cirak.workspace": workspace, "cirak.bridge": bridge, "cirak.role": "egress-proxy"}, State: state}
}

// srvDelete removes a container as an earlier, half-done delete would have (no request is recorded).
func (d *Daemon) SrvDelete(name string) error {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	delete(d.Containers, name)
	return nil
}

// VP1 helpers: what the provider asked of the daemon, in order.
func (d *Daemon) HasContainer(name string) bool {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	return d.Containers[name] != nil
}

func (d *Daemon) Running(name string) bool {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	c := d.Containers[name]
	return c != nil && c.State == "running"
}

// StateOf is the state a container is in now ("" when there is none): created, running, paused, exited, dead.
func (d *Daemon) StateOf(name string) string {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	if c := d.Containers[name]; c != nil {
		return c.State
	}
	return ""
}

func (d *Daemon) Started(name string) bool {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	for _, r := range d.Reqs {
		if r.Method == http.MethodPost && strings.HasSuffix(r.Path, "/containers/"+name+"/start") {
			return true
		}
	}
	return false
}

// execCmds is the Cmd of every exec the provider created, in order.
func (d *Daemon) ExecCmds() [][]string {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	var out [][]string
	for _, r := range d.Reqs {
		if r.Method == http.MethodPost && strings.HasSuffix(r.Path, "/exec") {
			var b map[string]any
			_ = json.Unmarshal(r.Body, &b)
			out = append(out, Strs(b["Cmd"]))
		}
	}
	return out
}

// PlantExec records an exec instance of a container as the daemon would list it (an attached human's, or any foreign one): n picks its 64-hex ID, running says whether it still runs.
func (d *Daemon) PlantExec(container string, n int, running bool) string {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	id := fmt.Sprintf("%064x", n+1)
	d.Execs[id] = &Exec{Container: container, Running: running, Started: true}
	return id
}

// updateBodyShape is the closed body of the update call, written out for the fake (not taken from the engine): exactly Memory, MemorySwap, NanoCpus and PidsLimit.
func updateBodyShape(b []byte) bool {
	var m map[string]float64
	if json.Unmarshal(b, &m) != nil || len(m) != 4 {
		return false
	}
	for _, k := range []string{"Memory", "MemorySwap", "NanoCpus", "PidsLimit"} {
		if _, ok := m[k]; !ok {
			return false
		}
	}
	return true
}

// events answers GET /events the way the daemon does for a window that has ended: every event of the filters with since <= time <= until, one JSON object a line, then the end.
// It answers only the one query the provider sends (type=container, event=oom, one container); any other is a test failure, so a query the engine should have refused shows.
func (d *Daemon) events(w http.ResponseWriter, r *http.Request) {
	if d.EventsStatus != 0 {
		writeJSON(w, d.EventsStatus, map[string]string{"message": "SECRETREF events failed"})
		return
	}
	q := r.URL.Query()
	since, err1 := strconv.ParseInt(q.Get("since"), 10, 64)
	until, err2 := strconv.ParseInt(q.Get("until"), 10, 64)
	var f map[string][]string
	err3 := json.Unmarshal([]byte(q.Get("filters")), &f)
	if err1 != nil || err2 != nil || err3 != nil || len(f["container"]) != 1 || strings.Join(f["event"], ",") != "oom" || strings.Join(f["type"], ",") != "container" {
		d.t.Errorf("dockerfake: an events query the provider never sends: %s", r.URL.RawQuery)
		writeJSON(w, 400, map[string]string{"message": "bad filters"})
		return
	}
	name := f["container"][0]
	var all []OOMEvent
	if c := d.Containers[name]; c != nil {
		for _, at := range c.OOMEvents {
			all = append(all, OOMEvent{Container: name, At: at})
		}
	}
	for _, e := range d.OtherOOM {
		if e.Container == name {
			all = append(all, e)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	enc := json.NewEncoder(w)
	for _, e := range all {
		if s := e.At.Unix(); s < since || s > until {
			continue
		}
		_ = enc.Encode(map[string]any{"Type": "container", "Action": "oom", "status": "oom", "id": "0123abcd", "from": "img",
			"Actor": map[string]any{"ID": "0123abcd", "Attributes": map[string]string{"name": e.Container, "image": "img"}}, "scope": "local", "time": e.At.Unix(), "timeNano": e.At.UnixNano()})
	}
}

var (
	reEventsWindow  = regexp.MustCompile(`^[0-9]{1,12}$`)
	reEventsFilters = regexp.MustCompile(`^\{"container":\["cirak-ws-ws_[a-z2-7]{26}"\],"event":\["oom"\],"type":\["container"\]\}$`)
)
