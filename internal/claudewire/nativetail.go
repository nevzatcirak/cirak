package claudewire

import (
	"context"
	"errors"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// NativeTail is the D70 read of ONE admitted transcript (task #1124): the chain recorded at the admission is checked again (a component, device or inode that changed since is refused
// before anything is opened), then the tail is read through the seam by claudecode.ReadTail, which treats the file as hostile text (regular, single link, the service user's, bounded,
// redacted). The caller (the MCP layer) has already decided, through the Policy, that this session may be read. It starts nothing and takes no guard.
func (h *Harness) NativeTail(ctx context.Context, adm claudecode.Admitted, now time.Time) (claudecode.Tail, error) {
	if h == nil || adm.Transcript == "" {
		return claudecode.Tail{}, errors.New("claude: the session has no admitted transcript")
	}
	if err := ctx.Err(); err != nil {
		return claudecode.Tail{}, err
	}
	ws, err := h.transcriptWorkspace(ctx, adm.Transcript)
	if err != nil {
		return claudecode.Tail{}, err
	}
	own := ws != nil
	var tree claudecode.TreeFS = h.tree
	var fsys claudecode.TailFS = h.tail
	if own && ws.Remote != nil { // K8S-7b: a remote workspace's transcript is rechecked against its own snapshot and read through its own reader, never the host's
		if tree, err = ws.Remote.Tree(ctx); err != nil {
			return claudecode.Tail{}, err
		}
		fsys = ws.Remote.Tail(ctx)
	}
	if tree == nil {
		tree = claudecode.OSTree{}
	}
	if err := adm.Recheck(tree); err != nil {
		return claudecode.Tail{}, err
	}
	if fsys == nil {
		fsys = OSTail{}
	}
	dev, ino, ok := adm.TranscriptIdentity()
	if !ok {
		return claudecode.Tail{}, errors.New("claude: the session has no recorded transcript identity")
	}
	return claudecode.ReadTail(ctx, fsys, adm.Transcript, h.uid, claudecode.TailOptions{Now: now, AnyOwner: own, Identity: &claudecode.TailIdentity{Dev: dev, Ino: ino}})
}
