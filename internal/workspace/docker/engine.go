package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// APIVersion is the Engine API version the provider speaks: workspace.DockerAPIVersion, v1.44 (Docker 25.0 and later answer it; Docker 29.0 to 29.2 refuse anything older,
// task #1755). It is a pinned constant, never negotiated: UNVERIFIED against the live daemon (W7).
const APIVersion = workspace.DockerAPIVersion

const (
	maxEngineBody = 1 << 20
	callTimeout   = 60 * time.Second
)

// Engine is a minimal client of the Docker Engine API over the daemon's Unix socket (stdlib HTTP, no SDK). It has no method that deletes, pulls or kills: the provider
// cannot ask for them. Its one exec (W4) runs in a workspace's own container, and an exec instance can only be created, started and inspected (never resized or killed).
type Engine struct {
	c       *http.Client
	dial    func(ctx context.Context) (net.Conn, error)
	refused atomic.Int64
	vm      *VolumeMode // DOCKER-1b: volume mode, or nil
}

// Refused counts the calls the allowlist refused before sending (a provider that never asks for a forbidden one leaves it at 0).
func (e *Engine) Refused() int64 { return e.refused.Load() }

var (
	reImage        = regexp.MustCompile(`^/images/[a-z0-9][a-z0-9._:/@-]*/json$`)
	reContainer    = regexp.MustCompile(`^/containers/cirak-(ws|px|clean|export)-ws_[a-z2-7]{26}/(start|stop|json)$`)
	reNetwork      = regexp.MustCompile(`^/networks/cirak-(ws|eg)-ws_[a-z2-7]{26}$`)
	reDelContainer = regexp.MustCompile(`^/containers/cirak-(ws|px|clean|export)-ws_[a-z2-7]{26}$`)
	// WS-UPGRADE slice 2 (ADR-038 A15 section 4): a workspace's harness container under its two transitional names, `-new` (the replacement, made but not yet the workspace's) and `-old` (the
	// one it replaces): inspect and remove, and the rename between the three names of that one workspace; never a start, a stop or an exec on them.
	reRemakeJSON = regexp.MustCompile(`^/containers/cirak-ws-ws_[a-z2-7]{26}-(new|old)/json$`)
	reRemakeDel  = regexp.MustCompile(`^/containers/cirak-ws-ws_[a-z2-7]{26}-(new|old)$`)
	reRename     = regexp.MustCompile(`^/containers/(cirak-ws-ws_[a-z2-7]{26})(-new|-old)?/rename$`)
	reDelNetwork = regexp.MustCompile(`^/networks/cirak-(ws|eg)-ws_[a-z2-7]{26}$`)
	reConnect    = regexp.MustCompile(`^/networks/cirak-eg-ws_[a-z2-7]{26}/connect$`)
	reExecNew    = regexp.MustCompile(`^/containers/cirak-ws-ws_[a-z2-7]{26}/exec$`) // the workspace's own harness container only, never its proxy (cirak-px-)
	reExecStart  = regexp.MustCompile(`^/exec/[0-9a-f]{64}/start$`)
	reExecJSON   = regexp.MustCompile(`^/exec/[0-9a-f]{64}/json$`)
	reExecID     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// LIMITS-2 (ADR-022 A2 5.2 and 5.5): the update of a workspace's own harness container (never its proxy, cleaner or a transitional name) with the closed body of updateBodyOK, and its
	// one-shot stats, read for the use against the limit with exactly the query of statsQueryOK.
	reUpdate = regexp.MustCompile(`^/containers/cirak-ws-ws_[a-z2-7]{26}/update$`)
	reStats  = regexp.MustCompile(`^/containers/cirak-ws-ws_[a-z2-7]{26}/stats$`)
	reTop    = regexp.MustCompile(`^/containers/cirak-ws-ws_[a-z2-7]{26}/top$`) // the reap witness (reap.go): the harness container only, with one fixed query
	// FREEZE (task #2749, D219 (1)): the pause and the unpause of a workspace's own harness container, with no query and no body: a running workspace is paused for the seconds a bundle is read from it.
	// Never the proxy, the cleaner, the export helper, a transitional name or the login helper.
	rePause = regexp.MustCompile(`^/containers/cirak-ws-ws_[a-z2-7]{26}/(pause|unpause)$`)
	// CN2 (ADR-038 A4 3.2): the login helper's own throwaway container, `cirak-cn-` and 26 base32 characters: start, stop, inspect, remove and one exec. No kill, update, logs, attach or archive.
	reCnName      = regexp.MustCompile(`^cirak-cn-[a-z2-7]{26}$`)
	reCnContainer = regexp.MustCompile(`^/containers/cirak-cn-[a-z2-7]{26}/(start|stop|json)$`)
	reCnDelete    = regexp.MustCompile(`^/containers/cirak-cn-[a-z2-7]{26}$`)
	reCnExecNew   = regexp.MustCompile(`^/containers/cirak-cn-[a-z2-7]{26}/exec$`)
)

// allowed is the allowlist of section 7, the only calls the engine will ever send (review #1162 F1): exactly `GET /info`, (task #1755) `GET /version` (the daemon's API
// range, the one call sent without the version prefix), `GET /images/{ref}/json`, `POST /networks/create`,
// `POST /containers/create`, `POST /containers/{name}/start`, `POST /containers/{name}/stop`, `GET /containers/json`, `GET /containers/{name}/json` and
// `GET /networks/{name}`, (W3) `POST /networks/cirak-eg-{id}/connect`, where {name} is a workspace's own name (`cirak-ws-`, its proxy's `cirak-px-`, its cleaner's `cirak-clean-` (WS-CLEAN) or its export helper's `cirak-export-` (WS-DELETE-2): start, stop, inspect and remove, never an exec or its egress network's `cirak-eg-`),
// `GET /containers/cirak-ws-{id}/top?ps_args=-eo pid,ppid,stat,nlwp,lstart` (the reap witness: that one query and no other, the harness container only), and the three exec calls of W4: `POST /containers/cirak-ws-{id}/exec` (the harness container only), `POST /exec/{eid}/start` and `GET /exec/{eid}/json`, where {eid} is
// the daemon's 64 hex digits. The method is exact (case included), the path has no query, fragment, escape, dot segment or empty segment, and
// (LIMITS-2) `POST /containers/cirak-ws-{id}/update` with the closed body of `updateBodyOK` and `GET /containers/cirak-ws-{id}/stats?stream=false&one-shot=true`, (FIX-2267) `GET /events` with
// the one query of `eventsQueryOK` (one harness container's oom events in a window that has ended), and everything else (a DELETE, a prune, a kill, any other update, an exec, a pull, a volume, a build) is refused before a request exists.
func allowed(method, path string) bool {
	if strings.Contains(path, "..") || strings.Contains(path, "//") {
		return false
	}
	switch method + " " + path {
	case "GET /info", "POST /networks/create", "POST /containers/create", "GET /containers/json", "GET /version":
		return true
	}
	switch method {
	case "GET":
		return path == "/events" || reTop.MatchString(path) || reStats.MatchString(path) || reRemakeJSON.MatchString(path) || reImage.MatchString(path) || strings.HasSuffix(path, "/json") && (reContainer.MatchString(path) || reCnContainer.MatchString(path)) || reNetwork.MatchString(path) || reExecJSON.MatchString(path)
	case "DELETE": // W6: a workspace's own container (harness, proxy or WS-CLEAN's cleaner) and its own network (workspace or egress), without a query
		return reDelContainer.MatchString(path) || reRemakeDel.MatchString(path) || reDelNetwork.MatchString(path) || reCnDelete.MatchString(path)
	case "POST":
		return reUpdate.MatchString(path) || rePause.MatchString(path) || reRename.MatchString(path) || reContainer.MatchString(path) && !strings.HasSuffix(path, "/json") || reCnContainer.MatchString(path) && !strings.HasSuffix(path, "/json") || reConnect.MatchString(path) || reExecNew.MatchString(path) || reCnExecNew.MatchString(path) || reExecStart.MatchString(path)
	}
	return false
}

// rawAnswer takes the daemon's answer as bytes (bounded like every answer), for an answer that is not one JSON value.
type rawAnswer []byte

// eventsMaxWindow bounds the events call's window (seconds): a run's wall-clock cap is far below it, and a longer one is not the provider's.
const eventsMaxWindow = 7 * 24 * 3600

var reWhole = regexp.MustCompile(`^[0-9]{1,12}$`)

// eventsQueryOK is true only for the one events query of FIX-2267: `since` and `until` whole seconds (until not before since, a window of at most eventsMaxWindow) and `filters`
// exactly type=container, event=oom and one harness container of a workspace. With until set the daemon answers what it has and ends the answer; without it the stream would hold the
// connection. No other container's events, no other kind of event.
func eventsQueryOK(q url.Values) bool {
	if len(q) != 3 || len(q["since"]) != 1 || len(q["until"]) != 1 || len(q["filters"]) != 1 || !reWhole.MatchString(q.Get("since")) || !reWhole.MatchString(q.Get("until")) {
		return false
	}
	since, _ := strconv.ParseInt(q.Get("since"), 10, 64)
	until, _ := strconv.ParseInt(q.Get("until"), 10, 64)
	if until < since || until-since > eventsMaxWindow {
		return false
	}
	var f map[string][]string
	dec := json.NewDecoder(strings.NewReader(q.Get("filters")))
	if dec.Decode(&f) != nil || dec.More() || len(f) != 3 {
		return false
	}
	c := f["container"]
	return len(f["type"]) == 1 && f["type"][0] == "container" && len(f["event"]) == 1 && f["event"][0] == "oom" && len(c) == 1 && reHarness.MatchString(c[0])
}

var reHarness = regexp.MustCompile(`^cirak-ws-ws_[a-z2-7]{26}$`)

type daemonEvent struct {
	Type     string `json:"Type"`
	Action   string `json:"Action"`
	TimeNano int64  `json:"timeNano"`
	Actor    struct {
		Attributes map[string]string `json:"Attributes"`
	} `json:"Actor"`
}

// OOMEvents counts the daemon's `oom` events of a workspace's harness container between from and to (FIX-2267, review #2272 P2-1): the daemon emits one for each out-of-memory kill
// of a process of the container, whereas the container's OOMKilled flag stays true until its next start. The window is asked in whole seconds (from rounded down, to rounded up) and
// every event is checked again here (its kind, its container, its time inside [from, to] to the nanosecond), so nothing outside the run's window counts. An answer that cannot be read
// is an error: the caller says nothing about memory then.
func (e *Engine) OOMEvents(ctx context.Context, name string, from, to time.Time) (int, error) {
	until := to.Unix()
	if to.After(time.Unix(until, 0)) {
		until++
	}
	filters, _ := json.Marshal(map[string][]string{"type": {"container"}, "event": {"oom"}, "container": {name}})
	var raw rawAnswer
	if err := e.call(ctx, http.MethodGet, "/events", url.Values{"since": {strconv.FormatInt(from.Unix(), 10)}, "until": {strconv.FormatInt(until, 10)}, "filters": {string(filters)}}, nil, &raw); err != nil {
		return 0, err
	}
	n := 0
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		var ev daemonEvent
		err := dec.Decode(&ev)
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return 0, errors.New("the daemon's answer is not understood")
		}
		if ev.Type == "container" && ev.Action == "oom" && ev.Actor.Attributes["name"] == name && ev.TimeNano >= from.UnixNano() && ev.TimeNano <= to.UnixNano() {
			n++
		}
	}
}

// statsQueryOK is true only for `?stream=false&one-shot=true`: a single sample, never the stream (which would hold the connection) and no other parameter.
func statsQueryOK(q url.Values) bool {
	return len(q) == 2 && len(q["stream"]) == 1 && q.Get("stream") == "false" && len(q["one-shot"]) == 1 && q.Get("one-shot") == "true"
}

// UpdateBody is the closed body of the update of a workspace's container (ADR-022 A2 5.2): the four values a limit changes, all four every time, so the daemon is never left to merge or to
// default one (a memory raised over an older swap is one call with both).
type UpdateBody struct {
	Memory     int64 `json:"Memory"`
	MemorySwap int64 `json:"MemorySwap"`
	NanoCpus   int64 `json:"NanoCpus"`
	PidsLimit  int64 `json:"PidsLimit"`
}

// updateBodyOK is true only for exactly the four keys of UpdateBody, each a whole number inside the code's bounds (memory 1 MiB to 32 GiB, never 0 = unlimited; swap the memory itself, or -1 where the
// daemon has no swap accounting; whole CPUs 1 to 8; processes 1 to 4096, never -1 = unlimited), checked on the bytes that are about to be sent.
func updateBodyOK(raw []byte) bool {
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if len(raw) == 0 || dec.Decode(&m) != nil || dec.More() || len(m) != 4 {
		return false
	}
	v := map[string]int64{}
	for _, k := range []string{"Memory", "MemorySwap", "NanoCpus", "PidsLimit"} {
		n, ok := m[k].(json.Number) // a number token only: a quoted string is not one
		if !ok {
			return false
		}
		i, err := n.Int64()
		if err != nil {
			return false
		}
		v[k] = i
	}
	const mib, gib = int64(1) << 20, int64(1) << 30
	return v["Memory"] >= mib && v["Memory"] <= 32*gib && (v["MemorySwap"] == v["Memory"] || v["MemorySwap"] == -1) &&
		v["NanoCpus"] >= 1_000_000_000 && v["NanoCpus"] <= 8_000_000_000 && v["NanoCpus"]%1_000_000_000 == 0 && v["PidsLimit"] >= 1 && v["PidsLimit"] <= 4096
}

// renameQueryOK is true only for `?name=<n>` and nothing else, where n is the same workspace's harness container under one of its three names and not the name it already has: a
// container is never given another workspace's name, a proxy's name or any name of the daemon's.
func renameQueryOK(path string, q url.Values) bool {
	m := reRename.FindStringSubmatch(path)
	if m == nil || len(q) != 1 || len(q["name"]) != 1 {
		return false
	}
	n := q.Get("name")
	return n != m[1]+m[2] && (n == m[1] || n == m[1]+"-new" || n == m[1]+"-old")
}

// connectBodyOK is true only for {"Container":"cirak-px-<id>"} on /networks/cirak-eg-<id>/connect: one key, spelled exactly, one string, the proxy of the same workspace.
func connectBodyOK(path string, raw []byte) bool {
	id := strings.TrimSuffix(strings.TrimPrefix(path, "/networks/cirak-eg-"), "/connect")
	var m map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &m) != nil || len(m) != 1 {
		return false
	}
	c, ok := m["Container"].(string)
	return ok && c == "cirak-px-"+id
}

var errNotAllowed = errors.New("the call is not one the provider may make")

// NewEngine dials only the given socket, whatever the URL says, and runs check on **every new connection** before a byte is sent (review #1162 F2): a connection that does
// not pass is closed. Keep-alives are off, so every request is a new connection and is checked.
func NewEngine(socket string, check func(net.Conn) error) *Engine {
	dial := func(ctx context.Context) (net.Conn, error) {
		c, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", socket)
		if err != nil {
			return nil, err
		}
		if err := check(c); err != nil {
			_ = c.Close()
			return nil, err
		}
		return c, nil
	}
	tr := &http.Transport{
		DialContext:           func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
		ResponseHeaderTimeout: callTimeout,
		DisableKeepAlives:     true,
	}
	return &Engine{c: &http.Client{Transport: tr, Timeout: callTimeout + 10*time.Second}, dial: dial}
}

type engineError struct{ Status int }

// filterRefusalText is what the filter (cirak docker-filter) writes in the body of a refusal; the daemon never says it.
const filterRefusalText = "refused by the filter"

func (e *engineError) Error() string { return fmt.Sprintf("the daemon answered %d", e.Status) }

// call makes one request. The daemon's own error text is read (bounded) and dropped: only the status leaves.
func (e *Engine) call(ctx context.Context, method, path string, q url.Values, in, out any) error {
	if !allowed(method, path) || method == "DELETE" && len(q) > 0 || reRename.MatchString(path) && !renameQueryOK(path, q) || reTop.MatchString(path) && !topQueryOK(q) || reStats.MatchString(path) && !statsQueryOK(q) || reUpdate.MatchString(path) && len(q) > 0 || rePause.MatchString(path) && (len(q) > 0 || in != nil) || path == "/events" && !eventsQueryOK(q) {
		e.refused.Add(1)
		return errNotAllowed
	}
	var body io.Reader
	var raw []byte
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		raw = b
		// a create body with a port binding of any kind (loopback included) is never sent, whoever built it (7.4)
		if method == http.MethodPost && path == "/containers/create" && CheckNoPorts(b) != nil {
			e.refused.Add(1)
			return errNotAllowed
		}
		body = bytes.NewReader(b)
	}
	// the connect call's body is bound too (review #1169 F2): the container is exactly the proxy of the network's own workspace
	if method == http.MethodPost && reConnect.MatchString(path) && !connectBodyOK(path, raw) {
		e.refused.Add(1)
		return errNotAllowed
	}
	// the update's body is closed (LIMITS-2): four numbers of the bounds below and nothing else, whoever built it
	if method == http.MethodPost && reUpdate.MatchString(path) && !updateBodyOK(raw) {
		e.refused.Add(1)
		return errNotAllowed
	}
	u := "http://docker/" + e.version() + path
	if path == "/version" {
		// the one call without the version prefix (task #1755): a daemon that refuses v1.44 still answers it with its own range, so the refusal can be named
		u = "http://docker/version"
	}
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.c.Do(req)
	if err != nil {
		var we *workspace.Error
		if errors.As(err, &we) {
			return we // a connection whose peer is not the socket's owner (a closed reason of its own)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("the daemon cannot be reached")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxEngineBody+1))
	if err != nil || len(data) > maxEngineBody {
		return errors.New("the daemon's answer cannot be read")
	}
	if resp.StatusCode == http.StatusForbidden && bytes.Contains(data, []byte(filterRefusalText)) { // TRIAL-FIX-9: the filter's own answer, not the daemon's: a closed reason of its own and one line, never the filter's body
		log.Printf("workspace: the filter refused %s %s (status 403): its own log names the rule", method, RouteOf(path))
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonFilterRefused}
	}
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotModified {
		return &engineError{Status: resp.StatusCode}
	}
	if resp.StatusCode == http.StatusNotModified {
		return &engineError{Status: resp.StatusCode}
	}
	if raw, ok := out.(*rawAnswer); ok {
		*raw = data // a stream of JSON objects (the events call), read by its caller
		return nil
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return errors.New("the daemon's answer is not understood")
		}
	}
	return nil
}

type info struct {
	SecurityOptions []string `json:"SecurityOptions"`
	// SwapLimit is whether the daemon's kernel accounts swap (moby api/types/system.Info). Without it the daemon stores MemorySwap -1 for a container that was asked for a memory limit
	// (verifyPlatformContainerResources: "Memory limited without swap"), so the pinned value is -1 there and the memory limit (no swap above it) otherwise (LIMITS-1, FIX-2022-2).
	SwapLimit bool `json:"SwapLimit"`
}

func (e *Engine) Info(ctx context.Context) (info, error) {
	var i info
	return i, e.call(ctx, http.MethodGet, "/info", nil, nil, &i)
}

type versionInfo struct {
	APIVersion    string `json:"ApiVersion"`
	MinAPIVersion string `json:"MinAPIVersion"`
}

// Version reads the daemon's Engine API range (GET /version, without a version prefix). It is asked only to name a refusal and by `cirak config check --daemon-socket`.
func (e *Engine) Version(ctx context.Context) (APIRange, error) {
	var v versionInfo
	if err := e.call(ctx, http.MethodGet, "/version", nil, nil, &v); err != nil {
		return APIRange{}, err
	}
	r := APIRange{Min: v.MinAPIVersion, Max: v.APIVersion}
	if _, ok := apiNumber(r.Min); !ok {
		return APIRange{}, errors.New("the daemon's answer is not understood")
	}
	if _, ok := apiNumber(r.Max); !ok {
		return APIRange{}, errors.New("the daemon's answer is not understood")
	}
	return r, nil
}

type imageInfo struct {
	Config struct {
		User string `json:"User"`
	} `json:"Config"`
}

// InspectImage reads an image the daemon already has. There is no pull: the Bridge never pulls (7.3).
func (e *Engine) InspectImage(ctx context.Context, ref string) (imageInfo, error) {
	var i imageInfo
	return i, e.call(ctx, http.MethodGet, "/images/"+ref+"/json", nil, nil, &i)
}

func (e *Engine) CreateNetwork(ctx context.Context, name string, labels map[string]string, internal bool) error {
	return e.call(ctx, http.MethodPost, "/networks/create", nil, map[string]any{"Name": name, "Driver": "bridge", "Internal": internal, "Labels": labels}, nil)
}

// ConnectNetwork joins a container to a network (only a proxy joins its own workspace's egress network, which the allowlist enforces).
func (e *Engine) ConnectNetwork(ctx context.Context, network, container string) error {
	return e.call(ctx, http.MethodPost, "/networks/"+network+"/connect", nil, map[string]string{"Container": container}, nil)
}

func (e *Engine) CreateContainer(ctx context.Context, name string, body ContainerBody) error {
	if e.vm != nil { // DOCKER-1b: no path of the host is ever sent
		b, err := e.vm.rewrite(body)
		if err != nil {
			e.refused.Add(1)
			return errNotAllowed
		}
		body = b
	}
	return e.call(ctx, http.MethodPost, "/containers/create", url.Values{"name": {name}}, body, nil)
}

// UpdateContainer changes the limits of a workspace's harness container in place (the allowlist and updateBodyOK bound the call).
func (e *Engine) UpdateContainer(ctx context.Context, name string, body UpdateBody) error {
	return e.call(ctx, http.MethodPost, "/containers/"+name+"/update", nil, body, nil)
}

// statsInfo is what the one-shot stats are read for: the memory in use and the processes, nothing else.
type statsInfo struct {
	MemoryStats struct {
		Usage uint64            `json:"usage"`
		Stats map[string]uint64 `json:"stats"`
	} `json:"memory_stats"`
	PidsStats struct {
		Current uint64 `json:"current"`
	} `json:"pids_stats"`
}

// Stats is one sample of a workspace's harness container (GET /containers/{name}/stats?stream=false&one-shot=true).
func (e *Engine) Stats(ctx context.Context, name string) (statsInfo, error) {
	var s statsInfo
	return s, e.call(ctx, http.MethodGet, "/containers/"+name+"/stats", url.Values{"stream": {"false"}, "one-shot": {"true"}}, nil, &s)
}

func (e *Engine) StartContainer(ctx context.Context, name string) error {
	return e.call(ctx, http.MethodPost, "/containers/"+name+"/start", nil, nil, nil)
}

func (e *Engine) StopContainer(ctx context.Context, name string) error {
	return e.call(ctx, http.MethodPost, "/containers/"+name+"/stop", url.Values{"t": {"10"}}, nil, nil)
}

// PauseContainer and UnpauseContainer (FREEZE, task #2749) freeze and thaw every process of a workspace's own harness container: nothing is killed and nothing can write meanwhile. The
// allowlist knows no other name and no query; a daemon that cannot (rootless without cgroup v2) answers an error, and the caller falls back to today's refusal.
func (e *Engine) PauseContainer(ctx context.Context, name string) error {
	return e.call(ctx, http.MethodPost, "/containers/"+name+"/pause", nil, nil, nil)
}

func (e *Engine) UnpauseContainer(ctx context.Context, name string) error {
	return e.call(ctx, http.MethodPost, "/containers/"+name+"/unpause", nil, nil, nil)
}

// RenameContainer gives a workspace's harness container another of its three names (renameQueryOK): the step of a replacement that is a single call to the daemon.
func (e *Engine) RenameContainer(ctx context.Context, from, to string) error {
	return e.call(ctx, http.MethodPost, "/containers/"+from+"/rename", url.Values{"name": {to}}, nil, nil)
}

// DeleteContainer and DeleteNetwork are W6's only removals: a workspace's own container and network, with no query at all (a running container is refused by the daemon, and no
// volume goes with it); the allowlist refuses anything else.
func (e *Engine) DeleteContainer(ctx context.Context, name string) error {
	return e.call(ctx, http.MethodDelete, "/containers/"+name, nil, nil, nil)
}

func (e *Engine) DeleteNetwork(ctx context.Context, name string) error {
	return e.call(ctx, http.MethodDelete, "/networks/"+name, nil, nil, nil)
}

type networkInfo struct {
	Internal bool              `json:"Internal"`
	Labels   map[string]string `json:"Labels"`
}

func (e *Engine) InspectNetwork(ctx context.Context, name string) (networkInfo, error) {
	var n networkInfo
	return n, e.call(ctx, http.MethodGet, "/networks/"+name, nil, nil, &n)
}

type containerInfo struct {
	State struct {
		Status string `json:"Status"`
		// StartedAt is when the daemon last started the container ("0001-01-01T00:00:00Z" for one that never ran): the removal compares it with its own start (FIX-2063).
		StartedAt string `json:"StartedAt"`
		Pid       int    `json:"Pid"` // the container's first process, as the daemon numbers it (the reap witness, reap.go)
		// ExitCode is the main process's exit code of a container that has ended (IDLE-MAIN: 125 is the wrapper's own refusal of a command line it does not know).
		ExitCode int `json:"ExitCode"`
		// OOMKilled is the daemon's flag that the kernel ended a process of the container for memory. It is a flag of the CONTAINER, not of a run: it stays true from the first
		// out-of-memory kill until the container's next start, so it cannot say a later kill happened; the provider reads the daemon's oom events instead (FIX-2267).
		OOMKilled bool `json:"OOMKilled"`
	} `json:"State"`
	ExecIDs json.RawMessage `json:"ExecIDs"` // absent when the daemon cannot list them; null when there are none
	Mounts  []mountPoint    `json:"Mounts"`  // what the daemon reports as mounted in the container
	Config  struct {
		Labels map[string]string `json:"Labels"`
		User   string            `json:"User"`
		Env    []string          `json:"Env"` // the container's own environment (HOME-CACHE: the work check reads the cache names)
		// Cmd and Entrypoint are the container's main process as the daemon reports it (IDLE-MAIN, D118): the work check reads them, no other code does.
		Cmd        []string `json:"Cmd"`
		Entrypoint []string `json:"Entrypoint"`
	} `json:"Config"`
	// HostConfig is what the daemon reports of the container's own settings: the rights check of WS-WRITE reads them, no other code does.
	HostConfig struct {
		Privileged     bool              `json:"Privileged"`
		CapAdd         []string          `json:"CapAdd"`
		CapDrop        []string          `json:"CapDrop"`
		SecurityOpt    []string          `json:"SecurityOpt"`
		ReadonlyRootfs bool              `json:"ReadonlyRootfs"`
		NetworkMode    string            `json:"NetworkMode"`
		PidMode        string            `json:"PidMode"`
		IpcMode        string            `json:"IpcMode"`
		UsernsMode     string            `json:"UsernsMode"`
		Devices        json.RawMessage   `json:"Devices"`
		Binds          []string          `json:"Binds"`
		Tmpfs          map[string]string `json:"Tmpfs"`
		// LIMITS-1 (D139 DQ-8): the limits the container carries; the work check compares them with the record's
		Memory     int64 `json:"Memory"`
		MemorySwap int64 `json:"MemorySwap"`
		NanoCpus   int64 `json:"NanoCpus"`
		PidsLimit  int   `json:"PidsLimit"`
	} `json:"HostConfig"`
}

type mountPoint struct {
	Type        string `json:"Type"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	RW          bool   `json:"RW"`
}

func (e *Engine) InspectContainer(ctx context.Context, name string) (containerInfo, error) {
	var c containerInfo
	return c, e.call(ctx, http.MethodGet, "/containers/"+name+"/json", nil, nil, &c)
}

type listed struct {
	Names  []string          `json:"Names"`
	Labels map[string]string `json:"Labels"`
	State  string            `json:"State"`
}

// ListByLabel lists every container (running or not) that has the label key=value.
func (e *Engine) ListByLabel(ctx context.Context, key, value string) ([]listed, error) {
	f, _ := json.Marshal(map[string][]string{"label": {key + "=" + value}})
	var out []listed
	return out, e.call(ctx, http.MethodGet, "/containers/json", url.Values{"all": {"1"}, "filters": {string(f)}}, nil, &out)
}

// ExecBody is the whole body of an exec create (W4): the closed environment and working directory of the Spec, the wrapper's command line, the three streams attached and
// no terminal. It has no field for a user, a privilege or a detach key: the exec runs as the container's own user.
type ExecBody struct {
	AttachStdin  bool     `json:"AttachStdin"`
	AttachStdout bool     `json:"AttachStdout"`
	AttachStderr bool     `json:"AttachStderr"`
	Tty          bool     `json:"Tty"`
	Env          []string `json:"Env"`
	WorkingDir   string   `json:"WorkingDir"`
	Cmd          []string `json:"Cmd"`
}

// CreateExec makes an exec instance in the workspace's own container and returns its id (64 hex digits, or an error).
func (e *Engine) CreateExec(ctx context.Context, container string, body ExecBody) (string, error) {
	var out struct {
		ID string `json:"Id"`
	}
	if err := e.call(ctx, http.MethodPost, "/containers/"+container+"/exec", nil, body, &out); err != nil {
		return "", err
	}
	if !reExecID.MatchString(out.ID) {
		return "", errors.New("the daemon's exec id is not understood")
	}
	return out.ID, nil
}

type execInfo struct {
	Running  bool `json:"Running"`
	ExitCode int  `json:"ExitCode"`
	Pid      int  `json:"Pid"`
}

// InspectExec reads an exec instance's state.
func (e *Engine) InspectExec(ctx context.Context, id string) (execInfo, error) {
	var i execInfo
	return i, e.call(ctx, http.MethodGet, "/exec/"+id+"/json", nil, nil, &i)
}

// StartExec starts an exec instance attached: the connection is upgraded (101) and becomes the raw stream, the exec's stdin one way and its multiplexed stdout and stderr
// the other. It is a connection of its own, made by the same dial and peer check as every call, with no deadline: the run cap is the wrapper's, in the container.
func (e *Engine) StartExec(ctx context.Context, id string) (net.Conn, *bufio.Reader, error) {
	return e.startExec(ctx, id, false)
}

// StartExecTTY is StartExec with a pseudo-terminal (CN2: the login helper's one exec). The stream is raw (not multiplexed) and carries input and output; every other caller keeps
// StartExec and its `"Tty":false`.
func (e *Engine) StartExecTTY(ctx context.Context, id string) (net.Conn, *bufio.Reader, error) {
	return e.startExec(ctx, id, true)
}

func (e *Engine) startExec(ctx context.Context, id string, tty bool) (net.Conn, *bufio.Reader, error) {
	path := "/exec/" + id + "/start"
	if !allowed(http.MethodPost, path) {
		e.refused.Add(1)
		return nil, nil, errNotAllowed
	}
	conn, err := e.dial(ctx)
	if err != nil {
		var we *workspace.Error
		if errors.As(err, &we) {
			return nil, nil, we
		}
		return nil, nil, errors.New("the daemon cannot be reached")
	}
	body := `{"Detach":false,"Tty":false}`
	if tty {
		body = `{"Detach":false,"Tty":true}`
	}
	req := "POST /" + e.version() + path + " HTTP/1.1\r\nHost: docker\r\nContent-Type: application/json\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n" +
		"Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body
	_ = conn.SetDeadline(time.Now().Add(callTimeout))
	if _, err := io.WriteString(conn, req); err != nil {
		_ = conn.Close()
		return nil, nil, errors.New("the daemon cannot be reached")
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodPost})
	if err != nil {
		_ = conn.Close()
		return nil, nil, errors.New("the daemon's answer cannot be read")
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		return nil, nil, &engineError{Status: resp.StatusCode}
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, br, nil
}

// CreateConnectContainer makes the login helper's container (CN2). The name must be the helper's own (`cirak-cn-` and 26 base32 characters) and the body is the closed ConnectBody.
func (e *Engine) CreateConnectContainer(ctx context.Context, name string, body ConnectBody) error {
	if !reCnName.MatchString(name) {
		e.refused.Add(1)
		return errNotAllowed
	}
	return e.call(ctx, http.MethodPost, "/containers/create", url.Values{"name": {name}}, body, nil)
}

// ListConnectContainers lists the names of every container labelled `cirak.connect=1` (running or not) that has the helper's own name shape.
func (e *Engine) ListConnectContainers(ctx context.Context) ([]string, error) {
	l, err := e.ListByLabel(ctx, "cirak.connect", "1")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range l {
		for _, n := range c.Names {
			if n = strings.TrimPrefix(n, "/"); reCnName.MatchString(n) {
				out = append(out, n)
			}
		}
	}
	return out, nil
}
