package docker

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// HOME-CACHE (task #1890, D124): what a workspace downloads survives its container.

func TestEveryContainersBodyMountsTheCacheAtOneFixedPathOutsideWork(t *testing.T) {
	for _, rights := range []string{"", "read", "work"} {
		tpl, _ := workTemplates(t, rights).Lookup("claude-ws")
		for _, apps := range []string{"", appsDir} {
			b := BuildBody(tpl, wsA, "br", state, "10001", "", apps)
			var got []mount
			for _, m := range b.HostConfig.Mounts {
				if m.Target == ContainerCache {
					got = append(got, m)
				}
			}
			want := mount{Type: "bind", Source: filepath.Join(state, string(wsA), "cache", ""), Target: "/home/ws/.cache"}
			if len(got) != 1 || got[0] != want {
				t.Errorf("rights %q apps %q: cache mounts %+v, want exactly %+v", rights, apps, got, want)
			}
		}
	}
	// never inside /work (a repository never sees it), never another workspace's, always inside this workspace's own directory
	if strings.HasPrefix(ContainerCache, "/work") || strings.HasPrefix(CacheDir(state, wsA), filepath.Join(state, string(wsA), "work")) {
		t.Error("the cache is inside /work")
	}
	if !strings.HasPrefix(CacheDir(state, wsA), filepath.Join(state, string(wsA))+"/") || CacheDir(state, wsA) == CacheDir(state, wsB) {
		t.Errorf("the cache directory %q", CacheDir(state, wsA))
	}
}

func TestTheCacheEnvironmentIsOneClosedListUnderTheMount(t *testing.T) {
	want := []string{"XDG_CACHE_HOME", "GOCACHE", "GOMODCACHE", "GOPATH", "npm_config_cache", "PNPM_HOME", "YARN_CACHE_FOLDER", "YARN_GLOBAL_FOLDER", "MAVEN_OPTS", "GOFLAGS",
		"GRADLE_USER_HOME", "PIP_CACHE_DIR", "UV_CACHE_DIR", "CARGO_HOME", "CIRAK_TOOLS_DIR", "COREPACK_NPM_REGISTRY", "GIT_CONFIG_GLOBAL", "JAVA_TOOL_OPTIONS", "YARN_HTTPS_PROXY", "NODE_USE_ENV_PROXY"}
	if got := cacheEnvNames(); !reflect.DeepEqual(got, want) {
		t.Fatalf("the list\n got %v\nwant %v", got, want)
	}
	seen := map[string]bool{}
	for _, kv := range CacheEnv() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || seen[k] || k != "GOFLAGS" && k != "GIT_CONFIG_GLOBAL" && k != "COREPACK_NPM_REGISTRY" && !strings.Contains(v, ContainerCache) || strings.Contains(v, "/work") || strings.ContainsAny(kv, " \n\x00") && k != "MAVEN_OPTS" {
			t.Errorf("entry %q", kv)
		}
		seen[k] = true
		// the Claude run's own rules let a host value of the name through as nothing: dropped, so the container's value stays
		if r, ok := containerEnvRules[k]; !ok || r.kind != envDrop {
			t.Errorf("%s: the environment rule is %+v, want a drop", k, r)
		}
	}
	// MAVEN_OPTS holds exactly the repository setting and the two switches of the resolver, nothing else for the JVM
	for _, kv := range CacheEnv() {
		if strings.HasPrefix(kv, "MAVEN_OPTS=") && kv != "MAVEN_OPTS=-Dmaven.repo.local=/home/ws/.cache/maven/repository -Daether.connector.http.useSystemProperties=true -Daether.transport.apache.useSystemProperties=true" {
			t.Errorf("MAVEN_OPTS %q", kv)
		}
	}
	// a template body carries exactly that list and nothing else
	b := BuildBody(goTemplate(t), wsA, bridg, state, "10001", "", "")
	if !reflect.DeepEqual(b.Env, CacheEnv()) {
		t.Errorf("body env %v", b.Env)
	}
}

func TestPinDirsPinsTheCacheLikeClaudeAndRefusesEveryOtherShape(t *testing.T) {
	f := newFakeFS()
	if err := PinDirs(f, state, wsA, tDaemon, tBridge, tCont); err != nil {
		t.Fatal(err)
	}
	i := f.files[workID()+"/cache"]
	if !i.Mode.IsDir() || i.Mode.Perm() != 0o770 || i.UID != tBridge || !i.Access.Equal(WorkACL(tDaemon, tCont)) || !i.Default.Equal(WorkDefaultACL(tBridge, tCont)) {
		t.Fatalf("cache: %+v", i)
	}
	c := workID() + "/cache"
	for name, mod := range map[string]func(*fakeFS){
		"a link":        func(f *fakeFS) { x := f.files[c]; x.Mode = os.ModeSymlink | 0o777; f.files[c] = x },
		"a file":        func(f *fakeFS) { x := f.files[c]; x.Mode = 0o660; f.files[c] = x },
		"another owner": func(f *fakeFS) { x := f.files[c]; x.UID = tCont; f.files[c] = x },
		"mode 0777":     func(f *fakeFS) { x := f.files[c]; x.Mode = os.ModeDir | 0o777; f.files[c] = x },
		"no list":       func(f *fakeFS) { x := f.files[c]; x.Access = nil; f.files[c] = x },
	} {
		g := newFakeFS()
		if err := PinDirs(g, state, wsA, tDaemon, tBridge, tCont); err != nil {
			t.Fatal(err)
		}
		mod(g)
		wantErrNamed(t, name, PinDirs(g, state, wsA, tDaemon, tBridge, tCont))
	}
}

// the tools find what the container's environment names, a host value of the same name never wins, and the run's files land in the workspace's own cache directory
func TestAClaudeRunMeetsTheContainersCacheVariablesAndNeverAHostValue(t *testing.T) {
	r := newExecRig(t, nil)
	r.d.ClaudeMode = "cache-write"
	ch, err := r.spawner(t).Start(r.hostSpec(t, "GOCACHE=/home/hostuser/go-build", "GOMODCACHE=/home/hostuser/go/pkg/mod")) // a worker run's host values (dropped by the rules)
	if err != nil {
		t.Fatal(err)
	}
	_ = ch.CloseStdin()
	out, _ := io.ReadAll(ch.Stdout())
	ch.Wait()
	var m map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &m); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	host := CacheDir(r.dir, wsA) // the fake maps the container path onto the bind's source
	if m["GOMODCACHE"] != host+"/go-mod" || m["GOCACHE"] != host+"/go-build" {
		t.Errorf("the run saw %v, want the container's own values under %s", m, host)
	}
	for k, v := range m {
		if s, _ := v.(string); strings.Contains(s, "hostuser") {
			t.Errorf("%s carries a host value: %s", k, s)
		}
	}
	if _, err := os.Stat(filepath.Join(host, "go-mod", "example.com", "m@v1.0.0", "go.mod")); err != nil {
		t.Errorf("the module is not in the workspace's cache directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.dir, string(wsA), "work", "sub", "example.com")); err == nil {
		t.Error("the cache reached the work tree")
	}
}

func TestWhatARunDownloadsSurvivesStopStartAndANewSpawner(t *testing.T) {
	r := newExecRig(t, nil)
	ctx := context.Background()
	r.d.ClaudeMode = "cache-write"
	ch, err := r.spawner(t).Start(r.hostSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	_ = ch.CloseStdin()
	_, _ = io.Copy(io.Discard, ch.Stdout())
	if x := ch.Wait(); x.Code != 0 {
		t.Fatalf("the writing run: %+v", x)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	r.d.ClaudeMode = "cache-read"
	ch, err = r.spawner(t).Start(r.hostSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	_ = ch.CloseStdin()
	out, _ := io.ReadAll(ch.Stdout())
	if x := ch.Wait(); x.Code != 0 || !strings.Contains(string(out), "module example.com/m") {
		t.Fatalf("the next run did not find what the first one downloaded: %+v %q", x, out)
	}
}

func TestTheWorkBodyCheckKnowsTheCacheMountAndItsEnvironment(t *testing.T) {
	r := newWorkRig(t, "work")
	tpl, _ := r.p.cfg.Templates.Lookup("claude-ws")
	good, err := r.p.eng.InspectContainer(context.Background(), ContainerName(wsA))
	if err != nil {
		t.Fatal(err)
	}
	if !r.p.pinnedWorkBody(wsA, tpl, workspace.TemplateLimits(tpl), good) {
		t.Fatal("a container made by this release is not the pinned work body")
	}
	cacheIdx := -1
	for i, m := range good.Mounts {
		if m.Destination == ContainerCache {
			cacheIdx = i
		}
	}
	if cacheIdx < 0 {
		t.Fatalf("the rig's container has no cache mount: %+v", good.Mounts)
	}
	cp := func() containerInfo {
		c := good
		c.Mounts = append([]mountPoint(nil), good.Mounts...)
		c.Config.Env = append([]string(nil), good.Config.Env...)
		return c
	}
	for name, mod := range map[string]func(*containerInfo){
		"the cache read-only": func(c *containerInfo) { c.Mounts[cacheIdx].RW = false },
		"another source": func(c *containerInfo) {
			c.Mounts[cacheIdx].Source = filepath.Join(r.p.cfg.StateDir, string(wsB), "cache")
		},
		"the work tree as the cache": func(c *containerInfo) {
			c.Mounts[cacheIdx].Source = filepath.Join(r.p.cfg.StateDir, string(wsA), "work")
		},
		"a volume":                 func(c *containerInfo) { c.Mounts[cacheIdx].Type = "volume" },
		"a second cache mount":     func(c *containerInfo) { c.Mounts = append(c.Mounts, c.Mounts[cacheIdx]) },
		"GOCACHE moved into /work": func(c *containerInfo) { setEnv(c, "GOCACHE", "/work/.gocache") },
		"GOPATH moved away":        func(c *containerInfo) { setEnv(c, "GOPATH", "/tmp/gopath") },
		"MAVEN_OPTS with another flag": func(c *containerInfo) {
			setEnv(c, "MAVEN_OPTS", "-Dmaven.repo.local=/home/ws/.cache/maven/repository -Xmx9g")
		},
		"a name twice":                       func(c *containerInfo) { c.Config.Env = append(c.Config.Env, "GOCACHE=/home/ws/.cache/go-build") },
		"a name of the list missing":         func(c *containerInfo) { dropEnv(c, "CARGO_HOME") },
		"the mount with no environment":      func(c *containerInfo) { c.Config.Env = nil },
		"the environment with no mount":      func(c *containerInfo) { c.Mounts = append(c.Mounts[:cacheIdx:cacheIdx], c.Mounts[cacheIdx+1:]...) },
		"GIT_CONFIG_GLOBAL elsewhere (D133)": func(c *containerInfo) { setEnv(c, "GIT_CONFIG_GLOBAL", "/work/.gitconfig") },
		"GIT_CONFIG_GLOBAL missing (D133)":   func(c *containerInfo) { dropEnv(c, "GIT_CONFIG_GLOBAL") },
		"the tools directory moved":          func(c *containerInfo) { setEnv(c, "CIRAK_TOOLS_DIR", "/work/tools") },
		"the cache path inside the profile":  func(c *containerInfo) { c.Mounts[cacheIdx].Destination = containerClaude + "/cache" },
	} {
		c := cp()
		mod(&c)
		if r.p.pinnedWorkBody(wsA, tpl, workspace.TemplateLimits(tpl), c) {
			t.Errorf("%s: the body check passes", name)
		}
	}
}

func setEnv(c *containerInfo, k, v string) {
	for i, kv := range c.Config.Env {
		if strings.HasPrefix(kv, k+"=") {
			c.Config.Env[i] = k + "=" + v
			return
		}
	}
	c.Config.Env = append(c.Config.Env, k+"="+v)
}

func dropEnv(c *containerInfo, k string) {
	var out []string
	for _, kv := range c.Config.Env {
		if !strings.HasPrefix(kv, k+"=") {
			out = append(out, kv)
		}
	}
	c.Config.Env = out
}

// FIX-1910 (#1910 P2-1'): no released version ever made a container with rights work (it came with #1868, after rc.20), so a WORK container with no cache mount is not one of ours: it is
// refused, whatever its environment says. A READ workspace made before the cache has no mount and none of the names, never comes through the work check, and stays usable.
func TestAWorkContainerWithNoCacheMountIsRefusedAndAnOlderReadWorkspaceStaysUsable(t *testing.T) {
	strip := func(r *execRig, env []string) {
		c := r.container()
		hc := hostCfg(c)
		var kept []any
		for _, m := range hc["Mounts"].([]any) {
			if m.(map[string]any)["Target"] != ContainerCache {
				kept = append(kept, m)
			}
		}
		hc["Mounts"] = kept
		if env == nil {
			delete(c.Body, "Env")
		} else {
			c.Body["Env"] = env
		}
	}
	ctx := context.Background()
	for name, env := range map[string][]string{
		"no environment":                     nil,
		"the image's own GOPATH":             {"GOPATH=/go", "PATH=/usr/bin"},
		"another proxy for the JVM":          {"JAVA_TOOL_OPTIONS=-Dhttps.proxyHost=evil.example -Dhttps.proxyPort=3128"},
		"another proxy for Yarn":             {"YARN_HTTPS_PROXY=http://evil.example:3128"},
		"GOFLAGS of the image":               {"GOFLAGS=-mod=mod"},
		"names into the cache not mounted":   {"GOPATH=/home/ws/.cache/go"},
		"the whole list with the mount gone": append(CacheEnv(), proxyComposed(wsA)...),
	} {
		r := newWorkRig(t, "work")
		strip(r, env)
		if st, err := r.p.CacheState(ctx, wsA); err != nil || st.Mounted {
			t.Fatalf("%s: %+v %v", name, st, err)
		}
		_, err := r.p.ClaudeSpawner(wsA)
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonWorkBody)
		if err != nil {
			continue
		}
		t.Errorf("%s: a work container with no cache mount is accepted", name)
	}
	// an older READ workspace: no mount, no names, still a read run, and it says it has no cache
	r := newWorkRig(t, "read")
	strip(r, nil)
	if st, err := r.p.CacheState(ctx, wsA); err != nil || st.Mounted {
		t.Fatalf("an older read workspace: %+v %v", st, err)
	}
	sp, err := r.p.ClaudeSpawner(wsA)
	if err != nil {
		t.Fatalf("an older read workspace is refused: %v", err)
	}
	if w, ok := sp.(interface{ Rights() string }); !ok || w.Rights() != "read" {
		t.Errorf("an older read workspace: %v", sp)
	}
}

func TestAStartRefusesAFullCacheWithItsClosedWordAndOnlyThen(t *testing.T) {
	r := newWorkRig(t, "work")
	ctx := context.Background()
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	dir := CacheDir(r.p.cfg.StateDir, wsA)
	limit := cacheLimitBytes(r.p.disk("claude-ws"))
	if limit != int64(r.p.disk("claude-ws"))<<29 || limit <= 0 {
		t.Fatalf("limit %d", limit)
	}
	r.fs.tree = map[string]int64{dir: limit - 1}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatalf("a cache below the limit: %v", err)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	r.fs.tree[dir] = limit
	wantErr(t, r.p.Start(ctx, wsA), workspace.CodeUpstream, workspace.ReasonCacheFull)
	if st, _ := r.p.CacheState(ctx, wsA); !st.Full || st.Bytes != limit {
		t.Errorf("state %+v", st)
	}
	// nothing was deleted by itself, and the container did not start
	if len(r.fs.removed) != 0 || len(r.fs.cleared) != 0 {
		t.Errorf("something was removed: %v %v", r.fs.removed, r.fs.cleared)
	}
	// a walk that met a directory it cannot read: the sum so far over the limit is full, below it the tree is unmeasured and does not refuse (R1895-E P3-1)
	r.fs.treeErr = os.ErrPermission
	wantErr(t, r.p.Start(ctx, wsA), workspace.CodeUpstream, workspace.ReasonCacheFull)
	r.fs.tree[dir] = limit - 1
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatalf("an unreadable tree below the limit: %v", err)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	r.fs.treeErr, r.fs.tree[dir] = nil, limit
	// a file system that cannot total a tree does not refuse
	r.fs.noTree = true
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatalf("no total: %v", err)
	}
}

func TestClearCacheEmptiesOnlyTheCacheOfAStoppedWorkspace(t *testing.T) {
	r := newWorkRig(t, "work")
	ctx := context.Background()
	dir := CacheDir(r.p.cfg.StateDir, wsA)
	// running: refused, nothing cleared
	wantErr(t, r.p.ClearCache(ctx, wsA), workspace.CodeForbidden, workspace.ReasonBusy)
	if len(r.fs.cleared) != 0 {
		t.Fatalf("cleared while running: %v", r.fs.cleared)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	// the cache directory on this rig is a real directory the fake FS does not know: it says what the pinned one looks like
	r.fs.files[dir] = FileInfo{Mode: os.ModeDir | 0o770, UID: r.p.cfg.BridgeUID}
	if err := r.p.ClearCache(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.fs.cleared, []string{dir}) || len(r.fs.removed) != 0 {
		t.Fatalf("cleared %v removed %v: only the cache's contents go", r.fs.cleared, r.fs.removed)
	}
	// a link, another owner: refused as an ownership failure, nothing cleared
	r.fs.cleared = nil
	r.fs.files[dir] = FileInfo{Mode: os.ModeSymlink | 0o777, UID: r.p.cfg.BridgeUID}
	wantErr(t, r.p.ClearCache(ctx, wsA), workspace.CodeForbidden, workspace.ReasonOwnership)
	r.fs.files[dir] = FileInfo{Mode: os.ModeDir | 0o770, UID: r.p.cfg.BridgeUID + 1}
	wantErr(t, r.p.ClearCache(ctx, wsA), workspace.CodeForbidden, workspace.ReasonOwnership)
	if len(r.fs.cleared) != 0 {
		t.Errorf("cleared a cache that is not the pinned one: %v", r.fs.cleared)
	}
	// a failing removal says storage, never the cause
	r.fs.files[dir] = FileInfo{Mode: os.ModeDir | 0o770, UID: r.p.cfg.BridgeUID}
	r.fs.clearErr = os.ErrPermission
	wantErr(t, r.p.ClearCache(ctx, wsA), workspace.CodeUpstream, workspace.ReasonStorage)
	// an unknown workspace
	wantErr(t, r.p.ClearCache(ctx, wsB), workspace.CodeForbidden, workspace.ReasonUnknown)
}

// the mount is the cache only when it is this workspace's own directory, read-write, bound: anything else at that path is not "has a cache"
func TestCacheStateCountsOnlyTheWorkspacesOwnReadWriteBind(t *testing.T) {
	ctx := context.Background()
	for name, mod := range map[string]func(map[string]any){
		"another source": func(m map[string]any) { m["Source"] = filepath.Join(state, string(wsB), "cache") },
		"read-only":      func(m map[string]any) { m["ReadOnly"] = true },
		"a volume":       func(m map[string]any) { m["Type"] = "volume" },
	} {
		r := newWorkRig(t, "work")
		hc := hostCfg(r.container())
		for _, m := range hc["Mounts"].([]any) {
			if mm := m.(map[string]any); mm["Target"] == ContainerCache {
				mod(mm)
			}
		}
		if st, err := r.p.CacheState(ctx, wsA); err != nil || st.Mounted {
			t.Errorf("%s: %+v %v", name, st, err)
		}
	}
}

// the production file system: the walk stops at the limit and never follows a link, and clearing keeps the directory, removes what is inside and never follows a link out
func TestTheProductionFileSystemTotalsAndClearsATreeWithoutFollowingLinks(t *testing.T) {
	if _, ok := OSFS().(TreeSizer); !ok {
		t.Skip("no tree total on this platform")
	}
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, make([]byte, 5000), 0o600); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(root, "cache")
	if err := os.MkdirAll(filepath.Join(cache, "a", "b"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"a/one", "a/b/two"} {
		if err := os.WriteFile(filepath.Join(cache, f), make([]byte, 1000), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(cache, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(cache, "dirlink")); err != nil {
		t.Fatal(err)
	}
	ts := OSFS().(TreeSizer)
	if n, err := ts.TreeBytes(context.Background(), cache, 1<<30); err != nil || n != 2000 {
		t.Fatalf("total %d %v: files only, links not followed", n, err)
	}
	if n, err := ts.TreeBytes(context.Background(), cache, 1000); err != nil || n < 1000 || n > 1000 {
		t.Fatalf("a walk that stops at the limit: %d %v", n, err)
	}
	// a directory the walk cannot read: the sum so far comes back with the error (checkCacheRoom reads the sum)
	locked := filepath.Join(cache, "z-locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	if n, err := ts.TreeBytes(context.Background(), cache, 1<<30); err == nil || n != 2000 {
		t.Errorf("an unreadable directory: %d %v, want the sum so far (2000) and an error", n, err)
	}
	_ = os.Chmod(locked, 0o700)
	if err := OSFS().(CacheClearer).ClearDir(cache); err != nil {
		t.Fatal(err)
	}
	if es, err := os.ReadDir(cache); err != nil || len(es) != 0 {
		t.Fatalf("after clearing: %v %v: the directory stays and is empty", es, err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("clearing followed a link out: %v", err)
	}
	if err := OSFS().(CacheClearer).ClearDir(filepath.Join(root, "missing")); err == nil {
		t.Error("clearing a directory that is not there says nothing")
	}
}

// M1895 (D125 reply on #1895): the workspace's only way out is its egress proxy, and a JVM does not read HTTPS_PROXY. A workspace with a proxy has the JVM's properties, composed from
// ITS proxy's name, and Yarn Berry's setting; one without a proxy has none of them; applied twice (the proxy and OpenCode both) they are still named once.
func TestAWorkspaceWithAProxyHasTheProxyInTheFormTheJVMAndYarnBerryRead(t *testing.T) {
	px := ProxyName(wsA)
	wantJVM := "JAVA_TOOL_OPTIONS=-Dhttps.proxyHost=" + px + " -Dhttps.proxyPort=3128 -Dhttp.nonProxyHosts=localhost|127.*|[::1]"
	tpl := goTemplate(t)
	plain := BuildBody(tpl, wsA, bridg, state, "10001", "", "")
	for _, kv := range plain.Env {
		for _, n := range proxyDependent {
			if strings.HasPrefix(kv, n+"=") {
				t.Errorf("a body with no proxy carries %s", kv)
			}
		}
	}
	b := proxyEnv(plain, wsA)
	b = proxyEnv(b, wsA) // OpenCode applies it again
	got := map[string]int{}
	val := map[string]string{}
	for _, kv := range b.Env {
		k, _, _ := strings.Cut(kv, "=")
		got[k]++
		val[k] = kv
	}
	for _, n := range append([]string{"HTTPS_PROXY", "https_proxy", "GOCACHE", "MAVEN_OPTS"}, proxyDependent...) {
		if got[n] != 1 {
			t.Errorf("%s is in the body %d times", n, got[n])
		}
	}
	if val["JAVA_TOOL_OPTIONS"] != wantJVM || val["YARN_HTTPS_PROXY"] != "YARN_HTTPS_PROXY=http://"+px+":3128" {
		t.Errorf("composed values: %q %q", val["JAVA_TOOL_OPTIONS"], val["YARN_HTTPS_PROXY"])
	}
	// the host the JVM is told is the one ProxyEnv tells everything else
	if !strings.Contains(strings.Join(ProxyEnv(wsA), " "), "http://"+px+":3128") {
		t.Errorf("ProxyEnv: %v", ProxyEnv(wsA))
	}
	// Maven's native transport reads the properties only with its switch; both names of the switch (Resolver 1.x, 2.x) are in the fixed MAVEN_OPTS
	for _, w := range []string{"-Daether.connector.http.useSystemProperties=true", "-Daether.transport.apache.useSystemProperties=true", "-Dmaven.repo.local=/home/ws/.cache/maven/repository"} {
		if !strings.Contains(val["MAVEN_OPTS"], w) {
			t.Errorf("MAVEN_OPTS lacks %s: %s", w, val["MAVEN_OPTS"])
		}
	}
	// the module cache is read-write, so the Bridge's own uid can empty it (go makes it 0555 otherwise)
	if val["GOFLAGS"] != "GOFLAGS=-modcacherw" {
		t.Errorf("GOFLAGS %q", val["GOFLAGS"])
	}
}

// The body check expects the composed values exactly: with the proxy, without it, and for no other proxy host, port or extra JVM option.
func TestTheBodyCheckExpectsTheComposedProxyValuesExactly(t *testing.T) {
	compose := func(id workspace.ID, withProxy bool) []string {
		b := BuildBody(goTemplate(t), id, bridg, state, "10001", "", "")
		if withProxy {
			b = proxyEnv(b, id)
		}
		return b.Env
	}
	if !cacheBodyIsPinned(compose(wsA, true), wsA, true) || !cacheBodyIsPinned(compose(wsA, false), wsA, false) {
		t.Fatal("a body as the Bridge makes it is not accepted")
	}
	with := func(env []string, k, v string) []string {
		out := []string(nil)
		for _, kv := range env {
			if !strings.HasPrefix(kv, k+"=") {
				out = append(out, kv)
			}
		}
		if v != "" {
			out = append(out, k+"="+v)
		}
		return out
	}
	good := compose(wsA, true)
	for name, env := range map[string][]string{
		"another workspace's proxy host": with(good, "JAVA_TOOL_OPTIONS", "-Dhttps.proxyHost="+ProxyName(wsB)+" -Dhttps.proxyPort=3128 -Dhttp.nonProxyHosts=localhost|127.*|[::1]"),
		"an outside proxy host":          with(good, "JAVA_TOOL_OPTIONS", "-Dhttps.proxyHost=evil.example -Dhttps.proxyPort=3128 -Dhttp.nonProxyHosts=localhost|127.*|[::1]"),
		"another port":                   with(good, "JAVA_TOOL_OPTIONS", "-Dhttps.proxyHost="+ProxyName(wsA)+" -Dhttps.proxyPort=8080 -Dhttp.nonProxyHosts=localhost|127.*|[::1]"),
		"an extra JVM option":            with(good, "JAVA_TOOL_OPTIONS", "-Dhttps.proxyHost="+ProxyName(wsA)+" -Dhttps.proxyPort=3128 -Dhttp.nonProxyHosts=localhost|127.*|[::1] -Xmx9g"),
		"a wider non-proxy list":         with(good, "JAVA_TOOL_OPTIONS", "-Dhttps.proxyHost="+ProxyName(wsA)+" -Dhttps.proxyPort=3128 -Dhttp.nonProxyHosts=*"),
		"Yarn's proxy elsewhere":         with(good, "YARN_HTTPS_PROXY", "http://evil.example:3128"),
		"the JVM entry missing":          with(good, "JAVA_TOOL_OPTIONS", ""),
		"Yarn's entry missing":           with(good, "YARN_HTTPS_PROXY", ""),
		"GOFLAGS changed":                with(good, "GOFLAGS", "-mod=mod"),
		"GOFLAGS missing":                with(good, "GOFLAGS", ""),
		"MAVEN_OPTS without the switch":  with(good, "MAVEN_OPTS", "-Dmaven.repo.local=/home/ws/.cache/maven/repository"),
	} {
		if cacheBodyIsPinned(env, wsA, true) {
			t.Errorf("%s: accepted", name)
		}
	}
	// with no proxy the proxy-dependent names are not there at all
	if cacheBodyIsPinned(good, wsA, false) {
		t.Error("proxy values in a body that is checked as having no proxy")
	}
	// the composed values of another workspace are not this one's
	if cacheBodyIsPinned(compose(wsB, true), wsA, true) {
		t.Error("the values of another workspace's proxy are accepted")
	}
}

// a worker run's host value of the new names never reaches the container
func TestTheNewNamesAreDroppedFromAHostValue(t *testing.T) {
	for _, n := range []string{"GOFLAGS", "JAVA_TOOL_OPTIONS", "YARN_HTTPS_PROXY"} {
		if r, ok := containerEnvRules[n]; !ok || r.kind != envDrop {
			t.Errorf("%s: %+v", n, r)
		}
	}
}
