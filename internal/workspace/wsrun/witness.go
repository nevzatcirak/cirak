package wsrun

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
)

// K8S-6b (D201, DQ-2640-1 (a)): `cirak-ws-run processes` is the lister of the witness container. The witness runs beside a Kubernetes workspace under another uid, read-only, in the pod's
// shared process namespace; the Bridge asks it by pods/exec, never the workspace container, so a run cannot write its own proof. It prints every process it sees, one line each:
// `pid ppid uid state threads start` (start: clock ticks since boot, field 22 of stat), sorted by pid. Any entry it cannot read whole fails the list: a part is never an answer.

// WitnessCommand is the lister's command.
const WitnessCommand = "processes"

// maxWitnessRows bounds the list (a fork bomb is "not proven", never a slow answer).
const maxWitnessRows = 4096

var errWitness = errors.New("wsrun: the process list cannot be read")

// ProcRow is one process as the witness lists it.
type ProcRow struct {
	PID, PPID, UID int
	State          string
	Threads        int
	Start          int64
}

func witness(argv []string, o Options) int {
	if len(argv) != 1 {
		return refuse(o)
	}
	root := o.ProcRoot
	if root == "" {
		root = "/proc"
	}
	rows, err := readProcs(root)
	if err != nil {
		if o.Stderr != nil {
			_, _ = io.WriteString(o.Stderr, "cirak-ws-run: the process list cannot be read\n")
		}
		return 1
	}
	w := bufio.NewWriter(o.Stdout)
	for _, r := range rows {
		fmt.Fprintf(w, "%d %d %d %s %d %d\n", r.PID, r.PPID, r.UID, r.State, r.Threads, r.Start)
	}
	if w.Flush() != nil {
		return 1
	}
	return 0
}

func readProcs(root string) ([]ProcRow, error) {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil, errWitness
	}
	var rows []ProcRow
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		st, err1 := os.ReadFile(root + "/" + e.Name() + "/stat")
		su, err2 := os.ReadFile(root + "/" + e.Name() + "/status")
		if errors.Is(err1, os.ErrNotExist) || errors.Is(err2, os.ErrNotExist) {
			continue // it ended between the listing and the read
		}
		if err1 != nil || err2 != nil {
			return nil, errWitness
		}
		r, ok := parseProc(pid, string(st), string(su))
		if !ok {
			return nil, errWitness
		}
		if rows = append(rows, r); len(rows) > maxWitnessRows {
			return nil, errWitness
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].PID < rows[j].PID })
	return rows, nil
}

// parseProc reads stat after the last ')' (the comm may hold spaces and parentheses) and the real uid of status.
func parseProc(pid int, st, su string) (ProcRow, bool) {
	i := strings.LastIndexByte(st, ')')
	if i < 0 || !strings.HasPrefix(st, strconv.Itoa(pid)+" (") {
		return ProcRow{}, false
	}
	f := strings.Fields(st[i+1:])
	if len(f) < 20 { // f[0] is field 3 (state), f[1] field 4 (ppid), f[17] field 20 (threads), f[19] field 22 (start)
		return ProcRow{}, false
	}
	ppid, e1 := strconv.Atoi(f[1])
	threads, e2 := strconv.Atoi(f[17])
	start, e3 := strconv.ParseInt(f[19], 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || len(f[0]) != 1 || ppid < 0 || threads < 1 || start < 0 {
		return ProcRow{}, false
	}
	uid := -1
	for _, l := range strings.Split(su, "\n") {
		if rest, ok := strings.CutPrefix(l, "Uid:"); ok {
			u := strings.Fields(rest)
			if len(u) == 4 {
				if n, err := strconv.Atoi(u[0]); err == nil && n >= 0 {
					uid = n
				}
			}
		}
	}
	if uid < 0 {
		return ProcRow{}, false
	}
	return ProcRow{PID: pid, PPID: ppid, UID: uid, State: f[0], Threads: threads, Start: start}, true
}

// ParseProcRows reads the witness's answer back (the Bridge's side): exactly the lines the lister writes, each field a number but the state, sorted and distinct pids; anything else is
// not a list.
func ParseProcRows(s string) ([]ProcRow, bool) {
	if s == "" {
		return nil, true
	}
	if !strings.HasSuffix(s, "\n") {
		return nil, false
	}
	var rows []ProcRow
	for _, l := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		f := strings.Split(l, " ")
		if len(f) != 6 || len(rows) >= maxWitnessRows {
			return nil, false
		}
		var n [5]int64
		for k, idx := range []int{0, 1, 2, 4, 5} {
			v, err := strconv.ParseInt(f[idx], 10, 64)
			if err != nil || v < 0 || strconv.FormatInt(v, 10) != f[idx] {
				return nil, false
			}
			n[k] = v
		}
		if len(f[3]) != 1 || f[3][0] < 'A' || f[3][0] > 'Z' || n[0] == 0 || n[3] == 0 || len(rows) > 0 && rows[len(rows)-1].PID >= int(n[0]) {
			return nil, false
		}
		rows = append(rows, ProcRow{PID: int(n[0]), PPID: int(n[1]), UID: int(n[2]), State: f[3], Threads: int(n[3]), Start: n[4]})
	}
	return rows, true
}
