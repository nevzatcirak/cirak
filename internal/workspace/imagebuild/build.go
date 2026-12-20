package imagebuild

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// Builder runs the build step. Dial opens a connection to the rootless daemon's socket (the caller's dialer is where the peer check of the provider goes; nothing here
// reaches any other address). Cache may be nil (no reuse). WorkDir is a private absolute directory of the build user in which each build makes its context copy.
type Builder struct {
	Dial    func(context.Context) (net.Conn, error)
	Cache   *Cache
	WorkDir string
}

// Request is one build. SourceDir is the repository at the workspace's commit; Resolution is the resolver's decision (workspace.ResolveToolchain); Protected are the
// paths the Bridge never lets into a context.
type Request struct {
	SourceDir  string
	Resolution workspace.Resolution
	Limits     Limits
	Egress     EgressPolicy
	Protected  []string
}

// Result is what a build recorded.
type Result struct {
	Digest        string   // the image ID the daemon reported and an inspect confirmed: sha256:<64 hex>
	Key           string   // the cache key
	ContextDigest string   // the digest of the copied context
	Cached        bool     // the image came from the cache (no build call)
	Omitted       []string // paths left out of the context
	Residuals     []string // what the build follows once and a digest then fixes (a tag-only base image)
	Hosts         []string // the registry hosts the build named, all inside the policy
}

func validWorkDir(d string) error {
	if !filepath.IsAbs(d) || filepath.Clean(d) != d {
		return fmt.Errorf("%w: the work directory is not an absolute clean path", ErrContext)
	}
	fi, err := os.Lstat(d)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: the work directory is not a plain directory", ErrContext)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%w: the work directory is reachable by others", ErrContext)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("%w: the work directory is not the build user's", ErrContext)
	}
	return nil
}

// Build runs ADR-038 A1 3.2 for one resolution: validate, copy the context, check the egress policy against what the Dockerfile names, consult the cache, build, record the
// digest. Only a devcontainer resolution with a Dockerfile builds; a preset, a detection, the polyglot image and the untrusted rule have nothing to build here (their
// images are the operator's, by digest).
func (b *Builder) Build(ctx context.Context, r Request) (Result, error) {
	var res Result
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if b == nil || b.Dial == nil {
		return res, fmt.Errorf("%w: no way to reach the daemon", ErrDaemon)
	}
	if err := r.Limits.Validate(); err != nil {
		return res, err
	}
	rs := r.Resolution
	if rs.Source != workspace.SourceDevcontainer || rs.DockerfilePath == "" {
		return res, fmt.Errorf("%w: only a devcontainer Dockerfile is built here", ErrNothingToBuild)
	}
	if !validRelPath(rs.DockerfilePath) {
		return res, fmt.Errorf("%w: the Dockerfile path is not a clean relative path", ErrContext)
	}
	if !reKey.MatchString(rs.InputHash) {
		return res, fmt.Errorf("%w: the resolution has no input hash", ErrContext)
	}
	if err := validWorkDir(b.WorkDir); err != nil {
		return res, err
	}
	tmp, err := os.MkdirTemp(b.WorkDir, "ctx-")
	if err != nil {
		return res, fmt.Errorf("%w: the work directory cannot be used", ErrContext)
	}
	defer os.RemoveAll(tmp)
	ctxDir := filepath.Join(tmp, "context")
	m, err := CopyContext(r.SourceDir, ctxDir, r.Protected, r.Limits)
	if err != nil {
		return res, err
	}
	res.Omitted, res.ContextDigest = m.Omitted, m.Digest

	// the Dockerfile that will be built is the one in the COPY, never re-read from the source
	var dockerfile []byte
	found := false
	for _, f := range m.Files {
		if f.Path == rs.DockerfilePath {
			found = true
			dockerfile, err = os.ReadFile(filepath.Join(ctxDir, filepath.FromSlash(f.Path)))
			if err != nil {
				return res, fmt.Errorf("%w: the Dockerfile cannot be read", ErrContext)
			}
		}
	}
	if !found {
		return res, fmt.Errorf("%w: the Dockerfile is not in the context", ErrContext)
	}
	extra := append([]string(nil), rs.Features...)
	if rs.Image != "" {
		extra = append(extra, rs.Image)
	}
	hosts, residuals, err := BaseHosts(dockerfile, extra)
	if err != nil {
		return res, err
	}
	if err := r.Egress.Check(hosts); err != nil {
		return res, err
	}
	res.Hosts, res.Residuals = hosts, residuals
	if len(rs.Features) > 0 {
		return res, ErrFeaturesNotBuilt
	}
	res.Key = CacheKey(rs.InputHash, m.Digest)
	cl := client{dial: b.Dial}

	if b.Cache != nil {
		if d, ok := b.Cache.Get(res.Key); ok {
			if id, _, err := inspect(ctx, cl, d); err == nil && id == d {
				res.Digest, res.Cached = d, true
				return res, nil
			}
			_ = b.Cache.Forget(res.Key) // the image is gone or not what was recorded: a miss
		}
	}

	bctx, cancel := context.WithTimeout(ctx, r.Limits.Timeout)
	defer cancel()
	id, err := runBuild(bctx, cl, ctxDir, m, rs.DockerfilePath, r.Limits, r.Egress)
	if err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		return res, err
	}
	got, size, err := inspect(ctx, cl, id)
	if err != nil {
		return res, err
	}
	if got != id {
		return res, fmt.Errorf("%w: the daemon answered for another image", ErrDigest)
	}
	if size < 0 {
		return res, fmt.Errorf("%w: the daemon reported no size", ErrDigest)
	}
	if size > r.Limits.MaxImageBytes {
		return res, fmt.Errorf("%w: %d bytes", ErrImageTooLarge, size)
	}
	if b.Cache != nil {
		if err := b.Cache.Put(res.Key, id); err != nil {
			return res, err
		}
	}
	res.Digest = id
	return res, nil
}

func buildQuery(dockerfile string, lim Limits, eg EgressPolicy) (string, error) {
	q := url.Values{}
	q.Set("dockerfile", dockerfile)
	q.Set("rm", "1")
	q.Set("forcerm", "1")
	q.Set("nocache", "1") // our cache decides reuse; a rebuild must be a rebuild
	q.Set("memory", strconv.FormatInt(lim.MemoryBytes, 10))
	q.Set("memswap", strconv.FormatInt(lim.MemoryBytes, 10)) // equal to memory: no swap
	q.Set("cpuperiod", "100000")
	q.Set("cpuquota", strconv.Itoa(lim.CPUMillis*100))
	q.Set("shmsize", strconv.FormatInt(lim.ShmBytes, 10))
	if eg.Proxy == "" {
		q.Set("networkmode", "none") // no proxy named: the build has no network
	} else {
		q.Set("networkmode", "default")
		ba, err := json.Marshal(map[string]string{"HTTP_PROXY": eg.Proxy, "HTTPS_PROXY": eg.Proxy})
		if err != nil {
			return "", err
		}
		q.Set("buildargs", string(ba))
	}
	return q.Encode(), nil
}

type streamMsg struct {
	Error *string         `json:"error"`
	Aux   json.RawMessage `json:"aux"`
}

// runBuild sends the context and reads the output stream (bounded). It returns the image ID the stream reported exactly once. The daemon's own text is read and dropped.
func runBuild(ctx context.Context, cl client, dir string, m Manifest, dockerfile string, lim Limits, eg EgressPolicy) (string, error) {
	q, err := buildQuery(dockerfile, lim, eg)
	if err != nil {
		return "", fmt.Errorf("%w: the query cannot be made", ErrDaemon)
	}
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(WriteTar(pw, dir, m)) }()
	defer pr.Close()
	resp, err := cl.do(ctx, http.MethodPost, "/build", q, pr)
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("%w: timed out or cancelled", ErrBuildFailed)
		}
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: the daemon answered %d", ErrDaemon, resp.StatusCode)
	}
	lr := &io.LimitedReader{R: resp.Body, N: lim.MaxOutputBytes + 1}
	dec := json.NewDecoder(lr)
	var ids []string
	for {
		var msg streamMsg
		err := dec.Decode(&msg)
		if lr.N <= 0 {
			return "", fmt.Errorf("%w: over %d bytes", ErrOutputLimit, lim.MaxOutputBytes)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if ctx.Err() != nil {
				return "", fmt.Errorf("%w: timed out or cancelled", ErrBuildFailed)
			}
			return "", fmt.Errorf("%w: the output is not understood", ErrBuildFailed)
		}
		if msg.Error != nil {
			return "", fmt.Errorf("%w: the daemon reported an error", ErrBuildFailed)
		}
		var aux struct {
			ID string `json:"ID"`
		}
		if len(msg.Aux) > 0 && json.Unmarshal(msg.Aux, &aux) == nil && aux.ID != "" {
			ids = append(ids, aux.ID)
		}
	}
	if len(ids) != 1 || !reDigest.MatchString(ids[0]) {
		return "", fmt.Errorf("%w: the stream named %d images", ErrDigest, len(ids))
	}
	return ids[0], nil
}

// inspect asks the daemon for the image by digest and returns the Id it answers and its size.
func inspect(ctx context.Context, cl client, digest string) (id string, size int64, err error) {
	ictx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := cl.do(ictx, http.MethodGet, "/images/"+digest+"/json", "", nil)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("%w: the daemon answered %d", ErrDaemon, resp.StatusCode)
	}
	var out struct {
		ID   string `json:"Id"`
		Size *int64 `json:"Size"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil || out.Size == nil {
		return "", 0, fmt.Errorf("%w: the image answer is not understood", ErrDaemon)
	}
	if !reDigest.MatchString(out.ID) {
		return "", 0, fmt.Errorf("%w: the image has no digest", ErrDigest)
	}
	return out.ID, *out.Size, nil
}
