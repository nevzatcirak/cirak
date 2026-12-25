package docker

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// HOME-CACHE (task #1890, D124): what a workspace downloads (a Go module, an npm package, a Maven artifact) survives its container. `<state_dir>/<id>/cache` is the Bridge's
// directory, pinned like `claude/` (PinDirs), mounted read-write at ONE fixed path of every container made from this release on, kept over stop, start, idle stop, dormant, wake and a
// Bridge restart, and removed only with the workspace. It is never inside `/work` (a repository never sees it) and never shared between workspaces (one could poison another).

// ContainerCache is the cache's fixed path in the container. It is the XDG cache directory of the container's user: under `$HOME` (so a tool that ignores the variables below
// still finds it), and not under `/work`.
const ContainerCache = containerHome + "/.cache"

// CacheDirName is the cache's directory under `<state_dir>/<id>/`.
const CacheDirName = "cache"

// CacheDir is the host directory of a workspace's cache.
func CacheDir(stateDir string, id workspace.ID) string {
	return filepath.Join(stateDir, string(id), CacheDirName)
}

// cacheEnv is the closed list of the environment the container carries so that the tools write below ContainerCache, each value fixed. It is in this one place: BuildBody sets it,
// the work body check (pinnedWorkBody) accepts exactly these values, and containerEnvRules lets the same names through only as the container's own (a host value is dropped). Each name
// was checked against the tool's own page (ADR-038 A10 section 3; pnpm's store follows PNPM_HOME and YARN_GLOBAL_FOLDER follows Yarn's documented naming rule, which is UNVERIFIED for that one name); the last entry is for the next slice (TOOLCHAIN) and nothing reads it yet.
var cacheEnv = []string{
	"XDG_CACHE_HOME=" + ContainerCache,
	"GOCACHE=" + ContainerCache + "/go-build",
	"GOMODCACHE=" + ContainerCache + "/go-mod",
	"GOPATH=" + ContainerCache + "/go",
	"npm_config_cache=" + ContainerCache + "/npm",
	"PNPM_HOME=" + ContainerCache + "/pnpm",
	"YARN_CACHE_FOLDER=" + ContainerCache + "/yarn",
	"YARN_GLOBAL_FOLDER=" + ContainerCache + "/yarn-global",
	"MAVEN_OPTS=-Dmaven.repo.local=" + ContainerCache + "/maven/repository",
	"GRADLE_USER_HOME=" + ContainerCache + "/gradle",
	"PIP_CACHE_DIR=" + ContainerCache + "/pip",
	"UV_CACHE_DIR=" + ContainerCache + "/uv",
	"CARGO_HOME=" + ContainerCache + "/cargo",
	"CIRAK_TOOLS_DIR=" + ContainerCache + "/tools",
}

func init() {
	// every name of the list is a host-side name too (a worker run sets some): the Claude run's environment rules drop a host value and leave the container's own, never pass one on
	for _, k := range cacheEnvNames() {
		if _, ok := containerEnvRules[k]; !ok {
			containerEnvRules[k] = envRule{kind: envDrop}
		}
	}
}

// CacheEnv returns the list (a copy).
func CacheEnv() []string { return append([]string(nil), cacheEnv...) }

// cacheEnvNames are the names of cacheEnv.
func cacheEnvNames() []string {
	out := make([]string, 0, len(cacheEnv))
	for _, kv := range cacheEnv {
		k, _, _ := strings.Cut(kv, "=")
		out = append(out, k)
	}
	return out
}

// cacheLimitBytes is what the cache may hold before a start says `workspace_cache_full`: half of the template's disk (the other half is the work tree and the profile). The disk
// limit itself (a project quota, or the watermark of CheckSpace) counts the cache because it lives inside `<state_dir>/<id>/`.
func cacheLimitBytes(diskGiB int) int64 {
	if diskGiB < 1 {
		diskGiB = 1
	}
	return int64(diskGiB) << 29 // GiB / 2
}

// TreeSizer is the optional facility of an FS to total a directory tree (links are not followed, never more than limit is read: it stops at the first sum above limit). The
// production file system has it; one that does not has no cache check, and the cache's own file system limit still applies.
type TreeSizer interface {
	TreeBytes(path string, limit int64) (int64, error)
}

// CacheState is what the provider knows of a workspace's cache.
type CacheState struct {
	// Mounted is false for a workspace made before this release: its container has no cache mount and cannot be changed (delete it and create it again to have one).
	Mounted bool
	// Bytes is the size of the cache directory (-1: not measured), Limit the size at which a start is refused.
	Bytes, Limit int64
	Full         bool
}

// CacheState reads whether the workspace's container mounts the cache and, when the file system can total a tree, how big the cache is.
func (p *Provider) CacheState(ctx context.Context, id workspace.ID) (CacheState, error) {
	r, err := p.known(ctx, id)
	if err != nil {
		return CacheState{}, err
	}
	c, err := p.eng.InspectContainer(ctx, ContainerName(id))
	if err != nil {
		return CacheState{}, fail(err)
	}
	st := CacheState{Bytes: -1, Limit: cacheLimitBytes(p.disk(r.Template))}
	for _, m := range c.Mounts {
		if m.Destination == ContainerCache && m.Type == "bind" && m.RW && m.Source == CacheDir(p.cfg.StateDir, id) {
			st.Mounted = true
		}
	}
	if ts, ok := p.cfg.FS.(TreeSizer); ok && st.Mounted {
		if n, err := ts.TreeBytes(CacheDir(p.cfg.StateDir, id), st.Limit); err == nil {
			st.Bytes, st.Full = n, n >= st.Limit
		}
	}
	return st, nil
}

// checkCacheRoom refuses a start whose cache has reached its limit, with the closed word `workspace_cache_full` (nothing is deleted: the person clears the cache of the stopped
// workspace, ClearCache). A file system that cannot total a tree, a cache that does not exist or one that cannot be read does not refuse: the disk bound is still the file system's.
func (p *Provider) checkCacheRoom(r workspace.Record) error {
	ts, ok := p.cfg.FS.(TreeSizer)
	if !ok {
		return nil
	}
	limit := cacheLimitBytes(p.disk(r.Template))
	n, err := ts.TreeBytes(CacheDir(p.cfg.StateDir, r.ID), limit)
	if err != nil || n < limit {
		return nil
	}
	return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonCacheFull}
}

// ClearCache empties the cache of a STOPPED workspace and nothing else: the container, `work/`, `claude/`, the profile and the records are not touched. It refuses (workspace_busy)
// a workspace whose container is not stopped, a cache that is not the pinned directory (a link, another owner: workspace_ownership), and a container that is not this workspace's.
// What is left: the directory itself, as pinned, empty; the next run downloads again.
func (p *Provider) ClearCache(ctx context.Context, id workspace.ID) error {
	if _, err := p.known(ctx, id); err != nil {
		return err
	}
	if err := p.verify(ctx); err != nil {
		return err
	}
	c, err := p.eng.InspectContainer(ctx, ContainerName(id))
	if err != nil {
		return fail(err)
	}
	if c.Config.Labels["cirak.workspace"] != string(id) || c.Config.Labels["cirak.bridge"] != p.cfg.BridgeID {
		return refuseOwnership()
	}
	if c.State.Status != "exited" && c.State.Status != "created" {
		return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonBusy}
	}
	dir := CacheDir(p.cfg.StateDir, id)
	i, err := p.cfg.FS.Lstat(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil // none to clear: a workspace made before this release
		}
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	}
	if i.Mode&fs.ModeSymlink != 0 || !i.Mode.IsDir() || i.UID != p.cfg.BridgeUID {
		return refuseOwnership()
	}
	cl, ok := p.cfg.FS.(CacheClearer)
	if !ok {
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	}
	if err := cl.ClearDir(dir); err != nil {
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage} // the cause never leaves
	}
	return nil
}

// CacheClearer is the optional facility of an FS to remove everything inside a directory (never the directory itself, never through a link).
type CacheClearer interface {
	ClearDir(path string) error
}

// cacheBodyIsPinned is the work check's part for the cache (D124): a container with the cache mount carries exactly the closed environment, every value as fixed; one without the mount
// (made before this release) carries none of those names. Anything else (a name moved to another path, half the list, a value of the image's own for one of the names) is not the
// body the Bridge made: a tool of a work run would then write where the Bridge never pinned.
func cacheBodyIsPinned(env []string, mounted bool) bool {
	have := map[string]string{}
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		for _, n := range cacheEnvNames() {
			if k == n {
				if _, dup := have[k]; dup {
					return false
				}
				have[k] = kv
			}
		}
	}
	if !mounted {
		return len(have) == 0
	}
	for _, kv := range cacheEnv {
		k, _, _ := strings.Cut(kv, "=")
		if have[k] != kv {
			return false
		}
	}
	return true
}
