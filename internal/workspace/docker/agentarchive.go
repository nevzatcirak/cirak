package docker

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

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

// BeginAgentArchive marks the agent of the workspace as being archived: refused while one of its runs holds a slot (workspace_agent_running), while the workspace is being removed or the
// agent is already being archived (workspace_busy). From here until end, a run in the agent's directory is refused (workspace_agent_archiving) in the same step as the slot check.
func (p *Provider) BeginAgentArchive(ctx context.Context, id workspace.ID, agent string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !workspace.ValidID(string(id)) || !archiveAgentName.MatchString(agent) {
		return nil, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonAgentName}
	}
	if true { // RED stub
		return func() {}, nil
	}
	p.rm.mu.Lock()
	_, removing := p.rm.marks[id]
	p.rm.mu.Unlock()
	if removing {
		return nil, busyRemoving()
	}
	dir := agentContainerDir(agent)
	p.runMu.Lock()
	defer p.runMu.Unlock()
	if p.archiving[id][dir] {
		return nil, refuse(workspace.ReasonBusy)
	}
	for _, d := range p.runN[id] {
		if d == dir || strings.HasPrefix(d, dir+"/") {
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
	return func() {
		p.runMu.Lock()
		defer p.runMu.Unlock()
		delete(p.archiving[id], dir)
		if len(p.archiving[id]) == 0 {
			delete(p.archiving, id)
		}
	}, nil
}

// archivingAgent says whether the agent's mark is held and none of its runs holds a slot (which the mark makes true for its whole span; it is asked again before each step all the same).
func (p *Provider) archivingAgent(id workspace.ID, agent string) error {
	if true { // RED stub
		return refuse(workspace.ReasonBusy)
	}
	dir := agentContainerDir(agent)
	p.runMu.Lock()
	defer p.runMu.Unlock()
	if !p.archiving[id][dir] {
		return refuse(workspace.ReasonBusy) // only the archive that holds the mark exports or removes an agent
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

// Export runs the helper while the workspace may run: only the mark's holder may, with no run of the agent (the tree it reads does not change under it; a neighbour's may, and is not read).
func (s agentExport) Export(ctx context.Context, id workspace.ID, emit func(wslife.Item) error) (wslife.NotKept, error) {
	p := s.p
	storage := &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	if p.cfg.AppsDir == "" || s.max <= 0 || !archiveAgentName.MatchString(s.agent) {
		return wslife.NotKept{}, storage
	}
	r, err := p.known(ctx, id)
	if err != nil {
		return wslife.NotKept{}, err
	}
	if err := p.archivingAgent(id, s.agent); err != nil {
		return wslife.NotKept{}, err
	}
	tpl, ok := p.cfg.Templates.Lookup(r.Template)
	if !ok {
		return wslife.NotKept{}, storage
	}
	if dirs := p.cleanDirs(id, []string{"work", "claude", CacheDirName}); len(dirs) != 3 {
		return wslife.NotKept{}, refuseOwnership()
	}
	user, err := p.imageUserFor(ctx, id)
	if err != nil {
		return wslife.NotKept{}, err
	}
	if !imageUser.MatchString(user) {
		return wslife.NotKept{}, storage
	}
	cuid, err := p.containerUIDFor(ctx, id)
	if err != nil {
		return wslife.NotKept{}, err
	}
	scratch := ExportScratch(p.cfg.StateDir, id)
	if err := p.freshScratch(scratch, cuid); err != nil {
		return wslife.NotKept{}, err
	}
	defer func() { _ = p.cfg.FS.RemoveAll(scratch) }()
	timeout := p.cfg.ExportTimeout
	if timeout <= 0 {
		timeout = defaultExportTimeout
	}
	code, err := p.runHelper(ctx, id, ExporterName(id), "export", BuildAgentExportBody(id, p.cfg.BridgeID, p.cfg.StateDir, tpl.Image, user, p.cfg.AppsDir, s.agent, s.max), timeout, p.cfg.CleanPoll)
	if err != nil {
		return wslife.NotKept{}, err
	}
	switch code {
	case 0:
	case wsrun.ExitBundleNoRepo:
		return wslife.NotKept{}, refuse(workspace.ReasonAgentUnknown)
	case wsrun.ExitBundleLayoutOne:
		return wslife.NotKept{}, refuse(workspace.ReasonAgentLayout)
	case wsrun.ExitExportOverBound:
		return wslife.NotKept{}, wslife.ErrOverBound
	case wsrun.ExitExportGitIgnoresOverrides:
		return wslife.NotKept{}, refuse(workspace.ReasonExportUnverified)
	case 125:
		return wslife.NotKept{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonWrapperOld}
	default:
		return wslife.NotKept{}, storage
	}
	read := p.readExport
	if read == nil {
		read = readExport
	}
	nk, err := read(scratch, filepath.Join(p.cfg.StateDir, string(id), "claude"), s.max, emit)
	if err != nil && !errors.Is(err, wslife.ErrOverBound) {
		var we *workspace.Error
		if !errors.As(err, &we) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			return wslife.NotKept{}, storage
		}
	}
	return nk, err
}

// RemoveAgent removes `<state_dir>/<id>/work/<agent>` after its export: only the mark's holder, with no run of the agent, with delete configured (the artifact directory), against the
// export of stamp and sha re-verified now (hashes, sizes, modes, owner), one that is this agent's (its diff is there) and holds no stash. The workspace's directory, work/ and the
// agent's directory must be real directories of the Bridge's own (no link is followed); a layout-1 work tree is refused. What the Bridge's uid cannot remove is emptied by the
// workspace's own uid in a cleaner that mounts the agent's directory alone, and then removed. Nothing else is touched; an agent already gone is not an error.
func (p *Provider) RemoveAgent(ctx context.Context, id workspace.ID, agent, stamp, sha string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if true { // RED stub
		return refuse(workspace.ReasonBusy)
	}
	if p.cfg.Delete == nil {
		return refuse(workspace.ReasonDeleteOff)
	}
	if !archiveAgentName.MatchString(agent) {
		return &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonAgentName}
	}
	if !stampPattern.MatchString(stamp) || !shaPattern.MatchString(sha) {
		return refuse(workspace.ReasonReceipt)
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

// BuildAgentCleanBody is the cleaner's body for one agent's directory: `<state_dir>/<id>/work/<agent>` alone, at CleanMount/<agent> (directly under the mount point, as the cleaner
// empties only what is there; never work/ itself, which holds the other agents).
func BuildAgentCleanBody(id workspace.ID, bridgeID, stateDir, image, user, appsDir, agent string) ContainerBody {
	b := BuildCleanBody(id, bridgeID, stateDir, image, user, appsDir, wsrun.CleanAll, nil)
	b.HostConfig.Mounts = append(b.HostConfig.Mounts, mount{Type: "bind", Source: filepath.Join(stateDir, string(id), "work", agent), Target: wsrun.CleanMount + "/" + agent})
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
