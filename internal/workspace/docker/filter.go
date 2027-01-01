package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// DOCKER-1 / DF-1 (task #2418, ADR-038 A17 sections 2.3 and 2.2a): the filter that is the only holder of the daemon's socket when Cirak runs in a container. It listens on a socket
// of its own and forwards to the daemon's, and it decides BEFORE a byte reaches the daemon: the provider's allowlist itself (`allowed` and the query checks of Engine.call, so the two
// cannot drift), the closed shape of every create, network and exec body, and every bind source under the state directory with no symlink on the way, at create and again at start.
// The proof of the record (filterproof_test.go) runs the provider's whole flow through this code.

// Filter holds the rules. The zero value of `off` is "every rule on": the tests switch one rule off to show that only it refuses its call.
type Filter struct {
	stateDir string
	appsDir  string // the one bind source outside stateDir (VP1), read-only at AppsMount
	rootDir  string // when set, a bind source is looked at on the file system: every component below rootDir must exist and not be a symlink
	off      map[string]bool
	vol      *volumeFilter // DOCKER-1b: volume mode, or nil

	mu       sync.Mutex
	admitted []string
	refused  []string
	rules    []string // the rule that refused each call, in order

	// TRIAL-FIX-9: the filter writes its refusals to its own log (method, route without ids, the rule's name: never a body or a value), at most logMax lines in each minute. now and logf are the
	// clock and the writer (a test sets them); nil is the real ones.
	now     func() time.Time
	logf    func(format string, args ...any)
	logFrom time.Time
	logN    int
}

// volumeFilter is the filter's volume mode (DF-1b): the names of the two volumes it admits mounts of.
type volumeFilter struct{ state, apps string }

// NewVolumeFilter is the filter of volume mode, for a daemon that runs as root: no bind at all; a mount is of the state volume with a Subpath inside the workspace's own part of it, or of the
// parts volume, read-only and whole. The tree is not read (there is none to look at: the daemon owns the volumes), so there is no link check; the Subpath is resolved by the daemon.
func NewVolumeFilter(stateVolume, appsVolume string) *Filter {
	return &Filter{vol: &volumeFilter{state: stateVolume, apps: appsVolume}}
}

// NewFilter makes the filter for one state directory. appsDir is the parts directory mounted read-only at AppsMount ("" for none); rootDir is the root under which the link check looks at
// the files ("" turns the check off, for a filter that cannot see the tree).
func NewFilter(stateDir, appsDir, rootDir string) *Filter {
	return &Filter{stateDir: filepath.Clean(stateDir), appsDir: appsDir, rootDir: rootDir}
}

func (f *Filter) rule(name string) bool { return !f.off[name] }

// filterBodyMax bounds what the filter reads of a request body: the largest body the provider sends is a create, far below it.
const filterBodyMax = 1 << 20

var (
	filterVersion  = regexp.MustCompile(`^/v1\.(2[4-9]|[3-9][0-9])(/.*)$`)
	filterImage    = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:-]*@sha256:[0-9a-f]{64}$`)
	filterUser     = regexp.MustCompile(`^[1-9][0-9]*(:[1-9][0-9]*)?$`)
	filterCreateNm = regexp.MustCompile(`^(cirak-(ws|px|clean|export)-ws_[a-z2-7]{26}(-new|-old)?|cirak-cn-[a-z2-7]{26})$`)
	filterNetNm    = regexp.MustCompile(`^cirak-(ws|eg)-ws_[a-z2-7]{26}$`)
	filterStartNm  = regexp.MustCompile(`^/containers/(cirak-(ws|px|clean|export)-ws_[a-z2-7]{26}(-new|-old)?|cirak-cn-[a-z2-7]{26})/start$`)
)

// filterTargets are the container paths the provider mounts (BuildBody) and nothing else.
var filterTargets = map[string]bool{
	"/work": true, "/home/ws/.claude": true, "/home/ws/.claude/settings.json": true, GitConfigPath: true, ContainerCache: true, "/run/secrets/opencode": true,
	wsrun.CodeDataDir: true, AppsMount: true, gitconfigTarget: true, profOpenCodeTarget: true, wsrun.ExportScratch: true,
}

// filterTargetPrefixes are the targets that end in one file or directory name: a profile's secret (`/run/secrets/<name>`) and what a cleaner empties (`/clean/<dir>`).
var filterTargetPrefixes = []string{secretsTarget, wsrun.CleanMount + "/"}

var filterTargetName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func filterTargetOK(t string) bool {
	if filterTargets[t] {
		return true
	}
	for _, p := range filterTargetPrefixes {
		if strings.HasPrefix(t, p) && filterTargetName.MatchString(strings.TrimPrefix(t, p)) {
			return true
		}
	}
	return false
}

// Admit says which rule refuses a call, or "" when it passes.
func (f *Filter) Admit(method, rawPath, rawQuery string, body []byte) string {
	path := rawPath
	if m := filterVersion.FindStringSubmatch(rawPath); m != nil {
		path = m[2]
	}
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "query"
	}
	if f.rule("allowlist") && (!allowed(method, path) || method == "DELETE" && len(q) > 0 || reRename.MatchString(path) && !renameQueryOK(path, q) || reTop.MatchString(path) && !topQueryOK(q) ||
		reStats.MatchString(path) && !statsQueryOK(q) || reUpdate.MatchString(path) && len(q) > 0 || rePause.MatchString(path) && len(q) > 0 || path == "/events" && !eventsQueryOK(q)) {
		return "allowlist"
	}
	if f.rule("update-body") && reUpdate.MatchString(path) && !updateBodyOK(body) {
		return "update-body"
	}
	if why := f.shape(method, path, q, body); why != "" {
		return why
	}
	switch {
	case method == "POST" && path == "/containers/create":
		if f.rule("name-query") && (len(q) != 1 || !filterCreateNm.MatchString(q.Get("name"))) {
			return "name-query"
		}
		return f.createBody(body, q.Get("name"))
	case method == "POST" && path == "/networks/create":
		return f.networkBody(body)
	case method == "POST" && reExecNew.MatchString(path):
		return f.execBody(body)
	case method == "POST" && reCnExecNew.MatchString(path):
		return f.cnExecBody(body)
	case method == "POST" && reConnect.MatchString(path):
		if f.rule("connect-body") && !connectBodyOK(path, body) {
			return "connect-body"
		}
		return ""
	case method == "POST" && reExecStart.MatchString(path):
		return f.execStartBody(body)
	}
	return ""
}

var (
	reFilterStop = regexp.MustCompile(`^/containers/cirak-(ws|px|clean|export)-ws_[a-z2-7]{26}/stop$`)
	reFilterNm   = regexp.MustCompile(`^cirak-(ws|px|clean|export)-(ws_[a-z2-7]{26})(-new|-old)?$`)
	reFilterEg   = regexp.MustCompile(`^cirak-eg-ws_[a-z2-7]{26}$`)
	reTmpfsSize  = regexp.MustCompile(`^size=([0-9]{1,10})([kmg])$`)
	reFilterLbl  = regexp.MustCompile(`^cirak\.[a-z]+=[A-Za-z0-9._:-]{1,128}$`)
	reTmpfsOpts  = regexp.MustCompile(`^[a-z0-9=,]{1,128}$`)
)

// shape is the default of the filter: a call carries a body only where the provider sends one, and a query only where a rule reads it. Every admitted call with something nobody reads is
// refused here (review #2464: the connect body, the helper's exec, the list's filters and the stop's signal were such calls).
func (f *Filter) shape(method, path string, q url.Values, body []byte) string {
	hasBody := method == "POST" && (path == "/containers/create" || path == "/networks/create" || reConnect.MatchString(path) || reExecNew.MatchString(path) || reCnExecNew.MatchString(path) ||
		reUpdate.MatchString(path) || reExecStart.MatchString(path))
	if f.rule("body") && !hasBody && len(bytes.TrimSpace(body)) > 0 {
		return "body"
	}
	if len(q) == 0 || !f.rule("query") {
		return ""
	}
	switch {
	case path == "/events", reStats.MatchString(path), reTop.MatchString(path), reRename.MatchString(path), reUpdate.MatchString(path), path == "/containers/create":
		return "" // read by the rules above and below
	case path == "/containers/json":
		if !listQueryOK(q) {
			return "query"
		}
		return ""
	case reFilterStop.MatchString(path):
		if t := q.Get("t"); len(q) != 1 || !reWhole.MatchString(t) || len(t) > 2 {
			return "query"
		}
		return ""
	}
	return "query"
}

// listQueryOK is the one list the provider asks for: every container (all=1) that has a label of the Bridge's own family, and nothing else.
func listQueryOK(q url.Values) bool {
	if len(q) != 2 || q.Get("all") != "1" {
		return false
	}
	var fl map[string][]string
	if json.Unmarshal([]byte(q.Get("filters")), &fl) != nil || len(fl) != 1 || len(fl["label"]) == 0 {
		return false
	}
	for _, l := range fl["label"] {
		if !reFilterLbl.MatchString(l) {
			return false
		}
	}
	return true
}

// cnExecBody admits the login helper's one exec: exactly the body the provider builds (its command, its environment, a terminal) and no other key (no Privileged, no User).
func (f *Filter) cnExecBody(raw []byte) string {
	if !f.rule("cn-exec-body") {
		return ""
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var b ExecBody
	if dec.Decode(&b) != nil || dec.More() {
		return "cn-exec-body"
	}
	if !(b.AttachStdin && b.AttachStdout && b.AttachStderr && b.Tty) || b.WorkingDir != "" || !slices.Equal(b.Env, connectEnv) || !slices.Equal(b.Cmd, connectCmd) {
		return "cn-exec-body"
	}
	return ""
}

func decodeOne(raw []byte, strict bool) (map[string]any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var b map[string]any
	if dec.Decode(&b) != nil || strict && dec.More() {
		return nil, false
	}
	return b, true
}

// networkBody admits the body of a workspace's network: the four keys CreateNetwork sends, a bridge, an own name.
func (f *Filter) networkBody(raw []byte) string {
	b, ok := decodeOne(raw, f.rule("body-json"))
	if !ok {
		return "network-body"
	}
	if !f.rule("network-body") {
		return ""
	}
	for k := range b {
		switch k {
		case "Name", "Driver", "Internal", "Labels":
		default:
			return "network-body"
		}
	}
	n, _ := b["Name"].(string)
	if !filterNetNm.MatchString(n) || b["Driver"] != "bridge" {
		return "network-body"
	}
	// a workspace's own network is internal (its only way out is its proxy) and the egress network is the one that is not: the key is required and must be that boolean (review #2487 P2-1)
	internal, ok := b["Internal"].(bool)
	if !ok || strings.HasPrefix(n, "cirak-ws-") != internal {
		return "network-body"
	}
	return ""
}

// execBody admits the body of an exec: the seven keys of ExecBody and nothing else (no Privileged, no User, no Detach).
func (f *Filter) execBody(raw []byte) string {
	b, ok := decodeOne(raw, f.rule("body-json"))
	if !ok {
		return "exec-body"
	}
	if !f.rule("exec-body") {
		return ""
	}
	for k := range b {
		switch k {
		case "AttachStdin", "AttachStdout", "AttachStderr", "Tty", "Env", "WorkingDir", "Cmd":
		default:
			return "exec-body"
		}
	}
	return ""
}

// execStartBody admits the body of an exec start: the two keys the provider sends, and never a detached exec (a process the Bridge no longer holds the stream of).
func (f *Filter) execStartBody(raw []byte) string {
	b, ok := decodeOne(raw, true)
	if !ok {
		return "exec-start-body"
	}
	if !f.rule("exec-start-body") {
		return ""
	}
	for k := range b {
		if k != "Detach" && k != "Tty" {
			return "exec-start-body"
		}
	}
	if b["Detach"] != false {
		return "exec-start-body"
	}
	return ""
}

// createBody admits the body of a workspace's container: the keys of section 7.3, required and closed, the flags that make it small, and bind sources inside the state directory.
func (f *Filter) createBody(raw []byte, name string) string {
	b, ok := decodeOne(raw, f.rule("body-json"))
	if !ok {
		return "body-json"
	}
	for k := range b {
		switch k {
		case "Image", "User", "Labels", "Env", "HostConfig":
		case "Cmd": // the idle process, the cleaner's and the exporter's fixed argv: a list of strings, no more
			if a, ok := b[k].([]any); f.rule("cmd") && (!ok || len(a) > filterCmdMax || !allStrings(a)) {
				return "cmd"
			}
		case "Entrypoint": // set only to the empty list: an image's own entrypoint must not wrap the process the provider names
			if a, ok := b[k].([]any); f.rule("entrypoint") && (!ok || len(a) != 0) {
				return "entrypoint"
			}
		default:
			if f.rule("body-key") {
				return "body-key"
			}
		}
	}
	if f.rule("image") {
		if img, _ := b["Image"].(string); !filterImage.MatchString(img) {
			return "image"
		}
	}
	if f.rule("user") {
		if u, _ := b["User"].(string); !filterUser.MatchString(u) {
			return "user"
		}
	}
	hc, _ := b["HostConfig"].(map[string]any)
	if hc == nil {
		return "required"
	}
	id, kind := "", "" // the workspace the container belongs to, from its name: its network and every bind source must be its own (review #2464 P3-3)
	if m := reFilterNm.FindStringSubmatch(name); m != nil {
		kind, id = m[1], m[2]
	}
	cn := strings.HasPrefix(name, "cirak-cn-")
	if f.rule("required") {
		need := []string{"NetworkMode", "CapDrop", "ReadonlyRootfs", "Mounts"}
		if strings.HasPrefix(name, "cirak-cn-") { // the login helper has no bind mount at all (tmpfs only)
			need = need[:3]
		}
		for _, k := range need {
			if _, ok := hc[k]; !ok {
				return "required"
			}
		}
	}
	if f.rule("limits") && !limitsOK(hc, strings.HasPrefix(name, "cirak-ws-")) { // the harness container always carries its limits; a helper may carry none, never an out-of-bound one
		return "limits"
	}
	for k, v := range hc {
		switch k {
		case "NetworkMode":
			s, _ := v.(string)
			var own bool
			switch {
			case cn:
				own = reFilterEg.MatchString(s) // the login helper joins the egress network of the workspace it logs in for (it has no id of its own in its name)
			case id == "":
				own = strings.HasPrefix(s, "cirak-ws-") || strings.HasPrefix(s, "cirak-eg-") // an unnamed create is the name rule's to refuse
			case kind == "ws":
				own = s == "none" || s == "cirak-ws-"+id // a harness container never sits on the egress network: its only way out is its proxy
			case kind == "px":
				own = s == "cirak-ws-"+id // the proxy is made on the workspace network; the Bridge joins it to the egress network by its own connect call
			default: // the cleaner and the exporter have no network
				own = s == "none"
			}
			if f.rule("network-mode") && !own {
				return "network-mode"
			}
		case "CapDrop":
			if f.rule("capdrop") && filterJSON(v) != `["ALL"]` {
				return "capdrop"
			}
		case "ReadonlyRootfs":
			if f.rule("readonly") && v != true {
				return "readonly"
			}
		case "Tmpfs":
			if f.rule("tmpfs") && v != nil && !tmpfsOK(v, cn) {
				return "tmpfs"
			}
		case "RestartPolicy":
			if f.rule("restart-policy") && filterJSON(v) != `{"Name":"no"}` {
				return "restart-policy"
			}
		case "PidsLimit", "Memory", "MemorySwap", "NanoCpus":
		case "SecurityOpt":
			if f.rule("security-opt") && filterJSON(v) != `["no-new-privileges"]` {
				return "security-opt"
			}
		case "AutoRemove":
			if f.rule("auto-remove") && v != true {
				return "auto-remove"
			}
		case "LogConfig":
			if f.rule("log-config") && !logConfigOK(v) {
				return "log-config"
			}
		case "Mounts":
			ms, ok := v.([]any)
			if !ok && v != nil && f.rule("mounts") { // null is no mounts at all
				return "mounts"
			}
			for _, m := range ms {
				if why := f.mount(m, id); why != "" {
					return why
				}
			}
		default: // Privileged, PidMode, IpcMode, UsernsMode, CapAdd, Devices, Binds, SecurityOpt, Sysctls, PortBindings, VolumesFrom, ...: nothing else
			if f.rule("hostconfig-key") {
				return "hostconfig-key"
			}
		}
	}
	return ""
}

// mount admits one mount: a bind with the four keys, a known target, a source in the state directory (or the read-only parts directory) that is not reached through a symlink.
func (f *Filter) mount(m any, id string) string {
	mm, _ := m.(map[string]any)
	if f.vol != nil {
		return f.volumeMount(mm, id)
	}
	if f.rule("mount-type") && mm["Type"] != "bind" {
		return "mount-type"
	}
	for k := range mm {
		switch k {
		case "Type", "Source", "Target", "ReadOnly":
		default:
			if f.rule("mount-key") {
				return "mount-key"
			}
		}
	}
	src, _ := mm["Source"].(string)
	tgt, _ := mm["Target"].(string)
	inState := strings.HasPrefix(src, f.stateDir+"/")
	isApps := f.appsDir != "" && src == f.appsDir && tgt == AppsMount && mm["ReadOnly"] == true
	inState = inState && (id == "" || strings.HasPrefix(src, f.stateDir+"/"+id+"/")) // the workspace's own directory, never another's or the state's own files (an unnamed create is the name rule's)
	if f.rule("mount-source") && (!(inState || isApps) || strings.Contains(src, "..") || !filepath.IsAbs(src) || filepath.Clean(src) != src) {
		return "mount-source"
	}
	if f.rule("mount-target") && !filterTargetOK(tgt) {
		return "mount-target"
	}
	if f.rootDir != "" && !isApps { // the parts directory is outside the state tree and read-only: not the tree Cirak writes
		switch linkLook(f.rootDir, src) {
		case lookUnseen: // TRIAL-FIX-9: "I may not look" is not "it is a link": two answers, two rule names
			if f.rule("mount-unseen") {
				return "mount-unseen"
			}
		case lookLink:
			if f.rule("mount-link") {
				return "mount-link"
			}
		}
	}
	return ""
}

// volumeMount admits one mount in volume mode (DF-1b): of type volume, with the closed keys, of the parts volume (read-only, whole, at the parts' own target) or of the state volume with a
// Subpath that begins with the workspace's own id and a slash, has more after it, and no empty, dot or dot-dot segment, no NUL and no leading slash. Nothing else of VolumeOptions.
func (f *Filter) volumeMount(mm map[string]any, id string) string {
	if f.rule("mount-type") && mm["Type"] != "volume" {
		return "mount-type"
	}
	for k := range mm {
		switch k {
		case "Type", "Source", "Target", "ReadOnly", "VolumeOptions":
		default:
			if f.rule("mount-key") {
				return "mount-key"
			}
		}
	}
	src, _ := mm["Source"].(string)
	tgt, _ := mm["Target"].(string)
	vo, hasVO := mm["VolumeOptions"]
	switch {
	case f.vol.apps != "" && src == f.vol.apps:
		if f.rule("mount-source") && mm["ReadOnly"] != true {
			return "mount-source"
		}
		if hasVO && f.rule("mount-key") {
			return "mount-key"
		}
		if f.rule("mount-target") && tgt != AppsMount {
			return "mount-target"
		}
	case f.vol.state != "" && src == f.vol.state:
		opts, _ := vo.(map[string]any)
		for k := range opts {
			if k != "Subpath" && f.rule("mount-key") {
				return "mount-key"
			}
		}
		sub, _ := opts["Subpath"].(string)
		if f.rule("mount-source") && !ownSubpath(sub, id) {
			return "mount-source"
		}
		if f.rule("mount-target") && !filterTargetOK(tgt) {
			return "mount-target"
		}
	default:
		if f.rule("mount-source") {
			return "mount-source"
		}
	}
	return ""
}

// ownSubpath says sub is a path inside the workspace's own part of the state volume: `<id>/` and more, every segment a plain name, and (FIX-2530, review #2534 P2-1) **never a path inside a
// directory an agent can write**. The daemon resolves a Subpath inside the volume and follows a link it finds there, so a link an agent plants in work/, claude/, opencode/, code/ or cache/
// would lead a mount of one of those paths into another workspace's part of the same volume. The directories of the part are the Bridge's (an agent cannot make or replace one of them), so
// the paths the provider mounts are the part's own directories and files (one segment), and the files of the Bridge's own directory of the profile (profile/ and below); nothing deeper in a
// directory an agent writes.
func ownSubpath(sub, id string) bool {
	if id == "" || !strings.HasPrefix(sub, id+"/") || strings.ContainsRune(sub, 0) {
		return false
	}
	rest := strings.TrimPrefix(sub, id+"/")
	if rest == "" || hasDotSegment(rest) {
		return false
	}
	segs := strings.Split(rest, "/")
	return len(segs) == 1 || bridgeOnlyDirs[segs[0]]
}

// bridgeOnlyDirs are the directories of a workspace's part that only the Bridge can write (no named entry of an agent's user on them): a path below one of them is a path the agent cannot
// make a link in.
var bridgeOnlyDirs = map[string]bool{profileDirName: true}

// noSymlinkBelow looks at the file system: every component of src below root exists and is not a symlink. (A check at one moment: the daemon resolves a bind source at the container's
// START, so the filter looks again at start; what remains is the window between that look and the daemon's own resolution, which the record names.)
func noSymlinkBelow(root, src string) bool { return linkLook(root, src) == lookClear }

// What the link check saw (TRIAL-FIX-9): every component is there and is no link (lookClear), a component is a link or the path is not below the root (lookLink), or a component could not be looked at
// at all, because it is not there or the filter's user may not search its folder (lookUnseen). The two refusals have two rule names, mount-link and mount-unseen.
const (
	lookClear = iota
	lookLink
	lookUnseen
)

func linkLook(root, src string) int {
	rel, err := filepath.Rel(root, src)
	if err != nil || strings.HasPrefix(rel, "..") {
		return lookLink
	}
	cur := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			return lookUnseen
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return lookLink
		}
	}
	return lookClear
}

// filterCmdMax bounds the argv of a create: the longest the provider sends is a handful of words.
const filterCmdMax = 32

// limitsOK is the bound a create must carry (review #2464 P3-1): a memory, a swap equal to it or none, a count of processes and a share of the processors, each inside the bounds of the update
// call. A container with none of them would be unlimited.
func limitsOK(hc map[string]any, required bool) bool {
	num := func(k string) (int64, bool) {
		f, ok := hc[k].(float64)
		return int64(f), ok && f == float64(int64(f))
	}
	mem, ok1 := num("Memory")
	cpu, ok2 := num("NanoCpus")
	pids, ok3 := num("PidsLimit")
	for _, c := range []struct {
		k      string
		ok     bool
		v      int64
		lo, hi int64
	}{{"Memory", ok1, mem, 1 << 20, 32 << 30}, {"NanoCpus", ok2, cpu, 1e8, 8e9}, {"PidsLimit", ok3, pids, 1, 4096}} {
		if _, has := hc[c.k]; has && (!c.ok || c.v < c.lo || c.v > c.hi) || !has && required {
			return false
		}
	}
	if _, has := hc["MemorySwap"]; has {
		if sw, ok := num("MemorySwap"); !ok || sw != mem && sw != -1 && !(sw == 0 && !required) { // a helper leaves it unset (the JSON carries 0); the harness container sets it equal to the memory
			return false
		}
	}
	return true
}

// tmpfsOK admits the tmpfs the provider asks for: /tmp of a workspace's containers, the login helper's two directories, each with a size and never a setuid option.
func tmpfsOK(v any, cn bool) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	for path, o := range m {
		opts, _ := o.(string)
		if cn && path != "/home/cn" && path != "/home/cn/cfg" || !cn && path != "/tmp" || !reTmpfsOpts.MatchString(opts) {
			return false
		}
		size := false
		for _, t := range strings.Split(opts, ",") {
			if t == "suid" {
				return false
			}
			if strings.HasPrefix(t, "size=") {
				m := reTmpfsSize.FindStringSubmatch(t)
				if m == nil {
					return false
				}
				n, _ := strconv.ParseInt(m[1], 10, 64)
				if unit := map[string]int64{"k": 1 << 10, "m": 1 << 20, "g": 1 << 30}[m[2]]; n < 1 || n*unit > 4<<30 {
					return false // a size, in a unit, of at most 4 GiB
				}
				size = true
			}
		}
		if !size {
			return false
		}
	}
	return true
}

func allStrings(a []any) bool {
	for _, e := range a {
		if _, ok := e.(string); !ok {
			return false
		}
	}
	return true
}

// logConfigOK admits the two shapes the provider sends: a bounded json-file log (only the size and the count) or none.
func logConfigOK(v any) bool {
	m, _ := v.(map[string]any)
	switch m["Type"] {
	case "none":
		return len(m) == 1
	case "json-file":
		c, _ := m["Config"].(map[string]any)
		for k, e := range c {
			if _, ok := e.(string); !ok || k != "max-size" && k != "max-file" {
				return false
			}
		}
		for k := range m {
			if k != "Type" && k != "Config" {
				return false
			}
		}
		return true
	}
	return false
}

func (f *Filter) note(key, why string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if why == "" {
		f.admitted = append(f.admitted, key)
		return
	}
	f.refused = append(f.refused, key+" ("+why+")")
	f.rules = append(f.rules, why)
	f.logRefusal(key, why)
}

// filterLogMax is how many refusals the filter writes to its log in a minute; the next one says that more were refused and is the last until the minute ends.
const filterLogMax = 20

// logRefusal writes one line to the filter's own log (TRIAL-FIX-9): the method, the route with every id taken out (an id, a container's or a workspace's name), and the rule's name. Never the body, a
// query or an environment value. f.mu is held.
func (f *Filter) logRefusal(key, why string) {
	now := time.Now
	if f.now != nil {
		now = f.now
	}
	logf := log.Printf
	if f.logf != nil {
		logf = f.logf
	}
	t := now()
	if f.logFrom.IsZero() || t.Sub(f.logFrom) >= time.Minute {
		f.logFrom, f.logN = t, 0
	}
	f.logN++
	switch {
	case f.logN <= filterLogMax:
		method, path, _ := strings.Cut(key, " ")
		logf("filter: refused %s %s (rule %s)", method, RouteOf(path), why)
	case f.logN == filterLogMax+1:
		logf("filter: more refusals in this minute are not written")
	}
}

var (
	routeID   = regexp.MustCompile(`^([0-9a-f]{12,64}|ws_[a-z2-7]{26}|cirak-(ws|px|cn)-.*|cirak-.*_[a-z2-7]{26})$`)
	routeVers = regexp.MustCompile(`^/v[0-9]+\.[0-9]+(/.*)$`)
)

// RouteOf is a request path as it may be written to a log: the API version is cut, and every segment that is an id or a name of Cirak's (a container, a network, a workspace) is `{id}`. What is left is the
// kind of call.
func RouteOf(p string) string {
	if m := routeVers.FindStringSubmatch(p); m != nil {
		p = m[1]
	}
	segs := strings.Split(p, "/")
	for i, s := range segs {
		if routeID.MatchString(s) {
			segs[i] = "{id}"
		}
	}
	out := strings.Map(func(r rune) rune { // a line of a log is one line: no control character (a %0A in a decoded path), and only what prints
		if r < 0x20 || r == 0x7f {
			return '?'
		}
		return r
	}, strings.Join(segs, "/"))
	if len(out) > routeMax {
		out = out[:routeMax] + "..."
	}
	return out
}

// routeMax bounds the route in a log line (TRIAL-FIX-10, P3-3 of #3165): the longest route the provider sends is far below it.
const routeMax = 120

// Handler is the filter's HTTP side: each request is read (bounded), admitted or refused with 403, and the admitted ones are forwarded to the daemon's socket. A container start is looked at
// again (the link check on the container's own bind sources, as the daemon will resolve them at start). The exec start is an upgrade to a raw stream and is passed through both ways.
func (f *Filter) Handler(upstream string) http.Handler {
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", upstream)
	}, DisableKeepAlives: true}
	rp := &httputil.ReverseProxy{
		Director:      func(*http.Request) {},
		Transport:     tr,
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, `{"message":"the daemon cannot be reached"}`, http.StatusBadGateway)
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == FilterIdentityPath && r.URL.RawQuery == "" { // DF-2: the filter's own answer, never forwarded
			f.answerIdentity(w, r, tr, upstream)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, filterBodyMax+1))
		key := r.Method + " " + r.URL.Path
		if err != nil || len(body) > filterBodyMax {
			f.note(key, "body-size")
			http.Error(w, `{"message":"`+filterRefusalText+`"}`, http.StatusForbidden)
			return
		}
		why := f.Admit(r.Method, r.URL.Path, r.URL.RawQuery, body)
		if why == "" && f.rootDir != "" && r.Method == "POST" {
			p := r.URL.Path
			if m := filterVersion.FindStringSubmatch(p); m != nil {
				p = m[2]
			}
			if filterStartNm.MatchString(p) {
				if w := f.startLinks(r.Context(), tr, strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/start")); w != "" && f.rule(w) {
					why = w
				}
			}
		}
		if why != "" {
			f.note(key, why)
			http.Error(w, `{"message":"refused by the filter"}`, http.StatusForbidden)
			return
		}
		f.note(key, "")
		out := r.Clone(r.Context())
		out.URL.Scheme, out.URL.Host = "http", "daemon"
		out.Host = "daemon"
		out.Body = io.NopCloser(bytes.NewReader(body))
		out.ContentLength = int64(len(body))
		out.RequestURI = ""
		rp.ServeHTTP(w, out)
	})
}

// answerIdentity tells the Bridge that this is a filter and what is behind it: the daemon's SecurityOptions (rootless or not) from GET /info, and the owner of the daemon's socket.
func (f *Filter) answerIdentity(w http.ResponseWriter, r *http.Request, tr http.RoundTripper, upstream string) {
	id := FilterIdentity{Filter: true, V: 1, VolumeMode: f.vol != nil}
	id.Unreachable = true // until /info was asked and read: "could not ask" is not "is not rootless" (TRIAL-FIX-4)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "http://daemon/info", nil)
	if err == nil {
		if resp, rerr := tr.RoundTrip(req); rerr == nil {
			var info struct {
				SecurityOptions []string `json:"SecurityOptions"`
			}
			if resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, filterBodyMax)).Decode(&info) == nil {
				id.Unreachable = false
				for _, o := range info.SecurityOptions {
					id.Rootless = id.Rootless || o == "name=rootless"
				}
			}
			resp.Body.Close()
		}
	}
	if i, lerr := OSFS().Lstat(upstream); lerr == nil {
		id.DaemonUID = i.UID
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(id)
}

// startLinksOK reads the container's own mounts from the daemon and runs the link check on each bind source: the daemon resolves a bind at start, not at create. A container the daemon
// cannot show, or a mount that is not a bind under the state directory, is not started.
func (f *Filter) startLinksOK(ctx context.Context, tr http.RoundTripper, name string) bool {
	return f.startLinks(ctx, tr, name) == ""
}

// startLinks is startLinksOK with the word of what it saw: "" (every source is clear), start-link (a link, a source that is not a bind under the state directory, a container the daemon cannot show) or
// start-unseen (a source the filter could not look at: TRIAL-FIX-9).
func (f *Filter) startLinks(ctx context.Context, tr http.RoundTripper, name string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://daemon/containers/"+name+"/json", nil)
	if err != nil {
		return "start-link"
	}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return "start-link"
	}
	defer resp.Body.Close()
	var info struct {
		Mounts []struct {
			Type   string `json:"Type"`
			Source string `json:"Source"`
		} `json:"Mounts"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, filterBodyMax)).Decode(&info) != nil {
		return "start-link"
	}
	for _, m := range info.Mounts {
		if m.Type != "bind" {
			return "start-link"
		}
		if f.appsDir != "" && m.Source == f.appsDir {
			continue
		}
		if !strings.HasPrefix(m.Source, f.stateDir+"/") {
			return "start-link"
		}
		switch linkLook(f.rootDir, m.Source) {
		case lookLink:
			return "start-link"
		case lookUnseen:
			return "start-unseen"
		}
	}
	return ""
}

// ServeFilter listens on listen (a unix socket made with mode 0600 for the filter's own user, or 0660 with the group socketGID when that is not negative) and serves until ctx ends.
func ServeFilter(ctx context.Context, listen, upstream string, f *Filter, socketGID int) error {
	if listen == "" || upstream == "" || listen == upstream {
		return errors.New("the filter needs two different sockets: its own and the daemon's")
	}
	_ = os.Remove(listen)
	ln, err := net.Listen("unix", listen)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o600) // only the filter's own user, unless a group is named: then that group too (the Bridge's container is in it; DF-2 accepts the socket by its owner, not by a list)
	if socketGID >= 0 {
		if err := os.Chown(listen, -1, socketGID); err != nil { // the filter must be a member of that group: no capability is needed to give a file to one's own group
			_ = ln.Close()
			return err
		}
		mode = 0o660
	}
	if err := os.Chmod(listen, mode); err != nil {
		_ = ln.Close()
		return err
	}
	srv := &http.Server{Handler: f.Handler(upstream), ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func filterJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// Refused is what the filter refused so far, each as "METHOD path (rule)".
func (f *Filter) Refused() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.refused...)
}

// AdmittedCount is how many calls the filter let through so far.
func (f *Filter) AdmittedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.admitted)
}
