package toolinstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Bases are the vendors' addresses. Production uses the defaults; a test gives its own.
type Bases struct{ Adoptium, Node, Go, GitHub string }

var prodBases = Bases{Adoptium: "https://api.adoptium.net", Node: "https://nodejs.org", Go: "https://go.dev", GitHub: "https://github.com"}

// ProductionHosts are the hosts each tool's fetch uses in production: the vendor's own address and the hosts its downloads redirect to (read off the redirect chains with
// `curl -IL` on 2026-12-25, ADR-038 A11 section 5). Each tool's list is inside the egress set SetFor names.
func ProductionHosts() map[string][]string {
	return map[string][]string{
		"go":     {"go.dev", "dl.google.com"},
		"node":   {"nodejs.org"},
		"java":   {"api.adoptium.net", "github.com", "release-assets.githubusercontent.com"},
		"python": {"github.com", "release-assets.githubusercontent.com"},
	}
}

// SetFor is the named egress set (internal/workspace/egresssets.go) an operator adds to a template so that the tool's version can be fetched.
func SetFor(tool string) string {
	switch tool {
	case "go", "node", "java", "python":
		return tool + "-versions"
	}
	return ""
}

var (
	errUnknown = errors.New("the vendor lists no such version")
	errHash    = errors.New("the download does not match the hash the vendor publishes")
	errTooBig  = errors.New("the download is over the size bound")
	errNotHTTP = errors.New("an address that is not https")
	errHost    = errors.New("an address that is not one of the vendor's own hosts")
	errStatus  = errors.New("the vendor or the egress proxy answered with an error status")
	hexSHA256  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	javaVer    = regexp.MustCompile(`^[0-9][0-9.+]{0,30}$`)
	pbsTag     = regexp.MustCompile(`^[0-9]{8}$`)
)

// artifact is what a vendor says about one build: its version, where it is, and the sha256 the vendor publishes for it.
type artifact struct{ version, url, sha256 string }

func nums(v string) []int {
	var out []int
	for _, p := range strings.Split(v, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	return out
}

// cmpVer compares two dotted numbers; a missing part is zero.
func cmpVer(a, b string) int {
	x, y := nums(a), nums(b)
	for i := 0; i < len(x) || i < len(y); i++ {
		var p, q int
		if i < len(x) {
			p = x[i]
		}
		if i < len(y) {
			q = y[i]
		}
		if p != q {
			if p < q {
				return -1
			}
			return 1
		}
	}
	return 0
}

// hasPrefix reports whether version v starts with the parts of want ("22.11.0" and "22" are 22; "22.11" is not 22.24.0).
func hasPrefix(v, want string) bool {
	x, w := nums(v), nums(want)
	if len(w) == 0 || len(x) < len(w) {
		return false
	}
	for i := range w {
		if x[i] != w[i] {
			return false
		}
	}
	return true
}

// highest is the greatest of the versions that start with want.
func highest(versions []string, want string) string {
	best := ""
	for _, v := range versions {
		if hasPrefix(v, want) && (best == "" || cmpVer(v, best) > 0) {
			best = v
		}
	}
	return best
}

// fetcher is one tool's access to the network: https only (a redirect too), and only the hosts of that tool's own list (ProductionHosts in production), whatever a vendor's JSON or a
// redirect says. The egress proxy is a second bound beside it, not the first.
type fetcher struct {
	o     Options
	tool  string
	hosts []string
	c     *http.Client
}

func newFetcher(o Options, tool string) *fetcher {
	f := &fetcher{o: o, tool: tool, hosts: ProductionHosts()[tool]}
	if h, ok := o.Hosts[tool]; ok {
		f.hosts = h
	}
	cc := *o.Client
	cc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errNotHTTP
		}
		return f.check(req.URL.String())
	}
	f.c = &cc
	return f
}

func (f *fetcher) check(u string) error {
	pu, err := url.Parse(u)
	if err != nil || (!f.o.AllowHTTP && pu.Scheme != "https") || (pu.Scheme != "https" && pu.Scheme != "http") {
		return errNotHTTP
	}
	for _, h := range f.hosts {
		if pu.Hostname() == h {
			return nil
		}
	}
	return errHost
}

// get reads a small vendor document (at most 32 MiB). A 404 is "the vendor lists no such version"; any other status is an error of its own.
func (f *fetcher) get(ctx context.Context, u string) ([]byte, error) {
	if err := f.check(u); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := f.c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errUnknown
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: %s answered %d", errStatus, req.URL.Host, resp.StatusCode)
	}
	return readAll(resp.Body, 32<<20)
}

func (f *fetcher) resolve(ctx context.Context, w Want) (artifact, error) {
	b, arch := f.o.Bases, f.o.Arch
	switch w.Tool {
	case "node":
		return f.node(ctx, w.Version, b.Node, map[string]string{"arm64": "arm64", "amd64": "x64"}[arch])
	case "go":
		return f.golang(ctx, w.Version, b.Go, arch)
	case "java":
		return f.java(ctx, w.Version, b.Adoptium, map[string]string{"arm64": "aarch64", "amd64": "x64"}[arch])
	case "python":
		return f.python(ctx, w.Version, b.GitHub, map[string]string{"arm64": "aarch64", "amd64": "x86_64"}[arch])
	}
	return artifact{}, errUnknown
}

func (f *fetcher) node(ctx context.Context, want, base, arch string) (artifact, error) {
	if arch == "" {
		return artifact{}, errUnknown
	}
	ver := want
	if len(nums(want)) != 3 { // a major or a major.minor: the newest of that line, from the vendor's index
		b, err := f.get(ctx, base+"/dist/index.json")
		if err != nil {
			return artifact{}, err
		}
		var idx []struct{ Version string }
		if json.Unmarshal(b, &idx) != nil {
			return artifact{}, errUnknown
		}
		var all []string
		for _, e := range idx {
			all = append(all, strings.TrimPrefix(e.Version, "v"))
		}
		if ver = highest(all, want); ver == "" {
			return artifact{}, errUnknown
		}
	}
	sums, err := f.get(ctx, base+"/dist/v"+ver+"/SHASUMS256.txt")
	if err != nil {
		return artifact{}, err
	}
	name := "node-v" + ver + "-linux-" + arch + ".tar.gz"
	for _, line := range strings.Split(string(sums), "\n") {
		if h, n, ok := strings.Cut(strings.TrimSpace(line), "  "); ok && n == name && hexSHA256.MatchString(h) {
			return artifact{ver, base + "/dist/v" + ver + "/" + name, h}, nil
		}
	}
	return artifact{}, errUnknown
}

func (f *fetcher) golang(ctx context.Context, want, base, arch string) (artifact, error) {
	b, err := f.get(ctx, base+"/dl/?mode=json&include=all")
	if err != nil {
		return artifact{}, err
	}
	var rel []struct {
		Version string
		Stable  bool
		Files   []struct{ Filename, OS, Arch, Sha256, Kind string }
	}
	if json.Unmarshal(b, &rel) != nil {
		return artifact{}, errUnknown
	}
	var stable []string
	for _, r := range rel {
		if r.Stable && strings.HasPrefix(r.Version, "go") {
			stable = append(stable, strings.TrimPrefix(r.Version, "go"))
		}
	}
	ver := highest(stable, want)
	if ver == "" {
		return artifact{}, errUnknown
	}
	for _, r := range rel {
		if r.Version != "go"+ver {
			continue
		}
		for _, file := range r.Files {
			if file.OS == "linux" && file.Arch == arch && file.Kind == "archive" && strings.HasSuffix(file.Filename, ".tar.gz") && hexSHA256.MatchString(file.Sha256) && !strings.Contains(file.Filename, "/") {
				return artifact{ver, base + "/dl/" + file.Filename, file.Sha256}, nil
			}
		}
	}
	return artifact{}, errUnknown
}

func (f *fetcher) java(ctx context.Context, want, base, arch string) (artifact, error) {
	major := strings.SplitN(want, ".", 2)[0]
	if arch == "" || len(major) > 3 {
		return artifact{}, errUnknown
	}
	b, err := f.get(ctx, base+"/v3/assets/latest/"+major+"/hotspot?architecture="+arch+"&image_type=jdk&os=linux&vendor=eclipse")
	if err != nil {
		return artifact{}, err
	}
	var as []struct {
		ReleaseName string `json:"release_name"`
		Binary      struct {
			Package struct{ Checksum, Link string }
		}
	}
	if json.Unmarshal(b, &as) != nil {
		return artifact{}, errUnknown
	}
	for _, a := range as {
		v := strings.TrimPrefix(a.ReleaseName, "jdk-")
		if p := a.Binary.Package; hasPrefix(strings.SplitN(v, "+", 2)[0], major) && javaVer.MatchString(v) && hexSHA256.MatchString(p.Checksum) && strings.HasSuffix(p.Link, ".tar.gz") {
			return artifact{v, p.Link, p.Checksum}, nil
		}
	}
	return artifact{}, errUnknown
}

func (f *fetcher) python(ctx context.Context, want, base, arch string) (artifact, error) {
	if arch == "" {
		return artifact{}, errUnknown
	}
	// the newest release's tag is the last part of the address `releases/latest` redirects to; the redirect is read, not followed
	c := *f.c
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	u := base + "/astral-sh/python-build-standalone/releases/latest"
	if err := f.check(u); err != nil {
		return artifact{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return artifact{}, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return artifact{}, err
	}
	resp.Body.Close()
	loc, err := resp.Location()
	if err != nil {
		return artifact{}, errUnknown
	}
	tag := loc.Path[strings.LastIndex(loc.Path, "/")+1:]
	if !pbsTag.MatchString(tag) {
		return artifact{}, errUnknown
	}
	dl := base + "/astral-sh/python-build-standalone/releases/download/" + tag + "/"
	sums, err := f.get(ctx, dl+"SHA256SUMS")
	if err != nil {
		return artifact{}, err
	}
	re := regexp.MustCompile(`^cpython-([0-9]+\.[0-9]+\.[0-9]+)\+` + tag + `-` + arch + `-unknown-linux-gnu-install_only\.tar\.gz$`)
	byVer := map[string]string{}
	var vers []string
	for _, line := range strings.Split(string(sums), "\n") {
		if h, n, ok := strings.Cut(strings.TrimSpace(line), "  "); ok && hexSHA256.MatchString(h) {
			if m := re.FindStringSubmatch(n); m != nil {
				byVer[m[1]] = h + " " + n
				vers = append(vers, m[1])
			}
		}
	}
	sort.Strings(vers)
	ver := highest(vers, want)
	if ver == "" {
		return artifact{}, errUnknown
	}
	h, n, _ := strings.Cut(byVer[ver], " ")
	return artifact{ver, dl + url.PathEscape(n), h}, nil
}
