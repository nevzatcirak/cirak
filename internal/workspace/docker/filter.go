package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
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

	mu       sync.Mutex
	admitted []string
	refused  []string
	rules    []string // the rule that refused each call, in order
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
	filterVersion  = regexp.MustCompile(`^/v[0-9]+\.[0-9]+(/.*)$`)
	filterImage    = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:-]*@sha256:[0-9a-f]{64}$`)
	filterUser     = regexp.MustCompile(`^[1-9][0-9]*(:[0-9]+)?$`)
	filterCreateNm = regexp.MustCompile(`^(cirak-(ws|px|clean|export)-ws_[a-z2-7]{26}(-new|-old)?|cirak-cn-[a-z2-7]{26})$`)
	filterNetNm    = regexp.MustCompile(`^cirak-(ws|eg)-ws_[a-z2-7]{26}$`)
	filterStartNm  = regexp.MustCompile(`^/containers/(cirak-(ws|px|clean|export)-ws_[a-z2-7]{26}(-new|-old)?|cirak-cn-[a-z2-7]{26})/start$`)
)

// filterTargets are the container paths the provider mounts (BuildBody) and nothing else.
var filterTargets = map[string]bool{
	"/work": true, "/home/ws/.claude": true, "/home/ws/.claude/settings.json": true, GitConfigPath: true, ContainerCache: true, "/run/secrets/opencode": true,
	wsrun.CodeDataDir: true, AppsMount: true,
}

// Admit says which rule refuses a call, or "" when it passes.
func (f *Filter) Admit(method, rawPath, rawQuery string, body []byte) string {
	path := rawPath
	if m := filterVersion.FindStringSubmatch(rawPath); m != nil {
		path = m[1]
	}
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "query"
	}
	if f.rule("allowlist") && (!allowed(method, path) || method == "DELETE" && len(q) > 0 || reRename.MatchString(path) && !renameQueryOK(path, q) || reTop.MatchString(path) && !topQueryOK(q) ||
		reStats.MatchString(path) && !statsQueryOK(q) || reUpdate.MatchString(path) && len(q) > 0 || path == "/events" && !eventsQueryOK(q)) {
		return "allowlist"
	}
	if f.rule("update-body") && reUpdate.MatchString(path) && !updateBodyOK(body) {
		return "update-body"
	}
	switch {
	case method == "POST" && path == "/containers/create":
		if f.rule("name-query") && (len(q) != 1 || !filterCreateNm.MatchString(q.Get("name"))) {
			return "name-query"
		}
		return f.createBody(body)
	case method == "POST" && path == "/networks/create":
		return f.networkBody(body)
	case method == "POST" && reExecNew.MatchString(path):
		return f.execBody(body)
	case method == "POST" && reExecStart.MatchString(path):
		return f.execStartBody(body)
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
	if n, _ := b["Name"].(string); !filterNetNm.MatchString(n) || b["Driver"] != "bridge" {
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
func (f *Filter) createBody(raw []byte) string {
	b, ok := decodeOne(raw, f.rule("body-json"))
	if !ok {
		return "body-json"
	}
	for k := range b {
		switch k {
		case "Image", "User", "Labels", "Env", "HostConfig":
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
	if f.rule("required") {
		for _, k := range []string{"NetworkMode", "CapDrop", "ReadonlyRootfs", "Mounts"} {
			if _, ok := hc[k]; !ok {
				return "required"
			}
		}
	}
	for k, v := range hc {
		switch k {
		case "NetworkMode":
			if s, _ := v.(string); f.rule("network-mode") && !strings.HasPrefix(s, "cirak-ws-") && !strings.HasPrefix(s, "cirak-eg-") {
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
		case "Tmpfs", "PidsLimit", "Memory", "MemorySwap", "NanoCpus", "RestartPolicy":
		case "Mounts":
			ms, _ := v.([]any)
			for _, m := range ms {
				if why := f.mount(m); why != "" {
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
func (f *Filter) mount(m any) string {
	mm, _ := m.(map[string]any)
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
	if f.rule("mount-source") && (!(inState || isApps) || strings.Contains(src, "..") || !filepath.IsAbs(src) || filepath.Clean(src) != src) {
		return "mount-source"
	}
	if f.rule("mount-target") && !filterTargets[tgt] {
		return "mount-target"
	}
	if f.rule("mount-link") && f.rootDir != "" && !noSymlinkBelow(f.rootDir, src) {
		return "mount-link"
	}
	return ""
}

// noSymlinkBelow looks at the file system: every component of src below root exists and is not a symlink. (A check at one moment: the daemon resolves a bind source at the container's
// START, so the filter looks again at start; what remains is the window between that look and the daemon's own resolution, which the record names.)
func noSymlinkBelow(root, src string) bool {
	rel, err := filepath.Rel(root, src)
	if err != nil || strings.HasPrefix(rel, "..") {
		return false
	}
	cur := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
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
}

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
		body, err := io.ReadAll(io.LimitReader(r.Body, filterBodyMax+1))
		key := r.Method + " " + r.URL.Path
		if err != nil || len(body) > filterBodyMax {
			f.note(key, "body-size")
			http.Error(w, `{"message":"refused by the filter"}`, http.StatusForbidden)
			return
		}
		why := f.Admit(r.Method, r.URL.Path, r.URL.RawQuery, body)
		if why == "" && f.rootDir != "" && r.Method == "POST" {
			p := r.URL.Path
			if m := filterVersion.FindStringSubmatch(p); m != nil {
				p = m[1]
			}
			if filterStartNm.MatchString(p) && f.rule("start-link") && !f.startLinksOK(r.Context(), tr, strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/start")) {
				why = "start-link"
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

// startLinksOK reads the container's own mounts from the daemon and runs the link check on each bind source: the daemon resolves a bind at start, not at create. A container the daemon
// cannot show, or a mount that is not a bind under the state directory, is not started.
func (f *Filter) startLinksOK(ctx context.Context, tr http.RoundTripper, name string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://daemon/containers/"+name+"/json", nil)
	if err != nil {
		return false
	}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var info struct {
		Mounts []struct {
			Type   string `json:"Type"`
			Source string `json:"Source"`
		} `json:"Mounts"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, filterBodyMax)).Decode(&info) != nil {
		return false
	}
	for _, m := range info.Mounts {
		if m.Type != "bind" {
			return false
		}
		if f.appsDir != "" && m.Source == f.appsDir {
			continue
		}
		if !strings.HasPrefix(m.Source, f.stateDir+"/") || !noSymlinkBelow(f.rootDir, m.Source) {
			return false
		}
	}
	return true
}

// ServeFilter listens on listen (a unix socket made with mode 0600 for the filter's own user) and serves until ctx ends.
func ServeFilter(ctx context.Context, listen, upstream string, f *Filter) error {
	if listen == "" || upstream == "" || listen == upstream {
		return errors.New("the filter needs two different sockets: its own and the daemon's")
	}
	_ = os.Remove(listen)
	ln, err := net.Listen("unix", listen)
	if err != nil {
		return err
	}
	if err := os.Chmod(listen, 0o600); err != nil { // only the filter's own user; the Bridge's access is the socket check's business (DF-2)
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
