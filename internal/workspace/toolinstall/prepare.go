package toolinstall

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// The closed words of a Problem's Reason.
const (
	ReasonNoNetwork      = "no_network"      // the vendor could not be reached (the egress proxy refused the host, or there is no route)
	ReasonUnknownVersion = "unknown_version" // the vendor lists no such version
	ReasonBadHash        = "bad_hash"        // the download is not what the vendor's published hash says: nothing was unpacked
	ReasonTooBig         = "too_big"
	ReasonBadArchive     = "bad_archive"
	ReasonTimeout        = "timeout"
	ReasonNoToolsDir     = "no_tools_dir"
	ReasonNotHTTPS       = "not_https"
	ReasonHostNotAllowed = "host_not_allowed" // an address (a vendor link, a redirect) outside the tool's own hosts
	ReasonOther          = "failed"
)

const (
	// DefaultTimeout and DefaultMaxBytes are D125's bounds: ten minutes for the whole preparation, 600 MB for one download.
	DefaultTimeout        = 10 * time.Minute
	DefaultMaxBytes int64 = 600 << 20
	markerName            = ".cirak-ok"
)

// Options is the installer's world. In the container ToolsDir is CIRAK_TOOLS_DIR and ImageDirs is /opt/toolchains; tests give their own.
type Options struct {
	ToolsDir  string              // the kept directory (HOME-CACHE, D124): the only place written
	ImageDirs []string            // what the image carries: <dir>/temurin/<major>, <dir>/node/<major>, <dir>/go
	ImageRoot string              // "/" in the container: where usr/lib/python3.* is looked for; empty means the image has no Python to look at
	Arch      string              // arm64 or amd64; empty means this process's own
	Client    *http.Client        // nil means a client that uses the egress proxy named in Env
	Env       []string            // the process environment the proxy is read from (HTTPS_PROXY)
	Bases     Bases               // zero means the vendors' own addresses
	AllowHTTP bool                // tests only
	Hosts     map[string][]string // tests only: the hosts each tool may use; nil means ProductionHosts()
	MaxBytes  int64               // zero means DefaultMaxBytes
	Timeout   time.Duration
}

// Item is one toolchain: Version is the vendor's build (empty for what the image has), Dir where it is.
type Item struct {
	Tool    string `json:"tool"`
	Want    string `json:"want"`
	Version string `json:"version,omitempty"`
	Dir     string `json:"dir"`
}

// Problem is one toolchain that was not made available, with a closed Reason and one sentence for the person.
type Problem struct {
	Tool   string `json:"tool"`
	Want   string `json:"want"`
	Reason string `json:"reason"`
	Say    string `json:"say"`
}

// Result is what Prepare did: what was already there (the image's or kept from an earlier start), what it installed, what it could not, and what it saw and did not use.
type Result struct {
	Present   []Item    `json:"present"`
	Installed []Item    `json:"installed"`
	Problems  []Problem `json:"problems"`
	Notes     []Note    `json:"notes"`
}

// JSON is the result as one line, every list an array (never null).
func (r Result) JSON() []byte {
	if r.Present == nil {
		r.Present = []Item{}
	}
	if r.Installed == nil {
		r.Installed = []Item{}
	}
	if r.Problems == nil {
		r.Problems = []Problem{}
	}
	if r.Notes == nil {
		r.Notes = []Note{}
	}
	b, _ := json.Marshal(r)
	return b
}

var label = map[string]string{"go": "Go", "node": "Node", "java": "Java", "python": "Python"}

// Prepare reads the repository's version files and, for each version the image and the kept directory do not have, fetches it. It never returns an error: a failure is a Problem and the
// workspace opens anyway. A start that finds everything present makes no request.
func Prepare(ctx context.Context, repo string, o Options) Result {
	wants, notes := Detect(repo)
	for _, w := range wants {
		if m := strings.SplitN(w.Version, ".", 2); w.Tool == "java" && len(m) == 2 {
			notes = append(notes, Note{w.Source, w.Source + " names Java " + w.Version + ": the update number is not honoured, the vendor's newest " + m[0] + " is used"})
		}
	}
	res := Result{Notes: notes}
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultMaxBytes
	}
	if o.Arch == "" {
		o.Arch = runtime.GOARCH
	}
	if o.Bases == (Bases{}) {
		o.Bases = prodBases
	}
	if o.Client == nil {
		o.Client = proxyClient(o.Env)
	}
	ctx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()
	var need []Want
	for _, w := range wants {
		if it, ok := presentInImage(w, o); ok {
			res.Present = append(res.Present, it)
		} else if it, ok := kept(w, o.ToolsDir); ok {
			res.Present = append(res.Present, it)
		} else {
			need = append(need, w)
		}
	}
	if len(need) == 0 {
		return res
	}
	if fi, err := os.Lstat(o.ToolsDir); o.ToolsDir == "" || err != nil || !fi.IsDir() {
		for _, w := range need {
			res.Problems = append(res.Problems, problem(w, ReasonNoToolsDir, o))
		}
		return res
	}
	unlock, err := lock(ctx, o.ToolsDir)
	if err != nil {
		for _, w := range need {
			res.Problems = append(res.Problems, problem(w, classify(ctx, err), o))
		}
		return res
	}
	defer unlock()
	// what a crash left in the download and unpack directories (up to 600 MB each) is removed now that this process alone holds the lock
	_ = os.RemoveAll(filepath.Join(o.ToolsDir, ".dl"))
	_ = os.RemoveAll(filepath.Join(o.ToolsDir, ".tmp"))
	for _, w := range need {
		if it, ok := kept(w, o.ToolsDir); ok { // another start installed it while this one waited for the lock
			res.Present = append(res.Present, it)
			continue
		}
		it, err := newFetcher(o, w.Tool).install(ctx, w)
		if err != nil {
			res.Problems = append(res.Problems, problem(w, classify(ctx, err), o))
			continue
		}
		res.Installed = append(res.Installed, it)
	}
	return res
}

// proxyClient is an HTTP client whose only route is the egress proxy the environment names (HTTPS_PROXY); without one it has the system's own route.
func proxyClient(env []string) *http.Client {
	tr := &http.Transport{TLSHandshakeTimeout: 30 * time.Second, ResponseHeaderTimeout: 60 * time.Second, DialContext: (&net.Dialer{Timeout: 30 * time.Second}).DialContext}
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "HTTPS_PROXY="); ok && v != "" {
			if u, err := parseProxy(v); err == nil {
				tr.Proxy = http.ProxyURL(u)
			}
		}
	}
	return &http.Client{Transport: tr}
}

func lock(ctx context.Context, dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func readAll(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err == nil && int64(len(b)) > max {
		err = errTooBig
	}
	return b, err
}

// presentInImage: does the image already have what the repository names? Java and Node by major (a newer update of the same major is the same line), Go by "at least", Python by
// major.minor. The image's own layout is /opt/toolchains/{temurin/<major>,node/<major>,go}.
func presentInImage(w Want, o Options) (Item, bool) {
	major := strings.SplitN(w.Version, ".", 2)[0]
	for _, d := range o.ImageDirs {
		switch w.Tool {
		case "java":
			if isFile(filepath.Join(d, "temurin", major, "bin", "java")) {
				return Item{w.Tool, w.Version, "", filepath.Join(d, "temurin", major)}, true
			}
		case "node":
			if isFile(filepath.Join(d, "node", major, "bin", "node")) {
				return Item{w.Tool, w.Version, "", filepath.Join(d, "node", major)}, true
			}
		case "go":
			b, err := os.ReadFile(filepath.Join(d, "go", "VERSION"))
			if v, ok := strings.CutPrefix(strings.SplitN(string(b), "\n", 2)[0], "go"); err == nil && ok && cmpVer(v, w.Version) >= 0 {
				return Item{w.Tool, w.Version, "", filepath.Join(d, "go")}, true
			}
		}
	}
	if w.Tool == "python" && o.ImageRoot != "" {
		ents, _ := os.ReadDir(filepath.Join(o.ImageRoot, "usr/lib"))
		for _, e := range ents {
			if v, ok := strings.CutPrefix(e.Name(), "python"); ok && e.IsDir() && versionShape.MatchString(v) && hasPrefix(v, majorMinor(w.Version)) {
				return Item{w.Tool, w.Version, "", filepath.Join(o.ImageRoot, "usr/lib", e.Name())}, true
			}
		}
	}
	return Item{}, false
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// kept: a toolchain an earlier start installed into the tools directory (the marker is written last, so a half-unpacked directory is never taken).
func kept(w Want, tools string) (Item, bool) {
	if tools == "" {
		return Item{}, false
	}
	ents, _ := os.ReadDir(filepath.Join(tools, w.Tool))
	want := w.Version
	if w.Tool == "java" { // the vendor's newest of the major is what is installed (A11 section 9): an update number never asks for another download
		want = strings.SplitN(want, ".", 2)[0]
	}
	best := ""
	for _, e := range ents {
		v := strings.ReplaceAll(e.Name(), "_", "+")
		if !e.IsDir() || !isFile(filepath.Join(tools, w.Tool, e.Name(), markerName)) {
			continue
		}
		base := strings.SplitN(v, "+", 2)[0]
		if (w.Tool == "go" && cmpVer(base, w.Version) >= 0) || (w.Tool != "go" && hasPrefix(base, want)) {
			if best == "" || cmpVer(base, strings.SplitN(best, "+", 2)[0]) > 0 {
				best = v
			}
		}
	}
	if best == "" {
		return Item{}, false
	}
	return Item{w.Tool, w.Version, best, filepath.Join(tools, w.Tool, strings.ReplaceAll(best, "+", "_"))}, true
}

func (f *fetcher) install(ctx context.Context, w Want) (Item, error) {
	art, err := f.resolve(ctx, w)
	if err != nil {
		return Item{}, err
	}
	dl, tmp := filepath.Join(f.o.ToolsDir, ".dl"), filepath.Join(f.o.ToolsDir, ".tmp")
	for _, d := range []string{dl, tmp} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return Item{}, err
		}
	}
	id := make([]byte, 6)
	_, _ = rand.Read(id)
	name := hex.EncodeToString(id)
	file, work := filepath.Join(dl, name), filepath.Join(tmp, name)
	defer os.Remove(file)
	defer os.RemoveAll(work)
	if err := f.download(ctx, art, file); err != nil {
		return Item{}, err
	}
	if err := os.Mkdir(work, 0o755); err != nil {
		return Item{}, err
	}
	if err := unpackTarGz(file, work, 1); err != nil {
		return Item{}, err
	}
	if err := os.WriteFile(filepath.Join(work, markerName), []byte(art.version+"\n"), 0o644); err != nil {
		return Item{}, err
	}
	final := filepath.Join(f.o.ToolsDir, w.Tool, strings.ReplaceAll(art.version, "+", "_"))
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		return Item{}, err
	}
	if err := os.RemoveAll(final); err != nil { // a directory with no marker is what a crash left: it is replaced, never taken
		return Item{}, err
	}
	if err := os.Rename(work, final); err != nil {
		return Item{}, err
	}
	return Item{w.Tool, w.Version, art.version, final}, nil
}

// download fetches art.url into file, at most MaxBytes, and keeps it only when its sha256 is the one the vendor published; otherwise nothing of it stays.
func (f *fetcher) download(ctx context.Context, art artifact, file string) error {
	if err := f.check(art.url); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, art.url, nil)
	if err != nil {
		return err
	}
	resp, err := f.c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errUnknown
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: %s answered %d", errStatus, req.URL.Host, resp.StatusCode)
	}
	if resp.ContentLength > f.o.MaxBytes {
		return errTooBig
	}
	out, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(resp.Body, f.o.MaxBytes+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n > f.o.MaxBytes {
		return errTooBig
	}
	if hex.EncodeToString(h.Sum(nil)) != art.sha256 {
		return errHash
	}
	return nil
}

func classify(ctx context.Context, err error) string {
	var ne net.Error
	switch {
	case errors.Is(err, errUnknown):
		return ReasonUnknownVersion
	case errors.Is(err, errHash):
		return ReasonBadHash
	case errors.Is(err, errTooBig):
		return ReasonTooBig
	case errors.Is(err, errArchive):
		return ReasonBadArchive
	case errors.Is(err, errHost):
		return ReasonHostNotAllowed
	case errors.Is(err, errNotHTTP):
		return ReasonNotHTTPS
	case ctx.Err() == context.DeadlineExceeded || (errors.As(err, &ne) && ne.Timeout()):
		return ReasonTimeout
	}
	var ue *url.Error
	if errors.Is(err, errStatus) || errors.As(err, &ue) || errors.As(err, &ne) {
		return ReasonNoNetwork
	}
	return ReasonOther
}

// problem is the closed word and the one sentence for the person: what was not installed, why, and which egress set to add when the reason is the network.
func problem(w Want, reason string, o Options) Problem {
	what := fmt.Sprintf("%s %s (named by %s) was not installed: ", label[w.Tool], w.Version, w.Source)
	var why string
	switch reason {
	case ReasonNoNetwork:
		why = fmt.Sprintf("its vendor could not be reached; add the egress set \"%s\" to the template", SetFor(w.Tool))
	case ReasonUnknownVersion:
		why = "its vendor lists no such version; check the version file"
	case ReasonBadHash:
		why = "the download did not match the hash its vendor publishes, so nothing was unpacked"
	case ReasonTooBig:
		why = fmt.Sprintf("the download is over %d MB", o.MaxBytes>>20)
	case ReasonTimeout:
		why = fmt.Sprintf("it took longer than %d minutes", int(o.Timeout/time.Minute))
	case ReasonNotHTTPS:
		why = "its address is not https"
	case ReasonHostNotAllowed:
		why = "its download address is not one of the vendor's own hosts"
	case ReasonNoToolsDir:
		why = "the workspace's kept directory is not there"
	case ReasonBadArchive:
		why = "the archive could not be unpacked safely"
	default:
		why = "the installer failed"
	}
	return Problem{Tool: w.Tool, Want: w.Version, Reason: reason, Say: what + why + "."}
}

func parseProxy(v string) (*url.URL, error) {
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("not a proxy address")
	}
	return u, nil
}

// majorMinor is the first two parts of a dotted version ("3.12.1" is "3.12", "3" is "3").
func majorMinor(v string) string {
	p := strings.Split(v, ".")
	return strings.Join(p[:min(2, len(p))], ".")
}
