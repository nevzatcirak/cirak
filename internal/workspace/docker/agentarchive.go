package docker

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// AGENT-ARCHIVE (ADR-022 A2 6, task #2264): the archive of ONE agent of a layout-2 workspace, which may be running and whose other agents may be running too. The order is the lifecycle's
// (wslife.Manager.ArchiveAgent): the provider's mark (BeginAgentArchive: no run of the agent holds a slot, and none can take one until the end), the export of the agent alone
// (AgentSource: the export helper over the work tree read-only, reading /work/<agent> only), its sessions archived, and the removal of `<state_dir>/<id>/work/<agent>` (RemoveAgent:
// only against that export, re-verified, with no stash, by the pinned removal of W6's delete). The workspace, its container and every other agent are never touched; the agent `main` of a
// layout-1 workspace (its directory is /work itself) is refused at every step.

var archiveAgentName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`) // ADR-022 A2 2.1, as the wrapper checks it

func agentContainerDir(agent string) string { return containerWork + "/" + agent }

// BeginAgentArchive marks the agent of the workspace as being archived. FIX-2270 (P1-1 of #2273): an agent is archived ONLY IN A STOPPED WORKSPACE, because every agent of it shares the
// one container, its uid and the whole /work: a run of another agent, a run in /work itself or a person's terminal could write into the agent's tree, and no mark on runs stops them. So
// the mark is first a door on the workspace's Start (enterStart refuses it, workspace_agent_archiving, until end), taken only when no start is inside it, and then the daemon must say
// the workspace is stopped (workspace_not_stopped). It is refused while the workspace is being removed or another archive of it runs (workspace_busy), and while a run of the agent
// holds a slot (workspace_agent_running). From here until end a run in the agent's directory is refused too.
func (p *Provider) BeginAgentArchive(ctx context.Context, id workspace.ID, agent string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !workspace.ValidID(string(id)) || !archiveAgentName.MatchString(agent) {
		return nil, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonAgentName}
	}
	p.rm.mu.Lock()
	if _, removing := p.rm.marks[id]; removing {
		p.rm.mu.Unlock()
		return nil, busyRemoving()
	}
	if p.rm.archives[id] || p.rm.starts[id] > 0 {
		p.rm.mu.Unlock()
		return nil, refuse(workspace.ReasonBusy) // one archive of the workspace at a time, and never while a start is inside the door
	}
	if p.rm.archives == nil {
		p.rm.archives = map[workspace.ID]bool{}
	}
	p.rm.archives[id] = true
	p.rm.mu.Unlock()
	door := func() {
		p.rm.mu.Lock()
		delete(p.rm.archives, id)
		p.rm.mu.Unlock()
	}
	dir := agentContainerDir(agent)
	p.runMu.Lock()
	for _, d := range p.runN[id] {
		if d == dir || strings.HasPrefix(d, dir+"/") {
			p.runMu.Unlock()
			door()
			return nil, refuse(workspace.ReasonAgentRunning)
		}
	}
	if p.archiving == nil {
		p.archiving = map[workspace.ID]map[string]bool{}
	}
	if p.archiving[id] == nil {
		p.archiving[id] = map[string]bool{}
	}
	p.archiving[id][dir] = true
	p.runMu.Unlock()
	end := func() {
		p.runMu.Lock()
		delete(p.archiving[id], dir)
		if len(p.archiving[id]) == 0 {
			delete(p.archiving, id)
		}
		p.runMu.Unlock()
		door()
	}
	if err := p.stoppedNow(ctx, id); err != nil {
		end()
		return nil, err
	}
	return end, nil
}

// stoppedNow is nil when the daemon says the workspace is stopped now; a running one is workspace_not_stopped, an answer that cannot be had is its error.
func (p *Provider) stoppedNow(ctx context.Context, id workspace.ID) error {
	st, err := p.Status(ctx, id)
	if err != nil {
		return err
	}
	if st != workspace.StatusStopped {
		return refuse(workspace.ReasonNotStopped)
	}
	return nil
}

// archivingAgent says whether the agent's mark is held and none of its runs holds a slot (which the mark makes true for its whole span; it is asked again before each step all the same).
func (p *Provider) archivingAgent(id workspace.ID, agent string) error {
	dir := agentContainerDir(agent)
	p.runMu.Lock()
	defer p.runMu.Unlock()
	if !p.archiving[id][dir] {
		return refuse(workspace.ReasonBusy) // only the archive that holds the mark exports or removes an agent
	}
	p.rm.mu.Lock()
	door := p.rm.archives[id]
	p.rm.mu.Unlock()
	if !door {
		return refuse(workspace.ReasonBusy)
	}
	for _, d := range p.runN[id] {
		if d == dir || strings.HasPrefix(d, dir+"/") {
			return refuse(workspace.ReasonAgentRunning)
		}
	}
	return nil
}

// BuildAgentExportBody is the export helper's body with the command `export <max-bytes> <agent>`: the same closed container, the same mounts (the whole work tree read-only), one agent read.
func BuildAgentExportBody(id workspace.ID, bridgeID, stateDir, image, user, appsDir, agent string, maxBytes int64) ContainerBody {
	b := BuildExportBody(id, bridgeID, stateDir, image, user, appsDir, maxBytes)
	b.Cmd = []string{WrapperPath, wsrun.ExportCommand, strconv.FormatInt(maxBytes, 10), agent}
	return b
}

// AgentSource is the wslife.Source of the export of one agent: the files of the agent's repository ("<agent>." and the export's names, its name the only line of the list), the stash
// count, and the transcripts as the workspace's export has them.
func (p *Provider) AgentSource(agent string, maxBytes int64) wslife.Source {
	return agentExport{p: p, agent: agent, max: maxBytes}
}

type agentExport struct {
	p     *Provider
	agent string
	max   int64
}

// Export runs the helper over the stopped workspace (FIX-2270): only the mark's holder may, and the daemon must say the workspace is stopped.
func (s agentExport) Export(ctx context.Context, id workspace.ID, emit func(wslife.Item) error) (wslife.NotKept, error) {
	p := s.p
	var nk wslife.NotKept
	err := p.agentHelper(ctx, id, s.agent, s.max, "", func(scratch string) error {
		read := p.readExport
		if read == nil {
			read = readExport
		}
		var err error
		nk, err = read(scratch, filepath.Join(p.cfg.StateDir, string(id), "claude"), s.max, emit)
		return err
	})
	if err != nil && !errors.Is(err, wslife.ErrOverBound) {
		var we *workspace.Error
		if !errors.As(err, &we) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			return wslife.NotKept{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
		}
		return wslife.NotKept{}, err
	}
	return nk, err
}

// agentHelper runs the export helper for one agent (`export <max-bytes> <agent>`) and calls use with the directory it wrote (read, if set, stands for it in a test). Every check of the
// workspace's export: the mark held, the workspace stopped, the template, the pinned directories, a numeric non-root image user, a fresh scratch directory removed at the end.
func (p *Provider) agentHelper(ctx context.Context, id workspace.ID, agent string, max int64, read string, use func(dir string) error) error {
	storage := &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	if p.cfg.AppsDir == "" || max <= 0 || !archiveAgentName.MatchString(agent) {
		return storage
	}
	r, err := p.known(ctx, id)
	if err != nil {
		return err
	}
	if err := p.archivingAgent(id, agent); err != nil {
		return err
	}
	if err := p.stoppedNow(ctx, id); err != nil {
		return err
	}
	tpl, ok := p.cfg.Templates.Lookup(r.Template)
	if !ok {
		return storage
	}
	if dirs := p.cleanDirs(id, []string{"work", "claude", CacheDirName}); len(dirs) != 3 {
		return refuseOwnership()
	}
	user, err := p.imageUserFor(ctx, id)
	if err != nil {
		return err
	}
	if !imageUser.MatchString(user) {
		return storage
	}
	cuid, err := p.containerUIDFor(ctx, id)
	if err != nil {
		return err
	}
	scratch := ExportScratch(p.cfg.StateDir, id)
	if err := p.freshScratch(scratch, cuid); err != nil {
		return err
	}
	defer func() { _ = p.cfg.FS.RemoveAll(scratch) }()
	timeout := p.cfg.ExportTimeout
	if timeout <= 0 {
		timeout = defaultExportTimeout
	}
	code, err := p.runHelper(ctx, id, ExporterName(id), "export", BuildAgentExportBody(id, p.cfg.BridgeID, p.cfg.StateDir, tpl.Image, user, p.cfg.AppsDir, agent, max), timeout, p.cfg.CleanPoll)
	if err != nil {
		return err
	}
	switch code {
	case 0:
	case wsrun.ExitBundleNoRepo:
		return refuse(workspace.ReasonAgentUnknown)
	case wsrun.ExitBundleLayoutOne:
		return refuse(workspace.ReasonAgentLayout)
	case wsrun.ExitAgentNested:
		return refuse(workspace.ReasonAgentNested)
	case wsrun.ExitExportOverBound:
		return wslife.ErrOverBound
	case wsrun.ExitExportGitIgnoresOverrides:
		return refuse(workspace.ReasonExportUnverified)
	case 125:
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonWrapperOld}
	default:
		return storage
	}
	if read == "" {
		read = scratch
	}
	return use(read)
}

// agentExportMaxAge is the oldest export RemoveAgent accepts (FIX-2270, P3-2 of #2273): the one this archive just made, never an old one.
const agentExportMaxAge = 30 * time.Minute

// recheckFiles are the files of an agent's export that the recheck before its removal compares byte for byte: the refs (every commit), the tracked changes and the untracked files.
func recheckFiles(agent string) []string {
	return []string{agent + "." + wsrun.ExportRefs, agent + "." + wsrun.ExportDiff, agent + "." + wsrun.ExportUntracked}
}

// sameAsExport says whether what the helper wrote now (dir) is what the export (exp) holds: the three recheckFiles equal, byte for byte, and the stash count the same. Anything missing,
// of another kind or different is false.
func sameAsExport(dir, exp, agent string, stashes int, max int64) bool {
	now, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer now.Close()
	then, err := os.OpenRoot(exp)
	if err != nil {
		return false
	}
	defer then.Close()
	for _, n := range recheckFiles(agent) {
		a, err := fileSum(now, n, max)
		if err != nil {
			return false
		}
		b, err := fileSum(then, n, max)
		if err != nil || a != b {
			return false
		}
	}
	f, err := openRegular(now, wsrun.ExportStashes, 64)
	if err != nil {
		return false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 65))
	return err == nil && string(b) == strconv.Itoa(stashes)+"\n"
}

func fileSum(root *os.Root, name string, max int64) ([32]byte, error) {
	f, err := openRegular(root, name, max)
	if err != nil {
		return [32]byte{}, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, max+1)); err != nil {
		return [32]byte{}, err
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out, nil
}

// RemoveAgent removes `<state_dir>/<id>/work/<agent>` after its export: only the mark's holder, with no run of the agent, with delete configured (the artifact directory), against the
// export of stamp and sha re-verified now (hashes, sizes, modes, owner), one that is this agent's (its diff is there) and holds no stash. The workspace's directory, work/ and the
// agent's directory must be real directories of the Bridge's own (no link is followed); a layout-1 work tree is refused. What the Bridge's uid cannot remove is emptied by the
// workspace's own uid in a cleaner that mounts the agent's directory alone, and then removed. Nothing else is touched; an agent already gone is not an error.
func (p *Provider) RemoveAgent(ctx context.Context, id workspace.ID, agent, stamp, sha string, maxBytes int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.cfg.Delete == nil {
		return refuse(workspace.ReasonDeleteOff)
	}
	if !archiveAgentName.MatchString(agent) {
		return &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonAgentName}
	}
	if !stampPattern.MatchString(stamp) || !shaPattern.MatchString(sha) || maxBytes <= 0 {
		return refuse(workspace.ReasonReceipt)
	}
	made, err := time.Parse("20060102T150405Z", stamp)
	if now := p.cfg.Now(); err != nil || now.Sub(made) > agentExportMaxAge || made.After(now.Add(time.Minute)) {
		return refuse(workspace.ReasonReceipt) // FIX-2270: only the export this archive just made
	}
	rec, err := p.known(ctx, id)
	if err != nil {
		return err
	}
	if rec.Status == workspace.StatusDormant || rec.Status == workspace.StatusDeleted {
		return refuse(workspace.ReasonBusy)
	}
	if err := p.archivingAgent(id, agent); err != nil {
		return err
	}
	exp := filepath.Join(p.cfg.Delete.ArtifactDir, string(id), stamp)
	nk, err := wslife.Verify(exp, sha)
	if err != nil {
		return refuse(workspace.ReasonExportUnverified)
	}
	if nk.Stashes > 0 {
		return refuse(workspace.ReasonStashes)
	}
	if fi, err := os.Lstat(filepath.Join(exp, agent+"."+wsrun.ExportDiff)); err != nil || !fi.Mode().IsRegular() {
		return refuse(workspace.ReasonExportUnverified) // an export of something else: never the receipt of this agent's work
	}
	root := filepath.Join(p.cfg.StateDir, string(id))
	for _, d := range []string{root, filepath.Join(root, "work")} {
		i, err := p.cfg.FS.Lstat(d)
		if err != nil || i.Mode&os.ModeSymlink != 0 || !i.Mode.IsDir() || i.UID != p.cfg.BridgeUID {
			return refuseOwnership()
		}
	}
	if _, err := p.cfg.FS.Lstat(filepath.Join(root, "work", ".git")); err == nil {
		return refuse(workspace.ReasonAgentLayout) // layout 1: /work is the one agent's repository, never removed this way
	}
	dir := filepath.Join(root, "work", agent)
	switch i, err := p.cfg.FS.Lstat(dir); {
	case errors.Is(err, fs.ErrNotExist):
		return nil // already gone (an earlier attempt removed it)
	case err != nil:
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	case i.Mode&os.ModeSymlink != 0 || !i.Mode.IsDir() || i.UID != p.cfg.BridgeUID:
		return refuseOwnership() // checked before anything is removed
	}
	// FIX-2270 (P1-1 of #2273): the tree is compared with the export right before the removal: the same helper runs again (it asks the daemon whether the workspace is stopped first), and what it writes must be the export's, byte for byte;
	// anything that changed since (a commit, a change, a new untracked file, a stash) refuses and removes nothing.
	same := false
	if err := p.agentHelper(ctx, id, agent, maxBytes, p.recheckDir, func(now string) error {
		same = sameAsExport(now, exp, agent, nk.Stashes, maxBytes)
		return nil
	}); err != nil {
		if errors.Is(err, wslife.ErrOverBound) {
			return refuse(workspace.ReasonAgentChanged) // the tree grew past the bound since the export: it changed
		}
		return err
	}
	if !same {
		return refuse(workspace.ReasonAgentChanged)
	}
	if err := p.cfg.FS.RemoveAll(dir); err != nil {
		if cerr := p.runAgentCleaner(ctx, id, agent); cerr != nil {
			return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
		}
		if err := p.cfg.FS.RemoveAll(dir); err != nil {
			return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
		}
	}
	return nil
}

// BuildAgentCleanBody is the cleaner's body for one agent's directory: the whole `<state_dir>/<id>/work` at CleanMount/work and the agent's name as the command's argument (`clean agent <name>`),
// never `work/<agent>` as a mount source (FIX-2530, review #2534 P2-1: a daemon resolving a Subpath inside a volume follows a link an agent planted in work/, into another workspace's part). In the
// container a link cannot leave the mount. The cleaner empties only the named directory and keeps the other agents'.
func BuildAgentCleanBody(id workspace.ID, bridgeID, stateDir, image, user, appsDir, agent string) ContainerBody {
	b := BuildCleanBody(id, bridgeID, stateDir, image, user, appsDir, wsrun.CleanAgent, []string{"work"})
	b.Cmd = []string{WrapperPath, wsrun.CleanCommand, wsrun.CleanAgent, agent}
	return b
}

func (p *Provider) runAgentCleaner(ctx context.Context, id workspace.ID, agent string) error {
	storage := &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	if p.cfg.AppsDir == "" {
		return storage
	}
	r, err := p.known(ctx, id)
	if err != nil {
		return err
	}
	tpl, ok := p.cfg.Templates.Lookup(r.Template)
	if !ok {
		return storage
	}
	user, err := p.imageUserFor(ctx, id)
	if err != nil {
		return err
	}
	if !imageUser.MatchString(user) {
		return storage
	}
	timeout := p.cfg.CleanTimeout
	if timeout <= 0 {
		timeout = defaultCleanTimeout
	}
	code, err := p.runHelper(ctx, id, CleanerName(id), "clean", BuildAgentCleanBody(id, p.cfg.BridgeID, p.cfg.StateDir, tpl.Image, user, p.cfg.AppsDir, agent), timeout, p.cfg.CleanPoll)
	if err != nil {
		return err
	}
	if code != 0 {
		return storage
	}
	return nil
}
