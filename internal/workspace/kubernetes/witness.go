package kubernetes

import (
	"bytes"
	"context"
	"errors"
	"io"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// maxWitnessAnswer bounds the witness's list as the Bridge reads it.
const maxWitnessAnswer = 1 << 20

var errNotProven = errors.New("kubernetes: the witness does not prove that the run ended")

// podWitness is the ReapWitness of a pod with a witness container (K8S-6b, D201 DQ-2640-1 (a)). It asks the witness, never the workspace container, for the pod's processes. After a
// run's wrapper has ended, whatever the run left behind belongs to the pod's init (pid 1, the sandbox's pause process, which shares the namespace): so the run is proven ended only when
// no process of the workspace's uid, zombie or not, is left to the init. The list must show the namespace is shared: an init, and a process of the workspace's uid whose parent is
// outside the namespace (0: the workspace container's main process, or a live exec); a witness that sees only itself proves nothing. The init's own uid is not asked: the kubelet gives
// the sandbox the pod's runAsUser, which is the workspace's. A process of a run that is still live hangs below its own wrapper (parent 0, an exec), not below the init.
func (p *Provider) podWitness(ctx context.Context, id workspace.ID) (bool, error) {
	var out bytes.Buffer
	code, err := p.c.exec(ctx, podName(id), "witness", p.cfg.WitnessLister, nil, &limited{w: &out, n: maxWitnessAnswer}, io.Discard)
	if err != nil || code != 0 {
		return false, errNotProven
	}
	rows, ok := wsrun.ParseProcRows(out.String())
	if !ok {
		return false, errNotProven
	}
	init, shared := false, false
	for _, r := range rows {
		init = init || r.PID == 1 && r.PPID == 0
		shared = shared || r.PID != 1 && r.PPID == 0 && r.UID == WorkspaceUID
		if r.PPID == 1 && r.UID == WorkspaceUID {
			return false, errNotProven
		}
	}
	if !init || !shared {
		return false, errNotProven
	}
	return true, nil
}

// limited takes at most n bytes and fails after them: an answer cut short is not read as a whole one.
type limited struct {
	w io.Writer
	n int
}

func (l *limited) Write(p []byte) (int, error) {
	if len(p) > l.n {
		return 0, errNotProven
	}
	l.n -= len(p)
	return l.w.Write(p)
}
