package docker

import (
	"bufio"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/egressproxy"
)

// PACKAGE-MANAGER (task #2753, D219 (5)): a real install of each package manager a repository can name in `packageManager`, through the real egress proxy allowing the node set only,
// with the environment a workspace's container carries (CacheEnv and the proxy entries). The workspace's network has no route but the proxy; here a preload stands for that: every
// socket of a Node process to anything but the loopback fails, so a tool that ignores the proxy fails as it does in a workspace. Needs the registries: it runs in CI (which fails
// instead of skipping when node or corepack is missing) and where CIRAK_NET_TESTS=1 is set.

const blockDirect = `const net = require('net'); const orig = net.Socket.prototype.connect;
net.Socket.prototype.connect = function (...a) { const o = a[0]; const h = (o && typeof o === 'object') ? (o.host || (o.path ? 'unix' : 'localhost')) : (typeof a[1] === 'string' ? a[1] : 'localhost');
  if (!['127.0.0.1', 'localhost', '::1', 'unix'].includes(h)) { process.stderr.write('DIRECT ' + h + '\n'); const e = new Error('connect EHOSTUNREACH ' + h); e.code = 'EHOSTUNREACH'; process.nextTick(() => this.destroy(e)); return this; }
  return orig.apply(this, a); };
`

type pmProxy struct {
	mu      sync.Mutex
	asked   map[string]bool
	refused map[string]bool
}

func startPMProxy(t *testing.T) (*pmProxy, string) {
	t.Helper()
	allow, _ := workspace.EgressSet("node")
	h, err := egressproxy.New(egressproxy.Config{Allow: allow})
	if err != nil {
		t.Fatal(err)
	}
	p := &pmProxy{asked: map[string]bool{}, refused: map[string]bool{}}
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &pmRec{ResponseWriter: w}
		h.ServeHTTP(rec, r)
		host, _, _ := net.SplitHostPort(r.Host)
		p.mu.Lock()
		p.asked[host] = true
		if rec.code != 0 && rec.code != http.StatusOK {
			p.refused[host] = true
		}
		p.mu.Unlock()
	})}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return p, "http://" + ln.Addr().String()
}

func (p *pmProxy) hosts() (asked, refused []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for h := range p.asked {
		asked = append(asked, h)
	}
	for h := range p.refused {
		refused = append(refused, h)
	}
	sort.Strings(asked)
	sort.Strings(refused)
	return asked, refused
}

type pmRec struct {
	http.ResponseWriter
	code int
}

func (r *pmRec) WriteHeader(c int) { r.code = c; r.ResponseWriter.WriteHeader(c) }
func (r *pmRec) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	r.code = http.StatusOK
	return r.ResponseWriter.(http.Hijacker).Hijack()
}

// workspaceNodeEnv is the environment of a workspace's container for the Node tools: CacheEnv with the cache moved under dir, the proxy entries with the test's proxy, and a PATH.
func workspaceNodeEnv(t *testing.T, dir, proxy string) []string {
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	pre := filepath.Join(dir, "no-route.js")
	if err := os.WriteFile(pre, []byte(blockDirect), 0o600); err != nil {
		t.Fatal(err)
	}
	node, _ := exec.LookPath("node")
	env := []string{"HOME=" + home, "PATH=" + filepath.Join(home, "bin") + ":" + filepath.Dir(node) + ":/usr/bin:/bin", "NODE_OPTIONS=--require " + pre, "COREPACK_ENABLE_DOWNLOAD_PROMPT=0",
		"COREPACK_HOME=" + filepath.Join(dir, "corepack")}
	for _, kv := range CacheEnv() {
		if strings.HasPrefix(kv, "GIT_CONFIG_GLOBAL=") || strings.HasPrefix(kv, "MAVEN_OPTS=") {
			continue
		}
		env = append(env, strings.ReplaceAll(kv, ContainerCache, filepath.Join(dir, "cache")))
	}
	for _, kv := range ProxyEnv(wsA) {
		k, _, _ := strings.Cut(kv, "=")
		env = append(env, k+"="+proxy)
	}
	for _, kv := range proxyComposed(wsA) {
		switch k, v, _ := strings.Cut(kv, "="); {
		case k == "JAVA_TOOL_OPTIONS":
		case strings.Contains(v, ProxyName(wsA)):
			env = append(env, k+"="+proxy)
		default:
			env = append(env, kv)
		}
	}
	return env
}

// nodeSupportsEnvProxy: NODE_USE_ENV_PROXY is read by Node 24.5 and later and by 22.21 and later.
func nodeSupportsEnvProxy(v string) bool {
	parts := strings.SplitN(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".", 3)
	if len(parts) < 2 {
		return false
	}
	maj, _ := strconv.Atoi(parts[0])
	min, _ := strconv.Atoi(parts[1])
	return maj > 24 || maj == 24 && min >= 5 || maj == 22 && min >= 21 || maj == 23
}

func TestEachPackageManagerInstallsThroughTheProxyWithTheNodeSet(t *testing.T) {
	ci := os.Getenv("CI") != ""
	if !ci && os.Getenv("CIRAK_NET_TESTS") != "1" {
		t.Skip("a real install needs the registries: CI runs it, and CIRAK_NET_TESTS=1 here")
	}
	need := func(name string) string {
		p, err := exec.LookPath(name)
		if err != nil {
			if ci {
				t.Fatalf("%s is not installed on this CI runner: the package managers would go unpinned", name)
			}
			t.Skip(name + " is not installed")
		}
		return p
	}
	node := need("node")
	need("corepack")
	out, _ := exec.Command(node, "--version").Output()
	if !nodeSupportsEnvProxy(string(out)) {
		t.Skipf("node %s does not read NODE_USE_ENV_PROXY (22.21+, 24.5+); the image's Node 22.24 and 24.24 do", strings.TrimSpace(string(out)))
	}
	t.Logf("node %s", strings.TrimSpace(string(out)))
	yarn1Lock := "# yarn lockfile v1\n\n\nis-number@7.0.0:\n  version \"7.0.0\"\n  resolved \"https://registry.yarnpkg.com/is-number/-/is-number-7.0.0.tgz#7535345b896734d5f80c4d06c50955527a14f12b\"\n" +
		"  integrity sha512-41Cifkg6e8TylSpdtTpeLVMqvSBEVzTttHvERD741+pnZ8ANv0004MRL43QKPDlK9cGvNp6NZWZUBlbGXYxxng==\n"
	for _, c := range []struct {
		name, pm, lock, cmd, done string
	}{
		{"yarn 1", "yarn@1.22.22", "", "yarn install", "node_modules/is-number/package.json"},
		{"yarn 1, a lock file of registry.yarnpkg.com", "yarn@1.22.22", yarn1Lock, "yarn install --frozen-lockfile", "node_modules/is-number/package.json"},
		{"yarn 4", "yarn@4.6.0", "", "yarn install", ".pnp.cjs"},
		{"pnpm", "pnpm@9.15.4", "", "pnpm install", "node_modules/is-number/package.json"},
		{"npm", "", "", "npm install --no-audit --no-fund", "node_modules/is-number/package.json"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, proxy := startPMProxy(t)
			dir := t.TempDir()
			wd := filepath.Join(dir, "repo")
			os.MkdirAll(wd, 0o700)
			pkg := `{"name":"x","version":"1.0.0","private":true,"dependencies":{"is-number":"7.0.0"}`
			if c.pm != "" {
				pkg += `,"packageManager":"` + c.pm + `"`
			}
			os.WriteFile(filepath.Join(wd, "package.json"), []byte(pkg+"}\n"), 0o600)
			if c.lock != "" {
				os.WriteFile(filepath.Join(wd, "yarn.lock"), []byte(c.lock), 0o600)
			}
			script := "set -e\ncorepack enable --install-directory \"$HOME/bin\"\n" + c.cmd + "\n"
			cmd := exec.Command("/bin/sh", "-c", script)
			cmd.Dir, cmd.Env = wd, workspaceNodeEnv(t, dir, proxy)
			b, err := cmd.CombinedOutput()
			asked, refused := p.hosts()
			if err != nil || len(refused) > 0 || strings.Contains(string(b), "DIRECT ") {
				tail := string(b)
				if len(tail) > 3000 {
					tail = tail[len(tail)-3000:]
				}
				t.Fatalf("%v; asked %v, refused %v\n%s", err, asked, refused, tail)
			}
			if _, err := os.Stat(filepath.Join(wd, c.done)); err != nil {
				t.Errorf("nothing installed (%s): %v", c.done, err)
			}
			t.Logf("hosts asked: %v", asked)
		})
	}
}
