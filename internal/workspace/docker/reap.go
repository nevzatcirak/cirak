package docker

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 A7 (task #1757): the proof that a Claude run in a container has ended, taken from OUTSIDE the container. The wrapper's own marker is advisory (a same-uid child can write
// it, review #1171 F1); the independent witness is the daemon's process list of the container, `GET /containers/cirak-ws-{id}/top` with one fixed `ps_args`. Nothing inside the
// container is asked. The rule and what it refuses are in docs/adr/ADR-038-A7-reap-witness-from-outside.md; the short form is on reapedFromOutside.

// topPsArgs is the one query value the engine will send to a `top`: pid, parent pid, the state and the start time (last, because it has spaces and the daemon joins the rest of a line into
// the last column). The pid and the start together name a process for as long as the container lives.
const topPsArgs = "-eo pid,ppid,stat,nlwp,lstart"

// maxTopRows bounds the list that is read (a fork bomb or a pile of zombies is "not proven", never a slow answer).
const maxTopRows = 4096

// reapAttempts and reapGap bound how often the witness asks again when something of the run may still be on its way out, or a run starts at that moment: a race fails to "not
// proven" and is asked again, a bounded number of times, never an unbounded wait.
const reapAttempts = 4

var reapGap = 250 * time.Millisecond

// topQueryOK is true only for exactly `ps_args=<topPsArgs>`: one key, one value.
func topQueryOK(q url.Values) bool {
	v, ok := q["ps_args"]
	return len(q) == 1 && ok && len(v) == 1 && v[0] == topPsArgs
}

type topAnswer struct {
	Titles    []string   `json:"Titles"`
	Processes [][]string `json:"Processes"`
}

// ContainerTop reads the process list of a workspace's own harness container (the allowlist refuses every other name and every other query).
func (e *Engine) ContainerTop(ctx context.Context, container string) ([]procRow, error) {
	var a topAnswer
	if err := e.call(ctx, "GET", "/containers/"+container+"/top", url.Values{"ps_args": {topPsArgs}}, nil, &a); err != nil {
		return nil, err
	}
	return parseTop(a)
}

// procRow is one process of the list. start is opaque text (the daemon's `lstart`): it is only ever compared for equality, to tell a process from a later one that got its pid.
type procRow struct {
	pid, ppid int
	stat      string // the process state letters of `ps` (R, S, D, T, Z with flags)
	nlwp      int    // the number of threads of the process (a thread group is one row)
	start     string
}

// zombie is a LONE zombie: a process that has ended, that nobody has reaped yet, and that has no other thread. It runs no code, it only holds its pid (ADR-038 A7 section 4). A thread
// group whose leader ended while another thread still runs also shows as Z (`Zl`), but with more than one thread: that is a process that runs code and is a leftover (review #1789 P1).
func (r procRow) zombie() bool { return strings.HasPrefix(r.stat, "Z") && r.nlwp == 1 }

type procKey struct {
	pid   int
	start string
}

var errTop = errors.New("docker: the process list is not understood")

// parseTop reads exactly the four columns that were asked for, by their titles, and nothing else: a list with other titles, a short row, a pid that is not a positive number
// or a start that is empty or long is refused (the witness then says "not proven").
func parseTop(a topAnswer) ([]procRow, error) {
	if len(a.Titles) != 5 || a.Titles[0] != "PID" || a.Titles[1] != "PPID" || a.Titles[2] != "STAT" || a.Titles[3] != "NLWP" || a.Titles[4] != "STARTED" || len(a.Processes) > maxTopRows {
		return nil, errTop
	}
	out := make([]procRow, 0, len(a.Processes))
	seen := map[int]bool{}
	for _, r := range a.Processes {
		if len(r) != 5 {
			return nil, errTop
		}
		pid, e1 := strconv.Atoi(r[0])
		ppid, e2 := strconv.Atoi(r[1])
		stat, st := strings.TrimSpace(r[2]), strings.TrimSpace(r[4])
		nlwp, e3 := strconv.Atoi(strings.TrimSpace(r[3]))
		if e1 != nil || e2 != nil || e3 != nil || nlwp < 1 || nlwp > 1<<22 || pid <= 0 || ppid < 0 || stat == "" || len(stat) > 16 || strings.ContainsAny(stat, " \t") || st == "" || len(st) > 64 || seen[pid] {
			return nil, errTop
		}
		seen[pid] = true
		out = append(out, procRow{pid: pid, ppid: ppid, stat: stat, nlwp: nlwp, start: st})
	}
	return out, nil
}

// reapBaseline is the set of processes that were in the container when a run was started: they are not that run's.
type reapBaseline map[procKey]struct{}

// reapSnapshot is the baseline of a run about to start.
func (p *Provider) reapSnapshot(ctx context.Context, id workspace.ID) (reapBaseline, error) {
	rows, err := p.eng.ContainerTop(ctx, ContainerName(id))
	if err != nil {
		return nil, err
	}
	b := make(reapBaseline, len(rows))
	for _, r := range rows {
		b[procKey{r.pid, r.start}] = struct{}{}
	}
	return b, nil
}

// HasReapWitness reports whether the provider proves the end of a Claude run (a witness was configured, or the daemon's process list is used). The running Bridge pins that it is true.
func (p *Provider) HasReapWitness() bool {
	return p.cfg.ClaudeReapWitness != nil || p.cfg.ReapFromOutside
}

// reapedFromOutside answers whether no process of a Claude run is left in the workspace's container, from the daemon's own list, and never from inside the container. The run's
// own exec has ended (the wrapper's exit was checked first). Every process of the list is accounted for or it is a leftover:
//
//   - the container's first process (`State.Pid` of the container's inspect);
//   - the tree of ANOTHER CLAUDE RUN that the Bridge itself started and that still runs (its pid from the exec's own inspect, its descendants by parent pid in the same list); of
//     every other exec the Bridge started (a relay, the agent, a probe, code-server, OpenCode) only its own root process, never what it started later (P2-1 of review #1768);
//   - a process that was already there when this run started (the baseline: same pid and same start);
//   - a zombie (state Z): it has ended and runs no code, it only holds its pid (ADR-038 A7 section 4).
//
// Anything else, above all what was reparented to the container's first process, is a leftover: not proven. A race (an own exec that is not yet or no longer in the list, an
// exec that ended while the list was read, a run that starts at that moment) is "not proven" for that attempt and is asked again, at most reapAttempts times. A container that is
// not running has no process at all. Any error, an unreadable answer and a list that does not fit are an error: not proven.
func (p *Provider) reapedFromOutside(ctx context.Context, id workspace.ID, base reapBaseline) (bool, error) {
	if base == nil {
		return false, errors.New("docker: no baseline of the container's processes was taken when the run started")
	}
	for attempt := 0; attempt < reapAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(reapGap):
			case <-ctx.Done():
				return false, ctx.Err()
			}
		}
		left, stable, err := p.reapOnce(ctx, id, base)
		if err != nil {
			return false, err
		}
		if left == 0 && stable {
			return true, nil
		}
	}
	return false, nil
}

// leftoverCount is how many processes of the container are not the run's, not an own exec's, not in the baseline and not a lone zombie: what a work run left behind (D122), counted by
// the same rule and the same list as reapedFromOutside, never by the container. It is asked again (at most reapAttempts looks) until a look is stable; a list that cannot be read or never
// settles is an error, never a number. A container that has no process has none.
func (p *Provider) leftoverCount(ctx context.Context, id workspace.ID, base reapBaseline) (int, error) {
	if base == nil {
		return 0, errors.New("docker: no baseline of the container's processes was taken when the run started")
	}
	for attempt := 0; attempt < reapAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(reapGap):
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		}
		left, stable, err := p.reapOnce(ctx, id, base)
		if err != nil {
			return 0, err
		}
		if stable && left >= 0 {
			return left, nil
		}
	}
	return 0, errors.New("docker: the container's process list did not settle")
}

// reapOnce is one look: left is how many processes of the list are the run's leftovers (0: nothing of the run is left in it; -1: the look could not say, an own exec was not in the
// list), stable when the own execs it relied on were the same before and after the list was read.
func (p *Provider) reapOnce(ctx context.Context, id workspace.ID, base reapBaseline) (left int, stable bool, err error) {
	name := ContainerName(id)
	c, err := p.eng.InspectContainer(ctx, name)
	if err != nil {
		return 0, false, fail(err)
	}
	switch stateOf(c.State.Status) {
	case workspace.StatusStopped:
		return 0, true, nil // a container that is created or exited has no process
	case workspace.StatusRunning:
	default:
		return 0, false, errors.New("docker: the container's state is not one that says it has no process") // dead, removing, or a state the Bridge does not know (B's P3-1)
	}
	if c.State.Pid <= 0 || c.ExecIDs == nil {
		return 0, false, errors.New("docker: the daemon cannot say which process is the container's first, or which execs it holds")
	}
	live, err := p.ownLiveExecs(ctx, c)
	if err != nil {
		return 0, false, err
	}
	rows, err := p.eng.ContainerTop(ctx, name)
	if err != nil {
		return 0, false, fail(err)
	}
	byPid := make(map[int]procRow, len(rows))
	kids := map[int][]int{}
	for _, r := range rows {
		byPid[r.pid] = r
		kids[r.ppid] = append(kids[r.ppid], r.pid)
	}
	if _, ok := byPid[c.State.Pid]; !ok {
		return 0, false, errors.New("docker: the container's first process is not in its own process list")
	}
	allowed := map[int]bool{c.State.Pid: true}
	for _, ex := range live {
		pid := ex.pid
		if _, ok := byPid[pid]; !ok {
			return -1, false, nil // an own exec that is not in the list (yet or any more): look again
		}
		allowed[pid] = true
		if !ex.run {
			continue // a service exec of the Bridge: its root only, never a process it started later
		}
		seen := map[int]bool{}
		stack := []int{pid}
		for len(stack) > 0 {
			x := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if seen[x] {
				continue
			}
			seen[x] = true
			allowed[x] = true
			stack = append(stack, kids[x]...)
		}
	}
	n := 0
	for _, r := range rows {
		if allowed[r.pid] || r.zombie() {
			continue
		}
		if _, there := base[procKey{r.pid, r.start}]; there {
			continue
		}
		n++
	}
	after, err := p.ownLiveExecs(ctx, c)
	if err != nil {
		return 0, false, err
	}
	return n, samePids(pidsOf(live), pidsOf(after)), nil
}

func pidsOf(l []liveExec) []int {
	out := make([]int, len(l))
	for i, x := range l {
		out[i] = x.pid
	}
	return out
}

// maxOwnInspects bounds the exec inspects of one look: a container that lists more execs of the Bridge than this is "not proven" (by design, never a slow answer that eats the shared
// call timeout; review #1768 P2-3). Only the execs the Bridge has running or just made are asked: an exec that ended is dropped from the set when it ends (a run at its release, a relay
// at its close), so the number is the live ones, a handful in practice.
const maxOwnInspects = 64

// liveExec is a running exec of the Bridge: its pid, and whether it is a Claude run (the only kind whose later-born processes are accepted as its own).
type liveExec struct {
	pid int
	run bool
}

// ownLiveExecs is the execs of this container that the Bridge itself started and that still run. An own exec that the daemon cannot show, a list that does not fit and more than
// maxOwnInspects of them are an error.
func (p *Provider) ownLiveExecs(ctx context.Context, c containerInfo) ([]liveExec, error) {
	var ids []string
	if err := json.Unmarshal(c.ExecIDs, &ids); err != nil {
		return nil, errors.New("docker: the daemon's list of execs is not understood")
	}
	own := p.ownLive() // the execs that run or were just made: not the ended relays that stay "ours" for the human count (attached.go)
	var mine []string
	for _, x := range ids {
		if _, ok := own[x]; ok && reExecID.MatchString(x) {
			if mine = append(mine, x); len(mine) > maxOwnInspects {
				return nil, errors.New("docker: too many execs of the Bridge to look at")
			}
		}
	}
	var out []liveExec
	for _, x := range mine {
		i, err := p.eng.InspectExec(ctx, x)
		if err != nil {
			return nil, fail(err)
		}
		if i.Running {
			if i.Pid <= 0 {
				return nil, errors.New("docker: a running exec of the Bridge has no pid")
			}
			out = append(out, liveExec{pid: i.Pid, run: own[x] == execRun})
		}
	}
	return out, nil
}

func samePids(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[int]int{}
	for _, x := range a {
		m[x]++
	}
	for _, x := range b {
		m[x]--
	}
	for _, n := range m {
		if n != 0 {
			return false
		}
	}
	return true
}
