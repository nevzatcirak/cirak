package docker

import (
	"context"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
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
	errWorkOld   = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonWorkOld}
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
		if p.madeByAnotherRelease(id, tpl, lim, c) {
			return false, errWorkOld // still a refusal: nothing runs in it; only the word says whose it is (WS-UPGRADE slice 1)
		}
		return false, errWorkBody
	}
	return true, nil
}

// legacyTmpfs are the /tmp option strings earlier releases made (before D127 item 2): the size alone, and what the daemon reports of it (Docker's default noexec,nosuid,nodev). Anything else
// is not an earlier release's.
var legacyTmpfs = []string{"size=1g", "rw,noexec,nosuid,nodev,size=1g"}

// madeByAnotherRelease says whether a container that is NOT the pinned body is one this Bridge made under an earlier release: it carries this workspace's and this Bridge's labels and the
// work rights label, and it becomes exactly the pinned body once the known differences of earlier releases are undone (the parts folder under another path, the /tmp of before D127, no git
// configuration mount before D133) and at least one of them was undone. Anything else that differs (a capability, another source, a writable parts mount, an unknown /tmp) is not
// "another release's" and stays workspace_work_body. It only chooses the closed word of a refusal: it never lets a run start.
func (p *Provider) madeByAnotherRelease(id workspace.ID, tpl workspace.Template, lim workspace.Limits, c containerInfo) bool {
	if c.Config.Labels["cirak.workspace"] != string(id) || c.Config.Labels["cirak.bridge"] != p.cfg.BridgeID || c.Config.Labels[LabelRights] != workspace.RightsWork {
		return false
	}
	n := c // a copy: the mounts and the tmpfs map are rebuilt, never changed in place
	n.Mounts = append([]mountPoint(nil), c.Mounts...)
	undone := 0
	if p.cfg.AppsDir != "" {
		for i, m := range n.Mounts {
			if m.Destination == AppsMount && m.Type == "bind" && !m.RW && m.Source != p.cfg.AppsDir && p.installedPartsSibling(m.Source) {
				n.Mounts[i].Source = p.cfg.AppsDir
				undone++
			}
		}
	}
	if opts, ok := c.HostConfig.Tmpfs["/tmp"]; ok && len(c.HostConfig.Tmpfs) == 1 && slices.Contains(legacyTmpfs, opts) {
		n.HostConfig.Tmpfs = map[string]string{"/tmp": WorkTmpfsOptions}
		undone++
	}
	if !slices.ContainsFunc(c.Mounts, func(m mountPoint) bool { return m.Destination == GitConfigPath }) {
		n.Mounts = append(n.Mounts, mountPoint{Type: "bind", Source: filepath.Join(p.cfg.StateDir, string(id), "claude", gitConfigFile), Destination: GitConfigPath})
		undone++
	}
	// P1-1 of #2043 (task #2051): rc.22 made a work container with Memory and NO MemorySwap; a daemon that accounts swap stores that as 2 x Memory. Exactly that, with the Memory the limits in
	// force say, is a difference of an earlier release (alone, too) and is undone to the swap this host stores for the limit (swapFor). Any other swap value, or a Memory that is not the one in
	// force, is somebody else's change and stays workspace_work_body.
	if mem := int64(lim.MemoryMiB) << 20; lim.MemoryMiB >= 1 && c.HostConfig.Memory == mem && c.HostConfig.MemorySwap == 2*mem && p.swapFor(mem) != 2*mem {
		n.HostConfig.MemorySwap = p.swapFor(mem)
		undone++
	}
	// FIX-2785 P2-1 (A's FAIL in #2794): rc.29 and earlier made the container without corepack's registry and Node's proxy switch (PACKAGE-MANAGER, #2753). BOTH names absent, with everything
	// else the pinned body, is that release's container; one of them absent, or one with another value, is somebody else's change (the pinned check refuses a changed value as it is).
	if !envHas(c.Config.Env, "COREPACK_NPM_REGISTRY") && !envHas(c.Config.Env, "NODE_USE_ENV_PROXY") {
		n.Config.Env = append(append([]string(nil), c.Config.Env...), packageManagerEnv(id)...)
		undone++
	}
	return undone > 0 && p.pinnedWorkBody(id, tpl, lim, n)
}

// packageManagerEnv are the two entries PACKAGE-MANAGER added to the work body: corepack's registry (cacheEnv) and Node's switch to read the proxy (proxyComposed).
func packageManagerEnv(id workspace.ID) []string {
	var out []string
	for _, kv := range append(append([]string(nil), cacheEnv...), proxyComposed(id)...) {
		if strings.HasPrefix(kv, "COREPACK_NPM_REGISTRY=") || strings.HasPrefix(kv, "NODE_USE_ENV_PROXY=") {
			out = append(out, kv)
		}
	}
	return out
}

// envHas says whether env has an entry for the name (whatever its value).
func envHas(env []string, name string) bool {
	return slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
}

// partsSibling is the form an installation gives its parts directories: `apps` or `apps-<release>` (a word of letters, digits, dot, dash and underscore), next to each other in one directory.
var partsSibling = regexp.MustCompile(`^apps(-[A-Za-z0-9][A-Za-z0-9._-]{0,40})?$`)

// installedPartsSibling is whether src is a parts directory an earlier install of Cirak made: a sibling of the configured parts directory, named as the installation names them. A parts
// source anywhere else (a directory somebody mounted by hand) is "changed by somebody else" and is never replaced (review #2015 P3-1: the proof of what was there must not be lost).
func (p *Provider) installedPartsSibling(src string) bool {
	if src == "" || filepath.Clean(src) != src || p.cfg.AppsDir == "" || src == p.cfg.AppsDir {
		return false
	}
	return filepath.Dir(src) == filepath.Dir(p.cfg.AppsDir) && partsSibling.MatchString(filepath.Base(src))
}

// partsOld says whether the container's parts source is not the configured one (the audit line's closed yes or no: never the path).
func (p *Provider) partsOld(c containerInfo) bool {
	for _, m := range c.Mounts {
		if m.Destination == AppsMount && m.Source != p.cfg.AppsDir {
			return true
		}
	}
	return false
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
	if mem := int64(lim.MemoryMiB) << 20; lim.MemoryMiB < 1 || h.Memory != mem || h.MemorySwap != p.swapFor(mem) || h.NanoCpus != int64(lim.CPUs)*1_000_000_000 || h.PidsLimit != lim.PIDs {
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
	if p.cfg.AppsDir != "" && !allowed[AppsMount].seen { // D140 (review #2015 P3-4): the parts mount is required, as the cache is: a work container without it has no wrapper
		return false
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
