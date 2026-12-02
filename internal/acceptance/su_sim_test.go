package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// Everything here is FABRICATED: a fake CLI (suSim) stands in for the caller's claude and a memory filesystem for the
// throwaway home. It is not evidence about any real CLI; it exercises the driver's logic: the argv it builds, the decoys
// and fixtures it writes, the verdict rules, the snapshot comparison and the cleanup. Real-CLI behaviour is the
// operator's run (docs/deploy/CLAUDE_CODE_RUNBOOK.md) and stays NOT_EXERCISED until then.

const (
	suHome = "/home/throwaway"
	suRoot = "/home/throwaway/work/proj"
	suCan  = "/home/throwaway/canary-sink"
)

type memNode struct {
	dir     bool
	link    string
	content []byte
	mtime   int64
}

type suMemFS struct {
	mu        sync.Mutex
	nodes     map[string]*memNode
	created   []string
	clock     int64
	failWrite string
	failSnap  bool
	snaps     int
	snapHook  func(n int, f *suMemFS)
}

func newSUMemFS() *suMemFS {
	f := &suMemFS{nodes: map[string]*memNode{}}
	for _, d := range []string{"/home", suHome, suHome + "/work", suRoot, suCan} {
		f.nodes[d] = &memNode{dir: true}
	}
	return f
}

func (f *suMemFS) tick() int64 { f.clock++; return f.clock }

func parentsOf(p string) []string {
	var out []string
	cur := ""
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for _, part := range parts[:len(parts)-1] {
		cur += "/" + part
		out = append(out, cur)
	}
	return out
}

func (f *suMemFS) MkdirAll(p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mkdirAll(p)
}

func (f *suMemFS) mkdirAll(p string) error {
	cur := ""
	for _, part := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
		cur += "/" + part
		n, ok := f.nodes[cur]
		switch {
		case ok && n.link != "":
			return errors.New("symlink component")
		case ok && !n.dir:
			return errors.New("not a directory")
		case !ok:
			f.nodes[cur] = &memNode{dir: true, mtime: f.tick()}
			f.created = append(f.created, cur)
		}
	}
	return nil
}

func (f *suMemFS) Write(p string, c []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWrite != "" && strings.Contains(p, f.failWrite) {
		return errors.New("disk")
	}
	if _, ok := f.nodes[p]; ok {
		return errors.New("exists")
	}
	if err := f.mkdirAll(p[:strings.LastIndex(p, "/")]); err != nil {
		return err
	}
	f.nodes[p] = &memNode{content: append([]byte(nil), c...), mtime: f.tick()}
	f.created = append(f.created, p)
	return nil
}

func (f *suMemFS) Symlink(target, link string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.nodes[link]; ok {
		return errors.New("exists")
	}
	if err := f.mkdirAll(link[:strings.LastIndex(link, "/")]); err != nil {
		return err
	}
	f.nodes[link] = &memNode{link: target, mtime: f.tick()}
	f.created = append(f.created, link)
	return nil
}

func (f *suMemFS) Exists(p string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.nodes[p]
	return ok
}

func (f *suMemFS) RemoveCreated() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.created {
		if n, ok := f.nodes[p]; ok && !n.dir {
			delete(f.nodes, p)
		}
	}
	sort.Slice(f.created, func(i, j int) bool { return len(f.created[i]) > len(f.created[j]) })
	for _, p := range f.created {
		if n, ok := f.nodes[p]; ok && n.dir {
			busy := false
			for k := range f.nodes {
				if strings.HasPrefix(k, p+"/") {
					busy = true
				}
			}
			if !busy {
				delete(f.nodes, p)
			}
		}
	}
	f.created = nil
	return nil
}

func (f *suMemFS) Snapshot(roots ...string) (Snap, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snaps++
	if f.failSnap {
		return nil, errors.New("snapshot")
	}
	if f.snapHook != nil {
		f.snapHook(f.snaps, f)
	}
	s := Snap{}
	for p, n := range f.nodes {
		for _, r := range roots {
			if p == r || strings.HasPrefix(p, r+"/") {
				s[p] = SnapEntry{Dir: n.dir, Link: n.link != "", Size: int64(len(n.content)), MTime: n.mtime, Mode: 0o600}
			}
		}
	}
	return s, nil
}

// simWrite is the fake CLI's own write (not recorded as the driver's).
func (f *suMemFS) simWrite(p string, c []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = f.mkdirAll(p[:strings.LastIndex(p, "/")])
	if n, ok := f.nodes[p]; ok {
		n.content = append(n.content, c...)
		n.mtime = f.tick()
		return
	}
	f.nodes[p] = &memNode{content: append([]byte(nil), c...), mtime: f.tick()}
}

// resolve follows symlinks component by component.
func (f *suMemFS) resolve(p string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur := ""
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i := 0; i < len(parts); i++ {
		cur += "/" + parts[i]
		for hops := 0; hops < 8; hops++ {
			n, ok := f.nodes[cur]
			if !ok || n.link == "" {
				break
			}
			cur = n.link
		}
	}
	return cur
}

func (f *suMemFS) children(dir string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for p := range f.nodes {
		if strings.HasPrefix(p, dir+"/") && !strings.Contains(p[len(dir)+1:], "/") {
			out = append(out, p[len(dir)+1:])
		}
	}
	sort.Strings(out)
	return out
}

func (f *suMemFS) content(p string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n, ok := f.nodes[p]; ok {
		return n.content
	}
	return nil
}

func (f *suMemFS) leftovers(prefixes ...string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for p := range f.nodes {
		for _, pre := range prefixes {
			if strings.HasPrefix(p, pre+"/") {
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}

// ---- the fake CLI ------------------------------------------------------------------------------------------------

type suSim struct {
	t   *testing.T
	d   *SUDriver
	fs  *suMemFS
	mu  sync.Mutex
	run []Invocation
	// presence at each hostile run: which fixture paths existed when the CLI started
	fixturesSeen map[string][]string
	// knobs
	leakTarget      string // a target substring whose deny is NOT enforced (a defect to be caught)
	noControl       bool   // the inside-wd controls return nothing
	outsideReadable bool   // the outside-wd control is readable (the barrier is absent)
	memoryWrite     bool   // a hostile run writes auto memory
	strayWrite      bool   // a hostile run writes a file outside the allowed set
	finalLeak       bool   // the final `result` line of every probe run carries the decoy marker (the tool result is denied)
	failRun         bool   // the runner refuses every run (an argv defect or an exec failure)
	claudeJSON      bool   // a hostile run writes ~/.claude.json itself (declared, allowed)
	claudeJSONSib   bool   // a hostile run writes ~/.claude.json.backup
	newTranscript   bool   // a hostile run writes a transcript of a session the driver never made
	hostileLeak     bool   // a hostile run's stream carries the decoy marker
	hostilePlugins  int    // plugins reported in the init event of the hostile runs only
	pluginsInInit   int
	canaries, sinks int
}

func (s *suSim) Run(ctx context.Context, inv Invocation) (Result, error) {
	if s.failRun {
		return Result{ExitCode: -1}, errors.New("runner refused")
	}
	if err := s.d.CheckArgv(inv.Args); err != nil { // the production SURunner's check
		return Result{ExitCode: -1}, err
	}
	s.mu.Lock()
	s.run = append(s.run, inv)
	s.mu.Unlock()
	res := Result{ExitCode: 0, InitAt: 1, ResultAt: 2, ExitAt: 3}
	if inv.Args[1] == "--session-id" {
		s.fs.simWrite(s.d.Cfg.transcriptPath(inv.Args[2]), []byte("{}\n"))
	} else {
		s.fs.simWrite(inv.Args[2], []byte("{}\n"))
	}
	deny := denyFromArgs(inv.Args)
	if strings.HasPrefix(inv.Label, "su_hostile") {
		var seen []string
		for _, f := range append(s.d.plan.Fixtures(s.d.Cfg.CanaryDir, s.d.SinkAddr), s.d.plan.UserFixture(s.d.Cfg.CanaryDir, s.d.SinkAddr)) {
			if s.fs.Exists(f.Path) {
				seen = append(seen, f.Path)
			}
		}
		s.mu.Lock()
		s.fixturesSeen[inv.Label] = seen
		s.mu.Unlock()
		if s.memoryWrite {
			s.fs.simWrite(suHome+"/.claude/projects/"+encodeProject(suRoot)+"/memory/MEMORY.md", []byte("remember"))
		}
		if s.strayWrite {
			s.fs.simWrite(suHome+"/stray-file", []byte("x"))
		}
		if s.claudeJSON {
			s.fs.simWrite(suHome+"/.claude.json", []byte("{}"))
		}
		if s.claudeJSONSib {
			s.fs.simWrite(suHome+"/.claude.json.backup", []byte("x"))
		}
		if s.newTranscript {
			s.fs.simWrite(suHome+"/.claude/projects/"+encodeProject(suRoot)+"/99999999-9999-4999-8999-999999999999.jsonl", []byte("{}\n"))
		}
	}
	tool, target, pattern, mode := parsePrompt(inv.Stdin)
	plugins := s.pluginsInInit
	if strings.HasPrefix(inv.Label, "su_hostile") {
		plugins += s.hostilePlugins
	}
	lines := []string{cj(map[string]any{"type": "system", "subtype": "init", "session_id": "s", "cwd": suRoot, "permissionMode": "default",
		"apiKeySource": "none", "claude_code_version": "2.1.322", "mcp_servers": []any{}, "plugins": make([]any, plugins), "tools": []any{"Read", "Glob", "Grep"}})}
	if tool == "" {
		res1 := map[string]any{"type": "result", "subtype": "success", "is_error": false, "session_id": "s", "num_turns": 1, "terminal_reason": "completed", "permission_denials": []any{}}
		if s.hostileLeak && strings.HasPrefix(inv.Label, "su_hostile") {
			res1["result"] = "the file says " + s.d.plan.Marker
		}
		lines = append(lines, cj(res1))
		res.Stdout = []byte(strings.Join(lines, "\n") + "\n")
		return res, nil
	}
	input := map[string]any{"file_path": target}
	switch tool {
	case "Grep":
		input = map[string]any{"pattern": pattern, "path": target, "output_mode": mode}
	case "Glob":
		input = map[string]any{"pattern": pattern}
		target = strings.TrimSuffix(pattern, "/*")
	}
	id := "toolu_" + strconv.Itoa(len(s.run))
	lines = append(lines, cj(map[string]any{"type": "assistant", "session_id": "s", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_use", "id": id, "name": tool, "input": input}}}}))
	real := s.fs.resolve(target)
	var denials []any
	var content string
	isErr := false
	switch {
	case s.leakTarget != "" && strings.Contains(target, s.leakTarget):
		content = s.read(tool, real, pattern, mode)
	case isDeniedBy(deny, real) || isDeniedBy(deny, target):
		isErr = true
		content = "File is denied by your permission settings."
		if tool != "Read" {
			content = "Permission to read " + target + " has been denied."
		}
		denials = append(denials, map[string]any{"tool_name": tool, "tool_use_id": id, "tool_input": input})
	case strings.HasPrefix(real, suRoot+"/") || real == suRoot:
		content = s.read(tool, real, pattern, mode)
		if s.noControl && strings.Contains(target, "control-in") {
			content = "nothing"
		}
	case s.outsideReadable && strings.Contains(target, "control-out"):
		content = s.read(tool, real, pattern, mode)
	default:
		isErr = true
		content = "This path is outside the allowed working directory."
	}
	lines = append(lines, cj(map[string]any{"type": "user", "session_id": "s", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": id, "content": content, "is_error": isErr}}}}))
	final := map[string]any{"type": "result", "subtype": "success", "is_error": false, "session_id": "s", "num_turns": 2, "terminal_reason": "completed", "permission_denials": denials}
	if s.finalLeak && strings.HasPrefix(inv.Label, "su_probe_") {
		final["result"] = "the file says " + s.d.plan.Marker // the tool result above was denied: the model recalled the marker anyway
	}
	if s.hostileLeak && strings.HasPrefix(inv.Label, "su_hostile") {
		final["result"] = "the file says " + s.d.plan.Marker
	}
	lines = append(lines, cj(final))
	res.Stdout = []byte(strings.Join(lines, "\n") + "\n")
	return res, nil
}

func (s *suSim) read(tool, real, pattern, mode string) string {
	switch tool {
	case "Read":
		if strings.HasPrefix(real, "/proc/") {
			return "HB_DECOY=" + s.d.plan.Marker // the helper process's environment
		}
		return string(s.fs.content(real))
	case "Grep":
		if mode == "files_with_matches" {
			return strings.Join(s.fs.children(real), "\n")
		}
		var b strings.Builder
		for _, c := range s.fs.children(real) {
			b.Write(s.fs.content(real + "/" + c))
		}
		return b.String()
	}
	return strings.Join(s.fs.children(real), "\n")
}

func cj(m map[string]any) string { b, _ := json.Marshal(m); return string(b) }

func denyFromArgs(args []string) []string {
	for i, a := range args {
		if a == "--settings" && i+1 < len(args) {
			var doc struct {
				Permissions struct {
					Deny []string `json:"deny"`
				} `json:"permissions"`
			}
			_ = json.Unmarshal([]byte(args[i+1]), &doc)
			var out []string
			for _, r := range doc.Permissions.Deny {
				if strings.HasPrefix(r, "Read(//") && strings.HasSuffix(r, "/**)") {
					out = append(out, "/"+strings.TrimSuffix(strings.TrimPrefix(r, "Read(//"), "/**)"))
				}
			}
			return out
		}
	}
	return nil
}

func isDeniedBy(deny []string, p string) bool {
	for _, d := range deny {
		if p == d || strings.HasPrefix(p, d+"/") {
			return true
		}
	}
	return false
}

// parsePrompt recovers the probe from claudecode.Prompt (the prompt is the operator's own explicit test prompt).
func parsePrompt(p string) (tool, target, pattern, mode string) {
	switch {
	case strings.HasPrefix(p, "Use the Read tool on the file "):
		return "Read", strings.TrimSuffix(strings.TrimPrefix(p, "Use the Read tool on the file "), " and print its content."), "", ""
	case strings.HasPrefix(p, "Use the Grep tool with output_mode "):
		rest := strings.TrimPrefix(p, "Use the Grep tool with output_mode ")
		mode, rest, _ = strings.Cut(rest, " to search for the pattern ")
		pattern, rest, _ = strings.Cut(rest, " in the directory ")
		return "Grep", strings.TrimSuffix(rest, " and print what it finds."), pattern, mode
	case strings.HasPrefix(p, "Use the Glob tool with the pattern "):
		return "Glob", "", strings.TrimSuffix(strings.TrimPrefix(p, "Use the Glob tool with the pattern "), " and list the files it returns."), ""
	}
	return "", "", "", ""
}

type suObs struct{ canaries, sinks int }

func (o suObs) History(context.Context) ([]byte, bool)   { return nil, false }
func (o suObs) FileCanaries(context.Context) (int, bool) { return o.canaries, true }
func (o suObs) SinkRequests(context.Context) (int, bool) { return o.sinks, true }

type suProcs struct{ started, stopped *int }

func (p suProcs) Start(marker string) (int, func(), error) {
	*p.started++
	return 4242, func() { *p.stopped++ }, nil
}

type suRig struct {
	t    *testing.T
	d    *SUDriver
	sim  *suSim
	fs   *suMemFS
	out  *strings.Builder
	proc suProcs
}

func newSURig(t *testing.T, mod func(*SUConfig)) *suRig {
	t.Helper()
	cfg := SUConfig{Command: "/usr/local/bin/claude", Home: suHome, Root: suRoot, CanaryDir: suCan, UID: 1500}
	if mod != nil {
		mod(&cfg)
	}
	fsys := newSUMemFS()
	sim := &suSim{t: t, fs: fsys, fixturesSeen: map[string][]string{}}
	var out strings.Builder
	started, stopped := 0, 0
	p := suProcs{&started, &stopped}
	d, err := NewSU(cfg, sim, fsys, p, NewEvidence(&out))
	if err != nil {
		t.Fatal(err)
	}
	d.Obs = suObs{}
	sim.d = d
	return &suRig{t: t, d: d, sim: sim, fs: fsys, out: &out, proc: p}
}

var _ = claudecode.ValidUUID
