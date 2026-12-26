package docker

import (
	"context"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// WS-WRITE (task #1858, D119, ADR-038 A8): a Claude run in a workspace that may write files and run commands has no tool sandbox; the container is the boundary. So the rights are
// not read from the argv: they are decided from the workspace's own record and its inspected container, before an exec exists, with a closed word for each refusal:
//   - workspace_work_off: the container was not made with the rights (no cirak.rights=work label), or the template does not state them any more (the rights only narrow after the
//     creation, never widen: the effective rights are the least of the container's and the template's);
//   - workspace_work_proxy: no egress proxy of the workspace's own, or one that is not running (the run's only way out is its proxy);
//   - workspace_work_body: the container is not the pinned one (capabilities, no-new-privileges, user, network, devices, mounts).

var (
	errWorkOff   = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonWorkOff}
	errWorkProxy = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonWorkProxy}
	errWorkBody  = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonWorkBody}
)

// numericUser is the image's own numeric user as the body states it: a uid, never 0, with an optional gid.
var numericUser = regexp.MustCompile(`^([1-9][0-9]{0,9})(:[0-9]{1,10})?$`)

// workRights decides whether a run of the workspace may use the work rights, from the container's label and the template: (false, nil) is the read rights, (true, nil) the work
// rights with every refusal already passed, an error a refusal with its closed word. It is called with the container the daemon reports now.
func (p *Provider) workRights(ctx context.Context, id workspace.ID, tpl workspace.Template, c containerInfo) (bool, error) {
	if c.Config.Labels[LabelRights] != workspace.RightsWork || !tpl.Writes() {
		return false, nil
	}
	if has, _ := p.hasProxy(ctx, id); !has { // the proxy is the workspace's own (its labels), not another's: a missing one or an error is no proxy
		return false, errWorkProxy
	}
	rec, err := p.cfg.Registry.Get(ctx, id)
	if err != nil {
		return false, errWorkBody
	}
	lim, ok := p.limitsOf(rec)
	if !ok {
		lim = workspace.TemplateLimits(tpl)
	}
	if !p.pinnedWorkBody(id, tpl, lim, c) {
		return false, errWorkBody
	}
	return true, nil
}

func hasWord(list []string, want string) bool {
	for _, w := range list {
		if strings.EqualFold(w, want) {
			return true
		}
	}
	return false
}

// pinnedWorkBody is whether the container the daemon reports (with the limits the record says it was made with, lim) is the pinned body of 7.3 with the rights of a work template: every capability dropped and none added, no privileged
// flag, no-new-privileges and no other security option, a read-only root, the workspace's own network, no device, no shared namespace, a numeric non-root user, and exactly the
// mounts the Bridge makes (nothing else: not the OpenCode provider keys, not another secret).
func (p *Provider) pinnedWorkBody(id workspace.ID, tpl workspace.Template, lim workspace.Limits, c containerInfo) bool {
	h := c.HostConfig
	// LIMITS-1 (D139 DQ-8): the container carries exactly the recorded limits, and its swap is its memory: a container whose limits anyone else changed, or that was made before the swap
	// was set, is not the pinned one (it is re-made, not trusted)
	if mem := int64(lim.MemoryMiB) << 20; lim.MemoryMiB < 1 || h.Memory != mem || h.MemorySwap != mem || h.NanoCpus != int64(lim.CPUs)*1_000_000_000 || h.PidsLimit != lim.PIDs {
		return false
	}
	if h.Privileged || len(h.CapAdd) != 0 || !hasWord(h.CapDrop, "ALL") || !h.ReadonlyRootfs || h.NetworkMode != NetworkName(id) {
		return false
	}
	if len(h.SecurityOpt) != 1 || (h.SecurityOpt[0] != "no-new-privileges" && h.SecurityOpt[0] != "no-new-privileges:true" && h.SecurityOpt[0] != "no-new-privileges=true") {
		return false
	}
	if h.PidMode != "" || (h.IpcMode != "" && h.IpcMode != "private" && h.IpcMode != "shareable") || (h.UsernsMode != "" && h.UsernsMode != "private") || len(h.Binds) != 0 {
		return false
	}
	if s := strings.TrimSpace(string(h.Devices)); s != "" && s != "null" && s != "[]" {
		return false
	}
	if !numericUser.MatchString(c.Config.User) || !pinnedTmpfs(h.Tmpfs) {
		return false
	}
	if p.cfg.AppsDir != "" { // IDLE-MAIN (D118): the main process is the wrapper's idle from the volume and nothing of the image's own (no ENTRYPOINT, no other command)
		if !reflect.DeepEqual(c.Config.Cmd, []string{WrapperPath, wsrun.IdleCommand}) || len(c.Config.Entrypoint) != 0 {
			return false
		}
	}
	dir := filepath.Join(p.cfg.StateDir, string(id))
	type want struct {
		src  string // exact source; "" means any clean source inside prefix
		in   string
		rw   bool
		seen bool
	}
	allowed := map[string]*want{
		"/work":                            {src: filepath.Join(dir, "work"), rw: true},
		containerClaude:                    {src: filepath.Join(dir, "claude"), rw: true},
		containerClaude + "/settings.json": {src: filepath.Join(dir, "claude", "settings.json")},
		GitConfigPath:                      {src: filepath.Join(dir, "claude", gitConfigFile)},
		secretsTarget + claudeTokenName:    {in: filepath.Join(dir, profileDirName, "secrets") + "/"},
		gitconfigTarget:                    {in: filepath.Join(dir, profileDirName) + "/"},
	}
	if tpl.Apps.CodeServer {
		allowed[wsrun.CodeDataDir] = &want{src: filepath.Join(dir, "code"), rw: true}
	}
	if p.cfg.AppsDir != "" {
		allowed[AppsMount] = &want{src: p.cfg.AppsDir}
	}
	allowed[ContainerCache] = &want{src: CacheDir(p.cfg.StateDir, id), rw: true} // HOME-CACHE: required for work (checked below, FIX-1910), exactly this one
	for _, m := range c.Mounts {
		w := allowed[m.Destination]
		if w == nil || w.seen || m.Type != "bind" || m.RW != w.rw {
			return false
		}
		w.seen = true
		if w.src != "" && m.Source != w.src {
			return false
		}
		if w.in != "" && (!strings.HasPrefix(m.Source, w.in) || filepath.Clean(m.Source) != m.Source || len(m.Source) <= len(w.in)) {
			return false
		}
	}
	for _, d := range []string{"/work", containerClaude, containerClaude + "/settings.json", GitConfigPath} { // D133: the git configuration is there like the settings
		if !allowed[d].seen { // the three binds every workspace has must be there
			return false
		}
	}
	if !allowed[ContainerCache].seen { // FIX-1910: a work container has the cache mount; one without it is not one of ours (no released version made a work container before the cache)
		return false
	}
	return cacheBodyIsPinned(c.Config.Env, id, true) // a work workspace has its own proxy: workRights required it before this check
}

// WorkTmpfsOptions are the options of a workspace's /tmp (D127 item 2): Docker's tmpfs default is noexec, which breaks Maven's jansi, `go test`, `go run`, netty and sqlite natives. The uid
// can execute in /work already, so noexec protected nothing; nosuid and nodev stay, written out so that the pin can ask for them.
const WorkTmpfsOptions = "rw,exec,nosuid,nodev,size=1g"

var tmpfsSize = regexp.MustCompile(`^size=[0-9]{1,6}[kmg]?$`)

// pinnedTmpfs is whether the container's tmpfs mounts are exactly /tmp, with exec, nosuid and nodev and nothing else that widens it (no suid, no dev, no other option).
func pinnedTmpfs(m map[string]string) bool {
	if len(m) != 1 {
		return false
	}
	opts, ok := m["/tmp"]
	if !ok {
		return false
	}
	seen := map[string]bool{}
	for _, o := range strings.Split(opts, ",") {
		switch {
		case o == "rw" || o == "exec" || o == "nosuid" || o == "nodev":
			if seen[o] {
				return false // a word once: a later one wins in a mount
			}
			seen[o] = true
		case tmpfsSize.MatchString(o):
			if seen["size"] {
				return false
			}
			seen["size"] = true
		default:
			return false
		}
	}
	return seen["exec"] && seen["nosuid"] && seen["nodev"]
}

// Rights is the rights of the runs this spawner starts, as the runner's container view states them: "work" when the checks of workRights passed, "read" otherwise.
func (s *spawner) Rights() string {
	if s.writes {
		return workspace.RightsWork
	}
	return workspace.RightsRead
}

// checkWorkStart is the check of Start for an argv of the work shape: it never decides the rights (the spawner was made with them), it only refuses a work argv in a spawner that does
// not have them, and a shape of the work argv that is not exactly the pinned one.
func (s *spawner) checkWorkStart(argv []string) error {
	if !claudecode.IsWorkArgv(argv) {
		return nil
	}
	if !s.writes {
		return errWorkOff
	}
	return nil
}
