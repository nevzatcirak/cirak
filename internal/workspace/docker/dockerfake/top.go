package dockerfake

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The fake daemon's `docker top` (ADR-038 A7). The wrapper of an exec runs in this test process, so the exec itself has a synthetic pid (ExecPidBase + n) and the container's first
// process has InitPid; the processes the wrapper starts are REAL: each one carries CIRAK_FAKE_EXEC=<exec id> in its environment (the exec's env, inherited by everything it forks, a
// `setsid` child included), and top finds them in /proc by that marker, with their real pids and start times. The parent a real process shows is the way a container shows it: the
// exec's own pid while the exec runs, the container's first process once it ended (what is reparented to it), and the real parent when that is another process of the same exec.

const (
	// ExecMarker is the environment variable that ties a real process to the exec that started it.
	ExecMarker = "CIRAK_FAKE_EXEC"
	// InitPid is the container's first process (State.Pid of its inspect while it runs).
	InitPid = 900001
	// ExecPidBase is where the synthetic exec pids start.
	ExecPidBase = 900100
)

func (d *Daemon) stateOf(c *Container) map[string]any {
	st := map[string]any{"Status": c.State, "OOMKilled": c.OOMKilled}
	if c.StartedAt != "" {
		st["StartedAt"] = c.StartedAt
	}
	if c.State == "running" || c.State == "paused" {
		st["Pid"] = InitPid
	}
	if c.State == "paused" {
		st["Paused"] = true
	}
	if c.State == "exited" {
		st["ExitCode"] = c.ExitCode
	}
	return st
}

// endsAtOnce says whether a container that was just started ends right away, and with which code (d.Mu held). A container has a long-lived main process when its create body
// names a command (the wrapper's `idle`, OpenCode's server) or when it is the egress proxy, whose image has its own. A body with no command runs the image's own, which for a
// workspace image is a shell that ends at once without a terminal (the live finding of IDLE-MAIN, rc.20). With OldWrapper the wrapper does not know `idle` and refuses it (125).
func (d *Daemon) endsAtOnce(c *Container) (int, bool) {
	if c.Labels["cirak.role"] == "egress-proxy" {
		return 0, false
	}
	cmd := Strs(c.Body["Cmd"])
	if len(cmd) == 0 {
		return 0, !d.ImageStays
	}
	if d.OldWrapper && len(cmd) == 2 && cmd[0] == d.P.WrapperPath && cmd[1] == "idle" {
		return 125, true
	}
	if len(cmd) == 3 && cmd[0] == d.P.WrapperPath && cmd[1] == "export" { // WS-DELETE-2: the export helper runs its one command and ends
		if d.OldWrapper {
			return 125, true
		}
		if d.Export == nil {
			return 0, true
		}
		var mounts []map[string]any
		hc, _ := c.Body["HostConfig"].(map[string]any)
		ms, _ := hc["Mounts"].([]any)
		for _, m := range ms {
			if mm, ok := m.(map[string]any); ok {
				mounts = append(mounts, mm)
			}
		}
		if code := d.Export(cmd[2], mounts); code >= 0 {
			return code, true
		}
		return 0, false
	}
	if len(cmd) == 4 && cmd[0] == d.P.WrapperPath && cmd[1] == "export" { // AGENT-ARCHIVE: the export of one agent
		if d.OldWrapper {
			return 125, true
		}
		if d.ExportAgent == nil {
			return 0, true
		}
		var mounts []map[string]any
		hc, _ := c.Body["HostConfig"].(map[string]any)
		ms, _ := hc["Mounts"].([]any)
		for _, m := range ms {
			if mm, ok := m.(map[string]any); ok {
				mounts = append(mounts, mm)
			}
		}
		if code := d.ExportAgent(cmd[2:], mounts); code >= 0 {
			return code, true
		}
		return 0, false
	}
	if len(cmd) == 6 && cmd[0] == d.P.WrapperPath && cmd[1] == "catchup" { // BRANCH-CATCH-UP: the helper runs its one command and ends
		if d.OldWrapper {
			return 125, true
		}
		if d.CatchUp == nil {
			return 0, true
		}
		var mounts []map[string]any
		hc, _ := c.Body["HostConfig"].(map[string]any)
		ms, _ := hc["Mounts"].([]any)
		for _, m := range ms {
			if mm, ok := m.(map[string]any); ok {
				mounts = append(mounts, mm)
			}
		}
		if code := d.CatchUp(cmd[2:], mounts); code >= 0 {
			return code, true
		}
		return 0, false
	}
	if len(cmd) == 5 && cmd[0] == d.P.WrapperPath && cmd[1] == "bundle" { // PUB-1: the bundle helper runs its one command and ends
		if d.OldWrapper {
			return 125, true
		}
		if d.Bundle == nil {
			return 0, true
		}
		var mounts []map[string]any
		hc, _ := c.Body["HostConfig"].(map[string]any)
		ms, _ := hc["Mounts"].([]any)
		for _, m := range ms {
			if mm, ok := m.(map[string]any); ok {
				mounts = append(mounts, mm)
			}
		}
		if code := d.Bundle(cmd[2:], mounts); code >= 0 {
			return code, true
		}
		return 0, false
	}
	if (len(cmd) == 3 || len(cmd) == 4 && cmd[2] == "agent") && cmd[0] == d.P.WrapperPath && cmd[1] == "clean" { // WS-CLEAN: the cleaner runs its one command and ends; `clean agent <name>` (FIX-2530) has the agent as a fourth word
		if d.OldWrapper {
			return 125, true
		}
		if d.Clean == nil {
			return 0, true
		}
		var mounts []map[string]any
		hc, _ := c.Body["HostConfig"].(map[string]any)
		ms, _ := hc["Mounts"].([]any)
		for _, m := range ms {
			if mm, ok := m.(map[string]any); ok {
				mounts = append(mounts, mm)
			}
		}
		if code := d.Clean(cmd[2], mounts); code >= 0 {
			return code, true
		}
		return 0, false // a negative answer: the cleaner does not end (the bound's test)
	}
	return 0, false
}

func (d *Daemon) serveTop(w http.ResponseWriter, r *http.Request, name string) bool {
	if r.URL.Query().Get("ps_args") != "-eo pid,ppid,stat,nlwp,lstart" || len(r.URL.Query()) != 1 {
		writeJSON(w, 400, map[string]string{"message": "ps_args"})
		return true
	}
	d.Mu.Lock()
	c := d.Containers[name]
	if c == nil {
		d.Mu.Unlock()
		writeJSON(w, 404, map[string]string{"message": "no such container"})
		return true
	}
	if c.State != "running" {
		d.Mu.Unlock()
		writeJSON(w, 409, map[string]string{"message": "container is not running"})
		return true
	}
	running := map[string]int{} // exec id -> synthetic pid, of the execs of this container that run
	known := map[string]bool{}
	for id, e := range d.Execs {
		if e != nil && e.Container == name {
			known[id] = true
			if e.Running {
				running[id] = e.Pid
			}
		}
	}
	fail := d.TopFail
	noInit := d.TopNoInit
	extra := append([]TopRow(nil), d.TopExtra...)
	drop := d.TopDropRunning > 0
	if drop {
		d.TopDropRunning--
	}
	d.Mu.Unlock()
	if fail {
		writeJSON(w, 500, map[string]string{"message": "DAEMONSECRET"})
		return true
	}
	rows := [][]string{{strconv.Itoa(InitPid), "0", "Ss", "1", "T0"}}
	if noInit {
		rows = nil
	}
	for _, pid := range running {
		if drop {
			break
		}
		rows = append(rows, []string{strconv.Itoa(pid), "0", "Ssl", "1", "T" + strconv.Itoa(pid)})
	}
	for _, pr := range realProcs() {
		if !known[pr.exec] {
			continue
		}
		ppid := InitPid
		switch {
		case pr.parentSameExec:
			ppid = pr.ppid
		default:
			if sp, ok := running[pr.exec]; ok {
				ppid = sp
			}
		}
		rows = append(rows, []string{strconv.Itoa(pr.pid), strconv.Itoa(ppid), pr.state, strconv.Itoa(pr.nlwp), pr.start})
	}
	for _, x := range extra {
		rows = append(rows, []string{strconv.Itoa(x.Pid), strconv.Itoa(x.PPid), x.Stat, strconv.Itoa(max(x.NLwp, 1)), x.Start})
	}
	writeJSON(w, 200, map[string]any{"Titles": []string{"PID", "PPID", "STAT", "NLWP", "STARTED"}, "Processes": rows})
	d.Mu.Lock()
	h := d.AfterTop
	d.Mu.Unlock()
	if h != nil {
		h()
	}
	return true
}

type realProc struct {
	pid, ppid      int
	state          string
	nlwp           int
	start, exec    string
	parentSameExec bool
}

// realProcs lists the processes of this user that carry the marker, with the marker's exec id.
func realProcs() []realProc {
	ents, err := filepath.Glob("/proc/[0-9]*")
	if err != nil {
		return nil
	}
	mine := map[int]*realProc{}
	for _, e := range ents {
		pid, err := strconv.Atoi(filepath.Base(e))
		if err != nil {
			continue
		}
		env, err := os.ReadFile(e + "/environ")
		if err != nil {
			continue
		}
		id := ""
		for _, kv := range strings.Split(string(env), "\x00") {
			if v, ok := strings.CutPrefix(kv, ExecMarker+"="); ok {
				id = v
			}
		}
		if id == "" {
			continue
		}
		st, err := os.ReadFile(e + "/stat")
		if err != nil {
			continue
		}
		// pid (comm) state ppid ... starttime is field 22; comm may hold spaces and parentheses, so cut after the last ')'
		i := strings.LastIndexByte(string(st), ')')
		if i < 0 {
			continue
		}
		f := strings.Fields(string(st)[i+1:])
		if len(f) < 20 || f[0] == "Z" && false {
			continue
		}
		ppid, _ := strconv.Atoi(f[1])
		nl, _ := strconv.Atoi(f[17]) // field 20 of stat is the number of threads
		mine[pid] = &realProc{pid: pid, ppid: ppid, state: f[0], nlwp: nl, start: "t" + f[19], exec: id}
	}
	var out []realProc
	for _, p := range mine {
		if q, ok := mine[p.ppid]; ok && q.exec == p.exec {
			p.parentSameExec = true
		}
		out = append(out, *p)
	}
	return out
}

// TopRow is a row a test puts into every process list of the fake (Daemon.TopExtra): a zombie, a process that was there before a run, a flood of rows.
type TopRow struct {
	Pid, PPid   int
	NLwp        int // threads; 0 means 1
	Stat, Start string
}
