package docker

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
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
	// Maven: the repository, and the switch that makes Maven 3.9's native HTTP transport (Resolver 1.9, Apache HttpClient) read the JVM's proxy properties (the key was renamed
	// in Resolver 2 / Maven 4; both are set, an unknown -D is ignored). The proxy itself is in JAVA_TOOL_OPTIONS below.
	"MAVEN_OPTS=-Dmaven.repo.local=" + ContainerCache + "/maven/repository -Daether.connector.http.useSystemProperties=true -Daether.transport.apache.useSystemProperties=true",
	// Go: the module cache is made read-write, so that the Bridge's own uid can empty it (ClearCache); Go makes it read-only (0555 directories) otherwise. A repository cannot set
	// GOFLAGS (only the environment and the user's go env file can, and $HOME is read-only), so nothing of a repository is replaced.
	"GOFLAGS=-modcacherw",
	"GRADLE_USER_HOME=" + ContainerCache + "/gradle",
	"PIP_CACHE_DIR=" + ContainerCache + "/pip",
	"UV_CACHE_DIR=" + ContainerCache + "/uv",
	"CARGO_HOME=" + ContainerCache + "/cargo",
	"CIRAK_TOOLS_DIR=" + ContainerCache + "/tools",
	// PACKAGE-MANAGER (task #2753, D219 (5)): not a cache. corepack fetches the package manager a repository names in `packageManager`; this sends Yarn 2+ (repo.yarnpkg.com by
	// default) and Yarn 1 (registry.yarnpkg.com) to the npm registry, the one host every workspace with the node set has. Measured, not read (pkgmanagers_net_test.go).
	"COREPACK_NPM_REGISTRY=https://registry.npmjs.org",
	// D133 (HOTFIX-GIT): not a cache, but the same closed, pinned list: git's global configuration is the file Cirak renders (GitConfigText). Every exec of the container inherits it.
	"GIT_CONFIG_GLOBAL=" + GitConfigPath,
}

func init() {
	// every name of the list is a host-side name too (a worker run sets some): the Claude run's environment rules drop a host value and leave the container's own, never pass one on
	for _, k := range cacheEnvNames() {
		if _, ok := containerEnvRules[k]; !ok {
			containerEnvRules[k] = envRule{kind: envDrop}
		}
	}
}

// proxyDependent are the names of the environment whose value is the workspace's own egress proxy (its container name): the JVM's proxy properties, which Maven, Gradle and every other
// JVM tool read and the variable HTTPS_PROXY they do not, and Yarn Berry's own setting, which does not read HTTPS_PROXY either. They are set only for a workspace that has a proxy
// (proxyEnv), after the list above, and a work body carries exactly the composed values (cacheBodyIsPinned).
//
// NODE_USE_ENV_PROXY=1 (PACKAGE-MANAGER, task #2753) makes Node's own fetch read HTTPS_PROXY (Node 22.21+ and 24.5+; the image has 22.24 and 24.24): corepack does not read it
// otherwise and went straight out, which the workspace's network does not route (live, 30 December). Its value is not the proxy, but it means something only with one.
var proxyDependent = []string{"JAVA_TOOL_OPTIONS", "YARN_HTTPS_PROXY", "NODE_USE_ENV_PROXY"}

// proxyComposed returns the proxy-dependent entries for a workspace's proxy. JAVA_TOOL_OPTIONS is read by every JVM the container starts (Maven, the Gradle client and its daemon, javac), as the
// JVM's own rule says; http.nonProxyHosts keeps the loopback direct (it is also the exclusion list of the https handler).
func proxyComposed(id workspace.ID) []string {
	h := ProxyName(id)
	return []string{
		"JAVA_TOOL_OPTIONS=-Dhttps.proxyHost=" + h + " -Dhttps.proxyPort=" + strconv.Itoa(ProxyPort) + " -Dhttp.nonProxyHosts=localhost|127.*|[::1]",
		"YARN_HTTPS_PROXY=http://" + h + ":" + strconv.Itoa(ProxyPort),
		"NODE_USE_ENV_PROXY=1",
	}
}

// CacheEnv returns the list (a copy).
func CacheEnv() []string { return append([]string(nil), cacheEnv...) }

// cacheEnvNames are the names of cacheEnv.
func cacheEnvNames() []string {
	out := make([]string, 0, len(cacheEnv)+len(proxyDependent))
	for _, kv := range cacheEnv {
		k, _, _ := strings.Cut(kv, "=")
		out = append(out, k)
	}
	return append(out, proxyDependent...)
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
	TreeBytes(ctx context.Context, path string, limit int64) (int64, error)
}

// maxTreeEntries bounds the entries one TreeBytes walk visits (R1895-B P3-1): a cache of millions of small files is not walked to its end at every start. ErrTreeTooLarge is
// the walk that reached it; the start check counts such a cache as full (it is told, and the person clears it), CacheState leaves it unmeasured.
var maxTreeEntries = 1_000_000 // a variable only for the test of the bound

var ErrTreeTooLarge = errors.New("tree has too many entries")

// CacheState is what the provider knows of a workspace's cache.
type CacheState struct {
	// Mounted is false for a read workspace made before this release (a work container without the mount is refused, FIX-1910): its container has no cache mount and cannot be changed (delete it and create it again to have one).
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
		if n, err := ts.TreeBytes(ctx, CacheDir(p.cfg.StateDir, id), st.Limit); err == nil {
			st.Bytes, st.Full = n, n >= st.Limit
		}
	}
	return st, nil
}

// checkCacheRoom refuses a start whose cache has reached its limit, with the closed word `workspace_cache_full` (nothing is deleted: the person clears the cache of the stopped
// workspace, ClearCache). A file system that cannot total a tree, a cache that does not exist or one that cannot be read does not refuse: the disk bound is still the file system's.
func (p *Provider) checkCacheRoom(ctx context.Context, r workspace.Record) error {
	ts, ok := p.cfg.FS.(TreeSizer)
	if !ok {
		return nil
	}
	limit := cacheLimitBytes(p.disk(r.Template))
	n, err := ts.TreeBytes(ctx, CacheDir(p.cfg.StateDir, r.ID), limit)
	if errors.Is(err, ErrTreeTooLarge) {
		n = limit // too many entries to count is full: the start is refused and the person clears the cache (R1895-B P3-1)
	}
	// a walk that met a directory it cannot read returns the sum so far with its error: a sum that is already over the limit is full, whatever else could not be read (R1895-E P3-1);
	// below the limit an unreadable tree is unmeasured and the file system's own bound applies
	if n < limit {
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
	if err := cl.ClearDir(dir); err == nil {
		return nil
	}
	// WS-CLEAN (ADR-038 A12): what the Bridge's uid could not remove (a tool's 0755 directory, Go's 0555 module cache) is removed by the workspace's own uid, then the rest again
	if err := p.runCleaner(ctx, id, wsrun.CleanCache, []string{CacheDirName}); err != nil {
		return err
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

// cacheBodyIsPinned is the work check's part for the cache (D124). A container WITH the cache mount carries exactly the closed environment, every value as fixed and once; and, for the
// workspace's own proxy (withProxy, which a work workspace always has: workRights has just required it), exactly the composed proxy values, so another proxy host or another port in
// them is refused; without a proxy the proxy-dependent names are absent. Anything else (a name moved into /work, half the list, another proxy, another source) is not the body the Bridge
// made: a tool of a work run would then write where the Bridge never pinned. There is no relaxed branch for a body without the mount: no released version made a container with rights
// work (it came with #1868, after rc.20), so pinnedWorkBody has already refused a work container with no cache mount before this is called (FIX-1910, #1910 P2-1').
func cacheBodyIsPinned(env []string, id workspace.ID, withProxy bool) bool {
	names := map[string]bool{}
	for _, n := range cacheEnvNames() {
		names[n] = true
	}
	have := map[string]string{}
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || !names[k] {
			continue
		}
		if _, dup := have[k]; dup {
			return false
		}
		have[k] = kv
	}
	want := append([]string(nil), cacheEnv...)
	if withProxy {
		want = append(want, proxyComposed(id)...)
	}
	if len(have) != len(want) {
		return false
	}
	for _, kv := range want {
		k, _, _ := strings.Cut(kv, "=")
		if have[k] != kv {
			return false
		}
	}
	return true
}
