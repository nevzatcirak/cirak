package kubernetes

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// K8S-7a (task #2684): a Kubernetes workspace keeps its CLI's directory and its work tree in the claim, not on the Bridge's host, so the harness's reading of a session's history
// (`<state>/<id>/claude`, empty here) has to go to the pod. The workspace container sees the whole claim a second time at HistoryDir, read-only (the kernel refuses a write there,
// whatever runs), and the Bridge reads only there, through pods/exec and the wrapper's two read commands: `tree` (a bounded snapshot of names and modes) and `read` (a bounded part of
// one regular file). Nothing here writes, and nothing reads past its bound. A stopped workspace has no pod: its history is not read here (a later slice).

// HistoryDir is the claim's read-only mount in the workspace container.
const HistoryDir = "/cirak/history"

// maxHistoryTree bounds the snapshot as the Bridge reads it; maxHistoryStat the answer for one path.
const (
	maxHistoryTree = 8 << 20
	maxHistoryStat = 4 << 10
)

// historyRoots are the claim's two trees, as the pod's prepare step makes them.
var historyRoots = []string{"claude", "work"}

var errHistory = errors.New("kubernetes: the history of the workspace cannot be read")

// HistoryTree is one snapshot of the claim's trees: Complete is false when the wrapper hit a bound.
type HistoryTree struct {
	Entries  []wsrun.TreeEntry
	Complete bool
}

// runningPod is the check of every exec: the workspace's claim is ours and its pod runs.
func (p *Provider) runningPod(ctx context.Context, id workspace.ID) error {
	if _, err := p.claim(ctx, id); err != nil {
		return err
	}
	o, found, err := p.pod(ctx, id, podName(id), ComponentWorkspace)
	if err != nil {
		return err
	}
	if !found || o.Metadata.DeletionTimestamp != nil || o.Status.Phase != "Running" {
		return &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonUnavailable}
	}
	return nil
}

func (p *Provider) historyExec(ctx context.Context, id workspace.ID, argv []string, out io.Writer) error {
	if err := p.runningPod(ctx, id); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, p.cfg.ExecTimeout)
	defer cancel()
	code, err := p.c.exec(ctx, podName(id), "workspace", argv, nil, out, io.Discard)
	if err != nil || code != 0 {
		return errHistory
	}
	return nil
}

// HistoryTree reads the snapshot of the claim's CLI directory and work tree.
func (p *Provider) HistoryTree(ctx context.Context, id workspace.ID) (HistoryTree, error) {
	argv := []string{p.cfg.WrapperPath, wsrun.TreeCommand}
	for _, r := range historyRoots {
		argv = append(argv, HistoryDir+"/"+r)
	}
	var out bytes.Buffer
	if err := p.historyExec(ctx, id, argv, &limited{w: &out, n: maxHistoryTree}); err != nil {
		return HistoryTree{}, err
	}
	lines := strings.Split(out.String(), "\n")
	if len(lines) < 2 || lines[len(lines)-1] != "" {
		return HistoryTree{}, errHistory
	}
	lines = lines[:len(lines)-1]
	var t HistoryTree
	switch lines[len(lines)-1] {
	case "end complete":
		t.Complete = true
	case "end truncated":
	default:
		return HistoryTree{}, errHistory
	}
	for _, l := range lines[:len(lines)-1] {
		e, ok := wsrun.ParseTreeLine(l)
		if !ok || !strings.HasPrefix(e.Path, HistoryDir+"/") {
			return HistoryTree{}, errHistory
		}
		t.Entries = append(t.Entries, e)
	}
	return t, nil
}

// historyRel says rel is a path below one of the claim's two trees.
func historyRel(rel string) bool {
	first, _, _ := strings.Cut(rel, "/")
	return rel != "" && path.Clean(rel) == rel && !path.IsAbs(rel) && first != rel && (first == historyRoots[0] || first == historyRoots[1])
}

// HistoryStat is the entry of one path of the claim (K8S-7b: the size, links and owner the tail checks before it reads).
func (p *Provider) HistoryStat(ctx context.Context, id workspace.ID, rel string) (wsrun.TreeEntry, error) {
	if !historyRel(rel) {
		return wsrun.TreeEntry{}, invalid(workspace.ReasonInvalidSpec)
	}
	var out bytes.Buffer
	if err := p.historyExec(ctx, id, []string{p.cfg.WrapperPath, wsrun.TreeCommand, HistoryDir + "/" + rel}, &limited{w: &out, n: maxHistoryStat}); err != nil {
		return wsrun.TreeEntry{}, err
	}
	lines := strings.Split(out.String(), "\n")
	if len(lines) != 3 || lines[1] != "end complete" || lines[2] != "" {
		return wsrun.TreeEntry{}, errHistory
	}
	e, ok := wsrun.ParseTreeLine(lines[0])
	if !ok || e.Missing || e.Path != HistoryDir+"/"+rel {
		return wsrun.TreeEntry{}, errHistory
	}
	return e, nil
}

// HistoryRead reads at most max bytes from off of one file of the claim, rel being its path under the claim (claude/... or work/...). With pin, the wrapper reads only the file
// of that device and inode (K8S-7b).
func (p *Provider) HistoryRead(ctx context.Context, id workspace.ID, rel string, off, max int64, pin *wsrun.FileID) ([]byte, error) {
	if !historyRel(rel) || off < 0 || max <= 0 || max > wsrun.MaxRead {
		return nil, invalid(workspace.ReasonInvalidSpec)
	}
	var out bytes.Buffer
	argv := []string{p.cfg.WrapperPath, wsrun.ReadCommand, HistoryDir, rel, strconv.FormatInt(off, 10), strconv.FormatInt(max, 10)}
	if pin != nil {
		argv = append(argv, strconv.FormatUint(pin.Dev, 10), strconv.FormatUint(pin.Ino, 10))
	}
	if err := p.historyExec(ctx, id, argv, &limited{w: &out, n: int(max)}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
