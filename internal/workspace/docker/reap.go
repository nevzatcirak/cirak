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

// topPsArgs is the one query value the engine will send to a `top`: pid, parent pid and the start time (last, because it has spaces and the daemon joins the rest of a line into
// the last column). The pid and the start together name a process for as long as the container lives.
const topPsArgs = "-eo pid,ppid,lstart"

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
	start     string
}

type procKey struct {
	pid   int
	start string
}

var errTop = errors.New("docker: the process list is not understood")

// parseTop reads exactly the three columns that were asked for, by their titles, and nothing else: a list with other titles, a short row, a pid that is not a positive number
// or a start that is empty or long is refused (the witness then says "not proven").
func parseTop(a topAnswer) ([]procRow, error) {
	if len(a.Titles) != 3 || a.Titles[0] != "PID" || a.Titles[1] != "PPID" || a.Titles[2] != "STARTED" || len(a.Processes) > maxTopRows {
		return nil, errTop
	}
	out := make([]procRow, 0, len(a.Processes))
	seen := map[int]bool{}
	for _, r := range a.Processes {
		if len(r) != 3 {
			return nil, errTop
		}
		pid, e1 := strconv.Atoi(r[0])
		ppid, e2 := strconv.Atoi(r[1])
		st := strings.TrimSpace(r[2])
		if e1 != nil || e2 != nil || pid <= 0 || ppid < 0 || st == "" || len(st) > 64 || seen[pid] {
			return nil, errTop
		}
		seen[pid] = true
		out = append(out, procRow{pid: pid, ppid: ppid, start: st})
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
//   - the tree of an exec that the Bridge itself started and that still runs (its pid from the exec's own inspect, its descendants by parent pid in the same list): another run, a
//     relay, code-server, the agent;
//   - a process that was already there when this run started (the baseline: same pid and same start).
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
		done, stable, err := p.reapOnce(ctx, id, base)
		if err != nil {
			return false, err
		}
		if done && stable {
			return true, nil
		}
	}
	return false, nil
}

// reapOnce is one look: done is true when nothing of the run is left in it, stable when the own execs it relied on were the same before and after the list was read.
func (p *Provider) reapOnce(ctx context.Context, id workspace.ID, base reapBaseline) (done, stable bool, err error) {
	name := ContainerName(id)
	c, err := p.eng.InspectContainer(ctx, name)
	if err != nil {
		return false, false, fail(err)
	}
	if stateOf(c.State.Status) != workspace.StatusRunning {
		return true, true, nil // a container that is not running has no process
	}
	if c.State.Pid <= 0 || c.ExecIDs == nil {
		return false, false, errors.New("docker: the daemon cannot say which process is the container's first, or which execs it holds")
	}
	live, err := p.ownLiveExecs(ctx, c)
	if err != nil {
		return false, false, err
	}
	rows, err := p.eng.ContainerTop(ctx, name)
	if err != nil {
		return false, false, fail(err)
	}
	byPid := make(map[int]procRow, len(rows))
	kids := map[int][]int{}
	for _, r := range rows {
		byPid[r.pid] = r
		kids[r.ppid] = append(kids[r.ppid], r.pid)
	}
	if _, ok := byPid[c.State.Pid]; !ok {
		return false, false, errors.New("docker: the container's first process is not in its own process list")
	}
	allowed := map[int]bool{c.State.Pid: true}
	for _, pid := range live {
		if _, ok := byPid[pid]; !ok {
			return false, false, nil // an own exec that is not in the list (yet or any more): look again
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
	left := false
	for _, r := range rows {
		if allowed[r.pid] {
			continue
		}
		if _, there := base[procKey{r.pid, r.start}]; there {
			continue
		}
		left = true
		break
	}
	after, err := p.ownLiveExecs(ctx, c)
	if err != nil {
		return false, false, err
	}
	return !left, samePids(live, after), nil
}

// ownLiveExecs is the pids of the execs of this container that the Bridge itself started and that still run. An own exec that the daemon cannot show is an error.
func (p *Provider) ownLiveExecs(ctx context.Context, c containerInfo) ([]int, error) {
	var ids []string
	if err := json.Unmarshal(c.ExecIDs, &ids); err != nil {
		return nil, errors.New("docker: the daemon's list of execs is not understood")
	}
	own := p.ownSnapshot()
	var pids []int
	for _, x := range ids {
		if _, mine := own[x]; !mine || !reExecID.MatchString(x) {
			continue
		}
		i, err := p.eng.InspectExec(ctx, x)
		if err != nil {
			return nil, fail(err)
		}
		if i.Running {
			if i.Pid <= 0 {
				return nil, errors.New("docker: a running exec of the Bridge has no pid")
			}
			pids = append(pids, i.Pid)
		}
	}
	return pids, nil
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
