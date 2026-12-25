package toolinstall

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A fake vendor world on a loopback port: the four endpoints of ADR-038 A11 section 3 with the shapes they have (checked against the live vendors on 2026-12-25).

type vendor struct {
	srv      *httptest.Server
	mu       sync.Mutex
	archives map[string][]byte // path -> body
	hits     atomic.Int64      // every request
	dl       atomic.Int64      // archive downloads
	badHash  bool
	hang     bool
	size     int64 // a Content-Length to claim for archives, 0 for the real one
	jdkMajor string
	tag      string // the python-build-standalone tag the latest release redirects to; empty means the real shape
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func toolTar(t *testing.T, top string, files ...string) []byte {
	es := []tarEntry{{name: top + "/", typ: tar.TypeDir, mode: 0o755}, {name: top + "/bin/", typ: tar.TypeDir, mode: 0o755}}
	for _, f := range files {
		es = append(es, tarEntry{name: top + "/bin/" + f, body: "#!/bin/sh\necho " + f + "\n", mode: 0o755})
	}
	return makeTarGz(t, es)
}

func newVendor(t *testing.T) *vendor {
	v := &vendor{archives: map[string][]byte{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		v.hits.Add(1)
		if v.hang {
			<-r.Context().Done()
			return
		}
		p := r.URL.Path
		if b, ok := v.archives[p]; ok {
			v.dl.Add(1)
			if v.size > 0 {
				w.Header().Set("Content-Length", fmt.Sprint(v.size))
			}
			_, _ = w.Write(b)
			return
		}
		switch {
		case p == "/dist/index.json":
			_, _ = fmt.Fprint(w, `[{"version":"v22.11.0","lts":"Jod"},{"version":"v22.24.0","lts":"Jod"},{"version":"v24.24.0","lts":"Krypton"},{"version":"v23.0.0","lts":false}]`)
		case strings.HasPrefix(p, "/dist/v") && strings.HasSuffix(p, "/SHASUMS256.txt"):
			ver := strings.TrimSuffix(strings.TrimPrefix(p, "/dist/"), "/SHASUMS256.txt") // v22.11.0
			name := fmt.Sprintf("node-%s-linux-arm64.tar.gz", ver)
			b, ok := v.archives["/dist/"+ver+"/"+name]
			if !ok {
				http.NotFound(w, r)
				return
			}
			h := sum(b)
			if v.badHash {
				h = strings.Repeat("0", 64)
			}
			_, _ = fmt.Fprintf(w, "%s  %s\n%s  node-%s-linux-x64.tar.gz\n", h, name, strings.Repeat("1", 64), ver)
		case p == "/dl/" && r.URL.Query().Get("mode") == "json":
			b := v.archives["/dl/go1.25.3.linux-arm64.tar.gz"]
			h := sum(b)
			if v.badHash {
				h = strings.Repeat("0", 64)
			}
			_, _ = fmt.Fprintf(w, `[{"version":"go1.28rc1","stable":false,"files":[{"filename":"go1.28rc1.linux-arm64.tar.gz","os":"linux","arch":"arm64","sha256":"%s","size":1,"kind":"archive"}]},`+
				`{"version":"go1.25.3","stable":true,"files":[{"filename":"go1.25.3.linux-amd64.tar.gz","os":"linux","arch":"amd64","sha256":"%s","size":1,"kind":"archive"},{"filename":"go1.25.3.linux-arm64.tar.gz","os":"linux","arch":"arm64","sha256":"%s","size":%d,"kind":"archive"}]}]`,
				strings.Repeat("2", 64), strings.Repeat("3", 64), h, len(b))
		case strings.HasPrefix(p, "/v3/assets/latest/"):
			major := strings.Split(strings.TrimPrefix(p, "/v3/assets/latest/"), "/")[0]
			b, ok := v.archives["/jdk-"+major+".tar.gz"]
			if !ok {
				_, _ = fmt.Fprint(w, `[]`)
				return
			}
			h := sum(b)
			if v.badHash {
				h = strings.Repeat("0", 64)
			}
			_, _ = fmt.Fprintf(w, `[{"release_name":"jdk-%s.0.13.1+2","version":{"major":%s},"binary":{"image_type":"jdk","package":{"checksum":"%s","link":"%s/jdk-%s.tar.gz","name":"x.tar.gz","size":%d}}}]`,
				major, major, h, v.srv.URL, major, len(b))
		case p == "/astral-sh/python-build-standalone/releases/latest":
			tag := "20261215"
			if v.tag != "" {
				tag = v.tag
			}
			http.Redirect(w, r, "/astral-sh/python-build-standalone/releases/tag/"+tag, http.StatusFound)
		case strings.HasPrefix(p, "/astral-sh/python-build-standalone/releases/download/") && strings.HasSuffix(p, "/SHA256SUMS"):
			b := v.archives["/astral-sh/python-build-standalone/releases/download/20261215/cpython-3.12.16+20261215-aarch64-unknown-linux-gnu-install_only.tar.gz"]
			h := sum(b)
			if v.badHash {
				h = strings.Repeat("0", 64)
			}
			tag := strings.Split(strings.TrimPrefix(p, "/astral-sh/python-build-standalone/releases/download/"), "/")[0]
			_, _ = fmt.Fprintf(w, "%s  cpython-3.12.16+%s-aarch64-unknown-linux-gnu-install_only.tar.gz\n%s  cpython-3.12.16+%s-x86_64-unknown-linux-gnu-install_only.tar.gz\n%s  cpython-3.13.9+%s-aarch64-unknown-linux-gnu-install_only.tar.gz\n",
				h, tag, strings.Repeat("4", 64), tag, strings.Repeat("5", 64), tag)
		default:
			http.NotFound(w, r)
		}
	})
	v.srv = httptest.NewServer(mux)
	t.Cleanup(v.srv.Close)
	v.archives["/dist/v22.11.0/node-v22.11.0-linux-arm64.tar.gz"] = toolTar(t, "node-v22.11.0-linux-arm64", "node", "npm", "corepack")
	v.archives["/dist/v22.24.0/node-v22.24.0-linux-arm64.tar.gz"] = toolTar(t, "node-v22.24.0-linux-arm64", "node", "npm", "corepack")
	v.archives["/dl/go1.25.3.linux-arm64.tar.gz"] = toolTar(t, "go", "go", "gofmt")
	v.archives["/jdk-21.tar.gz"] = toolTar(t, "jdk-21.0.13+2", "java", "javac")
	v.archives["/jdk-17.tar.gz"] = toolTar(t, "jdk-17.0.21+2", "java", "javac")
	v.archives["/astral-sh/python-build-standalone/releases/download/20261215/cpython-3.12.16+20261215-aarch64-unknown-linux-gnu-install_only.tar.gz"] = toolTar(t, "python", "python3", "pip3")
	return v
}

type world struct {
	tools, image, root string
	v                  *vendor
}

func newWorld(t *testing.T) *world {
	w := &world{tools: t.TempDir(), image: t.TempDir(), root: t.TempDir(), v: newVendor(t)}
	put := func(p, body string) {
		full := filepath.Join(w.image, p)
		_ = os.MkdirAll(filepath.Dir(full), 0o755)
		_ = os.WriteFile(full, []byte(body), 0o755)
	}
	put("temurin/21/bin/java", "j")
	put("node/24/bin/node", "n")
	put("go/bin/go", "g")
	put("go/VERSION", "go1.27.5\ntime 2026-12-01T00:00:00Z\n")
	_ = os.MkdirAll(filepath.Join(w.root, "usr/lib/python3.13"), 0o755)
	return w
}

func (w *world) opts() Options {
	return Options{ToolsDir: w.tools, ImageDirs: []string{w.image}, ImageRoot: w.root, Arch: "arm64", AllowHTTP: true, Client: w.v.srv.Client(),
		Bases: Bases{Adoptium: w.v.srv.URL, Node: w.v.srv.URL, Go: w.v.srv.URL, GitHub: w.v.srv.URL}, Timeout: 20 * time.Second}
}

func (w *world) repo(t *testing.T, files map[string]string) string { return repoWith(t, files) }

func problemReasons(r Result) string {
	var s []string
	for _, p := range r.Problems {
		s = append(s, p.Tool+":"+p.Reason)
	}
	return strings.Join(s, " ")
}

func TestPrepareInstallsWhatTheImageLacksAndFetchesNothingTheSecondTime(t *testing.T) {
	w := newWorld(t)
	repo := w.repo(t, map[string]string{".nvmrc": "22.11.0\n", ".java-version": "17\n", "go.mod": "go 1.25\ntoolchain go1.25.3\n", ".python-version": "3.12\n"})
	// the image has Go 1.27.5 (which satisfies go 1.25.3), Java 21 and Node 24, and Python 3.13: Node 22.11.0, Java 17 and Python 3.12 are not there
	r := Prepare(context.Background(), repo, w.opts())
	if len(r.Problems) != 0 {
		t.Fatalf("problems: %+v", r.Problems)
	}
	got := map[string]string{}
	for _, it := range r.Installed {
		got[it.Tool] = it.Version
	}
	if got["node"] != "22.11.0" || got["java"] != "17.0.13.1+2" || got["python"] != "3.12.16" || len(got) != 3 {
		t.Errorf("installed: %+v", r.Installed)
	}
	if len(r.Present) != 1 || r.Present[0].Tool != "go" {
		t.Errorf("present: %+v", r.Present)
	}
	for _, p := range []string{"node/22.11.0/bin/node", "java/17.0.13.1_2/bin/java", "python/3.12.16/bin/python3"} {
		if _, err := os.Stat(filepath.Join(w.tools, p)); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(w.tools, "node/22.11.0", markerName)); err != nil {
		t.Errorf("no marker: %v", err)
	}
	// nothing is left of the download or the unpack
	for _, d := range []string{".dl", ".tmp"} {
		if ents, _ := os.ReadDir(filepath.Join(w.tools, d)); len(ents) != 0 {
			t.Errorf("%s holds %v", d, ents)
		}
	}
	// the second start: nothing is fetched, everything is present
	before := w.v.hits.Load()
	r2 := Prepare(context.Background(), repo, w.opts())
	if w.v.hits.Load() != before {
		t.Errorf("a second start made %d requests", w.v.hits.Load()-before)
	}
	if len(r2.Installed) != 0 || len(r2.Present) != 4 || len(r2.Problems) != 0 {
		t.Errorf("second: %+v", r2)
	}
}

func TestPrepareMakesNoRequestWhenTheImageHasTheVersion(t *testing.T) {
	w := newWorld(t)
	repo := w.repo(t, map[string]string{".nvmrc": "24\n", ".java-version": "21.0.2\n", "go.mod": "go 1.27\n", ".python-version": "3.13.1\n"})
	r := Prepare(context.Background(), repo, w.opts())
	if w.v.hits.Load() != 0 || len(r.Installed) != 0 || len(r.Present) != 4 || len(r.Problems) != 0 {
		t.Errorf("hits %d: %+v", w.v.hits.Load(), r)
	}
	// Go is a minimum: the image's 1.27.5 is not enough for go 1.28, and is for 1.26
	r = Prepare(context.Background(), w.repo(t, map[string]string{"go.mod": "go 1.28\n"}), w.opts())
	if len(r.Problems) != 1 || r.Problems[0].Reason != ReasonUnknownVersion {
		t.Errorf("go 1.28: %+v", r)
	}
}

func TestPrepareStopsAtAWrongHashAFalseSizeATimeoutAndAnUnreachableVendor(t *testing.T) {
	w := newWorld(t)
	repo := w.repo(t, map[string]string{".nvmrc": "22.11.0\n"})
	w.v.badHash = true
	r := Prepare(context.Background(), repo, w.opts())
	if problemReasons(r) != "node:bad_hash" || len(r.Installed) != 0 {
		t.Errorf("hash: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(w.tools, "node")); err == nil {
		t.Error("a download with a wrong hash was unpacked")
	}
	for _, d := range []string{".dl", ".tmp"} {
		if ents, _ := os.ReadDir(filepath.Join(w.tools, d)); len(ents) != 0 {
			t.Errorf("%s holds %v", d, ents)
		}
	}
	w.v.badHash = false
	w.v.size = 700 << 20
	o := w.opts()
	if r = Prepare(context.Background(), repo, o); problemReasons(r) != "node:too_big" {
		t.Errorf("size: %+v", r)
	}
	w.v.size = 0
	o.MaxBytes = 10
	if r = Prepare(context.Background(), repo, o); problemReasons(r) != "node:too_big" {
		t.Errorf("body over the bound: %+v", r)
	}
	w.v.hang = true
	o = w.opts()
	o.Timeout = 300 * time.Millisecond
	if r = Prepare(context.Background(), repo, o); problemReasons(r) != "node:timeout" {
		t.Errorf("timeout: %+v", r)
	}
	w.v.srv.Close()
	if r = Prepare(context.Background(), repo, w.opts()); problemReasons(r) != "node:no_network" || !strings.Contains(r.Problems[0].Say, "node-versions") {
		t.Errorf("no network: %+v", r)
	}
}

func TestPrepareSaysInOneSentenceWhatIsMissing(t *testing.T) {
	w := newWorld(t)
	r := Prepare(context.Background(), w.repo(t, map[string]string{".nvmrc": "22.99.0\n", ".java-version": "8\n"}), w.opts())
	if problemReasons(r) != "java:unknown_version node:unknown_version" {
		t.Fatalf("%+v", r)
	}
	for _, p := range r.Problems {
		if strings.Contains(p.Say, "\n") || !strings.Contains(p.Say, p.Want) || len(p.Say) > 300 {
			t.Errorf("say: %q", p.Say)
		}
	}
}

func TestPrepareRefusesAToolsDirectoryThatIsNotThere(t *testing.T) {
	w := newWorld(t)
	o := w.opts()
	o.ToolsDir = filepath.Join(w.tools, "missing")
	r := Prepare(context.Background(), w.repo(t, map[string]string{".nvmrc": "22.11.0\n"}), o)
	if problemReasons(r) != "node:no_tools_dir" {
		t.Errorf("%+v", r)
	}
	// an image that has the version needs no tools directory at all
	r = Prepare(context.Background(), w.repo(t, map[string]string{".nvmrc": "24\n"}), o)
	if len(r.Problems) != 0 || len(r.Present) != 1 {
		t.Errorf("%+v", r)
	}
}

func TestPrepareUsesHTTPSOnly(t *testing.T) {
	w := newWorld(t)
	o := w.opts()
	o.AllowHTTP = false
	r := Prepare(context.Background(), w.repo(t, map[string]string{".nvmrc": "22.11.0\n"}), o)
	if problemReasons(r) != "node:not_https" || w.v.hits.Load() != 0 {
		t.Errorf("hits %d: %+v", w.v.hits.Load(), r)
	}
}

func TestTwoPreparesAtOnceFetchTheArchiveOnce(t *testing.T) {
	w := newWorld(t)
	repo := w.repo(t, map[string]string{".nvmrc": "22.11.0\n"})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); Prepare(context.Background(), repo, w.opts()) }()
	}
	wg.Wait()
	if w.v.dl.Load() != 1 {
		t.Errorf("%d downloads of the archive", w.v.dl.Load())
	}
}

func TestEveryHostTheInstallerUsesIsInTheEgressSetOfItsTool(t *testing.T) {
	// the production bases and the redirect hosts, by tool, are what ProductionHosts says; each tool names the set an operator adds
	for tool, hosts := range ProductionHosts() {
		if SetFor(tool) == "" || len(hosts) == 0 {
			t.Errorf("%s: set %q hosts %v", tool, SetFor(tool), hosts)
		}
	}
	b, _ := json.Marshal(ProductionHosts())
	if !strings.Contains(string(b), "nodejs.org") || !strings.Contains(string(b), "api.adoptium.net") {
		t.Errorf("hosts: %s", b)
	}
}

// The production addresses are inside the host lists the egress sets are checked against.
func TestTheProductionAddressesAreInTheHostLists(t *testing.T) {
	in := func(tool, host string) bool {
		for _, h := range ProductionHosts()[tool] {
			if h == host {
				return true
			}
		}
		return false
	}
	for tool, base := range map[string]string{"node": prodBases.Node, "go": prodBases.Go, "java": prodBases.Adoptium, "python": prodBases.GitHub} {
		u, err := url.Parse(base)
		if err != nil || u.Scheme != "https" || !in(tool, u.Host) {
			t.Errorf("%s: %q (%v)", tool, base, err)
		}
	}
}

func TestPrepareTakesTheNewestOfALineAndReplacesWhatACrashLeft(t *testing.T) {
	w := newWorld(t)
	// a major alone: the newest of that line from the vendor's index (22.24.0, not 22.11.0)
	r := Prepare(context.Background(), w.repo(t, map[string]string{".nvmrc": "22\n"}), w.opts())
	if len(r.Installed) != 1 || r.Installed[0].Version != "22.24.0" {
		t.Fatalf("%+v", r)
	}
	// a directory with no marker (a crash between the unpack and the end) is not taken, and is replaced
	dir := filepath.Join(w.tools, "node", "22.11.0")
	_ = os.MkdirAll(filepath.Join(dir, "bin"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "bin", "stale"), []byte("half"), 0o644)
	r = Prepare(context.Background(), w.repo(t, map[string]string{".nvmrc": "22.11.0\n"}), w.opts())
	if len(r.Installed) != 1 || len(r.Problems) != 0 {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(filepath.Join(dir, "bin", "stale")); err == nil {
		t.Error("the half-unpacked directory was kept")
	}
	if _, err := os.Stat(filepath.Join(dir, markerName)); err != nil {
		t.Errorf("no marker: %v", err)
	}
}

func TestPrepareDoesNotTrustATagThatIsNotADate(t *testing.T) {
	w := newWorld(t)
	w.v.tag = "latest"
	w.v.archives["/astral-sh/python-build-standalone/releases/download/latest/cpython-3.12.16+latest-aarch64-unknown-linux-gnu-install_only.tar.gz"] = w.v.archives["/astral-sh/python-build-standalone/releases/download/20261215/cpython-3.12.16+20261215-aarch64-unknown-linux-gnu-install_only.tar.gz"]
	r := Prepare(context.Background(), w.repo(t, map[string]string{".python-version": "3.12\n"}), w.opts())
	if problemReasons(r) != "python:unknown_version" {
		t.Errorf("%+v", r)
	}
}
