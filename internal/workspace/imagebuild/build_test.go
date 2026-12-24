package imagebuild

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 A1 3.2 and T2: the build step against the FAKE daemon. Nothing here talks to a real daemon, a network or a registry.

var baseDigest = "ghcr.io/team/base@sha256:" + strings.Repeat("b0", 32)

type rig struct {
	t      *testing.T
	fake   *fakeBuild
	src    string
	work   string
	cache  string
	b      *Builder
	req    Request
	cacheC *Cache
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, fake: newFakeBuild(t), src: shortDir(t), work: shortDir(t)}
	write(t, r.src, "Dockerfile", "FROM "+baseDigest+"\nCOPY app /app\n", 0o644)
	write(t, r.src, "app", "v1", 0o644)
	r.cache = filepath.Join(shortDir(t), "cache.json")
	var err error
	r.cacheC, err = OpenCache(r.cache, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	r.b = &Builder{Dial: r.fake.dial, Cache: r.cacheC, WorkDir: r.work}
	pol, err := NewEgressPolicy([]string{"ghcr.io", "docker.io"}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	r.req = Request{SourceDir: r.src, Resolution: workspace.Resolution{Source: workspace.SourceDevcontainer, DevcontainerPath: ".devcontainer/devcontainer.json", DockerfilePath: "Dockerfile", InputHash: strings.Repeat("a", 64)}, Limits: DefaultLimits(), Egress: pol}
	return r
}

func (r *rig) build() (Result, error) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return r.b.Build(ctx, r.req)
}

func query(t *testing.T, c call) url.Values {
	t.Helper()
	q, err := url.ParseQuery(c.Query)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestBuildAgainstTheFakeDaemonRecordsTheDigest(t *testing.T) {
	r := newRig(t)
	write(t, r.src, ".env", "TOKEN=hunter2\n", 0o600)
	write(t, r.src, ".git/config", "[remote]\n", 0o600)
	res, err := r.build()
	if err != nil {
		t.Fatal(err)
	}
	if res.Digest != "sha256:"+strings.Repeat("0", 63)+"1" {
		t.Errorf("the recorded digest is not the one the daemon reported: %q", res.Digest)
	}
	if res.Cached || len(res.Key) != 64 || len(res.ContextDigest) != 64 {
		t.Errorf("result: %+v", res)
	}
	if got := strings.Join(res.Hosts, ","); got != "ghcr.io" {
		t.Errorf("hosts: %q", got)
	}
	c, ok := r.fake.lastBuild()
	if !ok {
		t.Fatal("no build call")
	}
	// the daemon was shown a tar with the Dockerfile and no secret
	files := untar(t, c.Body)
	if files["Dockerfile"] == "" || files["app"] != "v1" {
		t.Errorf("the context the daemon received: %v", files)
	}
	for name, body := range files {
		if strings.Contains(name, ".env") || strings.Contains(name, ".git") || strings.Contains(body, "hunter2") {
			t.Errorf("a secret reached the daemon: %s", name)
		}
	}
	if len(res.Omitted) != 2 {
		t.Errorf("omitted: %v", res.Omitted)
	}
	// the digest is stored under the key, as a digest and a time
	if d, ok := r.cacheC.Get(res.Key); !ok || d != res.Digest {
		t.Errorf("not cached: %q %v", d, ok)
	}
	// the image was inspected by that digest before it was recorded
	if r.fake.count("GET", "/images/"+res.Digest+"/json") != 1 {
		t.Errorf("the image was not inspected: %v", r.fake.all())
	}
}

func TestBuildSendsItsLimitsAndNoAmbientRights(t *testing.T) {
	r := newRig(t)
	r.req.Limits = Limits{MemoryBytes: 2 << 30, CPUMillis: 1500, Timeout: time.Minute, ShmBytes: 128 << 20, MaxContextBytes: 64 << 20, MaxFiles: 1000, MaxFileBytes: 8 << 20, MaxOutputBytes: 1 << 20, MaxImageBytes: 4 << 30}
	if _, err := r.build(); err != nil {
		t.Fatal(err)
	}
	c, _ := r.fake.lastBuild()
	q := query(t, c)
	want := map[string]string{"memory": strconv.Itoa(2 << 30), "memswap": strconv.Itoa(2 << 30), "cpuperiod": "100000", "cpuquota": "150000", "shmsize": strconv.Itoa(128 << 20), "dockerfile": "Dockerfile", "rm": "1", "forcerm": "1", "nocache": "1", "networkmode": "none"}
	for k, v := range want {
		if q.Get(k) != v {
			t.Errorf("query %s = %q, want %q (%s)", k, q.Get(k), v, c.Query)
		}
	}
	// nothing that pulls, tags, fetches or reaches out
	for k := range q {
		if _, ok := want[k]; !ok {
			t.Errorf("unexpected query key %q", k)
		}
	}
	for _, h := range []string{"X-Registry-Config", "X-Registry-Auth", "Authorization"} {
		if c.Header.Get(h) != "" {
			t.Errorf("the build sent %s", h)
		}
	}
	if c.Header.Get("Content-Type") != "application/x-tar" {
		t.Errorf("content type %q", c.Header.Get("Content-Type"))
	}
	// the calls: one build, one inspect, nothing else
	for _, k := range r.fake.all() {
		if !(k.Method == "POST" && k.Path == "/build") && !(k.Method == "GET" && strings.HasPrefix(k.Path, "/images/sha256:")) {
			t.Errorf("an unexpected call: %s %s", k.Method, k.Path)
		}
	}
}

func TestBuildThroughTheEgressProxyPassesItAsBuildArgsOnly(t *testing.T) {
	r := newRig(t)
	pol, err := NewEgressPolicy([]string{"ghcr.io"}, nil, "http://127.0.0.1:3128")
	if err != nil {
		t.Fatal(err)
	}
	r.req.Egress = pol
	if _, err := r.build(); err != nil {
		t.Fatal(err)
	}
	c, _ := r.fake.lastBuild()
	q := query(t, c)
	if q.Get("networkmode") == "none" || q.Get("networkmode") == "host" {
		t.Errorf("networkmode %q", q.Get("networkmode"))
	}
	ba := q.Get("buildargs")
	for _, w := range []string{`"HTTP_PROXY":"http://127.0.0.1:3128"`, `"HTTPS_PROXY":"http://127.0.0.1:3128"`} {
		if !strings.Contains(ba, w) {
			t.Errorf("buildargs lack %s: %s", w, ba)
		}
	}
}

func TestBuildRefusesAHostOutsideThePolicyBeforeAskingTheDaemon(t *testing.T) {
	r := newRig(t)
	write(t, r.src, "Dockerfile", "FROM evil.example/x@sha256:"+strings.Repeat("c", 64)+"\n", 0o644)
	_, err := r.build()
	if !errors.Is(err, ErrEgress) || !strings.Contains(err.Error(), "evil.example") {
		t.Fatalf("want ErrEgress naming the host: %v", err)
	}
	if n := len(r.fake.all()); n != 0 {
		t.Errorf("the daemon was called %d times for a refused build", n)
	}
	// a COPY --from image is a host too
	write(t, r.src, "Dockerfile", "FROM "+baseDigest+"\nCOPY --from=other.example/y@sha256:"+strings.Repeat("d", 64)+" /a /b\n", 0o644)
	if _, err := r.build(); !errors.Is(err, ErrEgress) || !strings.Contains(err.Error(), "other.example") {
		t.Errorf("COPY --from: %v", err)
	}
	// the empty policy allows nothing
	r.req.Egress = EgressPolicy{}
	write(t, r.src, "Dockerfile", "FROM "+baseDigest+"\n", 0o644)
	if _, err := r.build(); !errors.Is(err, ErrEgress) {
		t.Errorf("empty policy: %v", err)
	}
	if n := len(r.fake.all()); n != 0 {
		t.Errorf("the daemon was called %d times", n)
	}
}

func TestBuildRecordsATagOnlyBaseAsAResidual(t *testing.T) {
	r := newRig(t)
	write(t, r.src, "Dockerfile", "FROM ghcr.io/team/base:1.2\n", 0o644)
	res, err := r.build()
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Residuals) != 1 || !strings.Contains(res.Residuals[0], "ghcr.io/team/base:1.2") {
		t.Errorf("residuals: %v", res.Residuals)
	}
}

func TestBuildFeaturesCheckTheirHostsThenAreNotBuilt(t *testing.T) {
	r := newRig(t)
	r.req.Resolution.Features = []string{"ghcr.io/devcontainers/features/go:1"}
	if _, err := r.build(); !errors.Is(err, ErrFeaturesNotBuilt) {
		t.Errorf("allowed feature host: %v", err)
	}
	r.req.Resolution.Features = []string{"evil.example/f/x:1"}
	if _, err := r.build(); !errors.Is(err, ErrEgress) || !strings.Contains(err.Error(), "evil.example") {
		t.Errorf("feature host outside the policy: %v", err)
	}
	if n := len(r.fake.all()); n != 0 {
		t.Errorf("the daemon was called %d times", n)
	}
}

// Only a devcontainer resolution with a Dockerfile builds; a preset, a detection, the polyglot image and the untrusted rule have nothing to build here.
func TestBuildHasNothingToBuildForAPresetOrAnImage(t *testing.T) {
	for name, res := range map[string]workspace.Resolution{
		"preset":        {Source: workspace.SourcePreset, Preset: "go"},
		"detect":        {Source: workspace.SourceDetect, Preset: "node", Detected: []string{"node"}},
		"polyglot":      {Source: workspace.SourcePolyglot, Preset: "polyglot"},
		"image only":    {Source: workspace.SourceDevcontainer, DevcontainerPath: ".devcontainer.json", Image: "ghcr.io/x@sha256:" + strings.Repeat("a", 64)},
		"empty":         {},
		"unknown":       {Source: "other", DockerfilePath: "Dockerfile"},
		"traversal":     {Source: workspace.SourceDevcontainer, DockerfilePath: "../Dockerfile"},
		"absolute":      {Source: workspace.SourceDevcontainer, DockerfilePath: "/etc/passwd"},
		"backslash":     {Source: workspace.SourceDevcontainer, DockerfilePath: `a\b`},
		"empty segment": {Source: workspace.SourceDevcontainer, DockerfilePath: "a//Dockerfile"},
	} {
		r := newRig(t)
		res.InputHash = strings.Repeat("a", 64)
		r.req.Resolution = res
		if _, err := r.build(); err == nil || (!errors.Is(err, ErrNothingToBuild) && !errors.Is(err, ErrContext)) {
			t.Errorf("%s: %v", name, err)
		}
		if n := len(r.fake.all()); n != 0 {
			t.Errorf("%s: the daemon was called %d times", name, n)
		}
	}
	// a named Dockerfile that is not in the context (it was omitted or does not exist)
	r := newRig(t)
	r.req.Resolution.DockerfilePath = "docker/Dockerfile"
	if _, err := r.build(); !errors.Is(err, ErrContext) {
		t.Errorf("a Dockerfile that is not in the copy: %v", err)
	}
}

func TestBuildRefusesInvalidLimitsBeforeAnything(t *testing.T) {
	bad := map[string]func(*Limits){
		"zero memory":     func(l *Limits) { l.MemoryBytes = 0 },
		"tiny memory":     func(l *Limits) { l.MemoryBytes = 1 << 20 },
		"huge memory":     func(l *Limits) { l.MemoryBytes = 1 << 40 },
		"zero cpu":        func(l *Limits) { l.CPUMillis = 0 },
		"huge cpu":        func(l *Limits) { l.CPUMillis = 1_000_000 },
		"no timeout":      func(l *Limits) { l.Timeout = 0 },
		"long timeout":    func(l *Limits) { l.Timeout = 48 * time.Hour },
		"no shm":          func(l *Limits) { l.ShmBytes = 0 },
		"no file limit":   func(l *Limits) { l.MaxFiles = 0 },
		"no context cap":  func(l *Limits) { l.MaxContextBytes = 0 },
		"no file cap":     func(l *Limits) { l.MaxFileBytes = 0 },
		"no output cap":   func(l *Limits) { l.MaxOutputBytes = 0 },
		"no image cap":    func(l *Limits) { l.MaxImageBytes = 0 },
		"file over total": func(l *Limits) { l.MaxFileBytes = l.MaxContextBytes + 1 },
	}
	for name, mut := range bad {
		r := newRig(t)
		mut(&r.req.Limits)
		if _, err := r.build(); !errors.Is(err, ErrLimits) {
			t.Errorf("%s: %v", name, err)
		}
		if n := len(r.fake.all()); n != 0 {
			t.Errorf("%s: the daemon was called", name)
		}
	}
	if err := DefaultLimits().Validate(); err != nil {
		t.Errorf("the defaults are invalid: %v", err)
	}
}

func TestBuildEnforcesTheOutputTimeAndImageLimits(t *testing.T) {
	r := newRig(t)
	r.fake.failAt = "big"
	r.req.Limits.MaxOutputBytes = 64 << 10
	if _, err := r.build(); !errors.Is(err, ErrOutputLimit) {
		t.Errorf("output over its limit: %v", err)
	}
	if r.cacheC.Len() != 0 {
		t.Error("a refused build was cached")
	}

	r = newRig(t)
	r.fake.failAt = "hang"
	r.req.Limits.Timeout = 300 * time.Millisecond
	start := time.Now()
	if _, err := r.build(); err == nil || !errors.Is(err, ErrBuildFailed) && !errors.Is(err, ErrDaemon) && !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a hung build: %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("the timeout was not applied: %v", time.Since(start))
	}
	if r.cacheC.Len() != 0 {
		t.Error("a timed-out build was cached")
	}

	r = newRig(t)
	r.fake.size = 5 << 30
	r.req.Limits.MaxImageBytes = 1 << 30
	if _, err := r.build(); !errors.Is(err, ErrImageTooLarge) {
		t.Errorf("an image over its limit: %v", err)
	}
	if r.cacheC.Len() != 0 {
		t.Error("an oversized image was cached")
	}
}

func TestBuildDoesNotTrustWhatTheDaemonSaysAboutTheDigest(t *testing.T) {
	for _, mode := range []string{"noaux", "twoaux", "badid"} {
		r := newRig(t)
		r.fake.failAt = mode
		if _, err := r.build(); !errors.Is(err, ErrDigest) {
			t.Errorf("%s: %v", mode, err)
		}
		if r.cacheC.Len() != 0 {
			t.Errorf("%s: cached", mode)
		}
	}
	r := newRig(t)
	r.fake.wrongID = true
	if _, err := r.build(); !errors.Is(err, ErrDigest) {
		t.Errorf("an inspect that answers another image: %v", err)
	}
	if r.cacheC.Len() != 0 {
		t.Error("cached after a digest mismatch")
	}
}

func TestBuildFailuresCarryNoDaemonText(t *testing.T) {
	for mode, want := range map[string]error{"error": ErrBuildFailed, "text": ErrBuildFailed, "status": ErrDaemon} {
		r := newRig(t)
		r.fake.failAt = mode
		_, err := r.build()
		if !errors.Is(err, want) {
			t.Errorf("%s: %v", mode, err)
			continue
		}
		for _, leak := range []string{"SECRET-TEXT", "ghp_", "leaked", "boom"} {
			if strings.Contains(err.Error(), leak) {
				t.Errorf("%s: the error carries daemon text %q: %v", mode, leak, err)
			}
		}
		if r.cacheC.Len() != 0 {
			t.Errorf("%s: cached", mode)
		}
	}
	r := newRig(t)
	r.b.Dial = func(context.Context) (net.Conn, error) { return nil, errors.New("no socket at /run/secret/path") }
	if _, err := r.build(); !errors.Is(err, ErrDaemon) || strings.Contains(err.Error(), "/run/secret") {
		t.Errorf("a dial failure: %v", err)
	}
	r = newRig(t)
	r.b.Dial = nil
	if _, err := r.build(); !errors.Is(err, ErrDaemon) {
		t.Errorf("no dialer: %v", err)
	}
}

func TestTheCacheHitsOnTheSameInputsAndMissesOnAChangedOne(t *testing.T) {
	r := newRig(t)
	first, err := r.build()
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.build()
	if err != nil {
		t.Fatal(err)
	}
	if !second.Cached || second.Digest != first.Digest || second.Key != first.Key {
		t.Errorf("no cache hit: %+v vs %+v", second, first)
	}
	if n := r.fake.count("POST", "/build"); n != 1 {
		t.Errorf("%d builds for the same inputs", n)
	}

	// a repository file that the Dockerfile COPYs changes: the resolver's key does not see it, the context digest does (the DESIGN-QUESTION of #1334/#1339)
	write(t, r.src, "app", "v2", 0o644)
	third, err := r.build()
	if err != nil {
		t.Fatal(err)
	}
	if third.Cached || third.Key == first.Key || third.Digest == first.Digest || third.ContextDigest == first.ContextDigest {
		t.Errorf("a changed context hit the cache: %+v", third)
	}
	if n := r.fake.count("POST", "/build"); n != 2 {
		t.Errorf("%d builds after a changed file", n)
	}

	// a changed resolver input (the devcontainer, a feature, the preset, the template version, a base digest) rebuilds
	r.req.Resolution.InputHash = strings.Repeat("c", 64)
	fourth, err := r.build()
	if err != nil {
		t.Fatal(err)
	}
	if fourth.Cached || fourth.Key == third.Key {
		t.Errorf("a changed input hash hit the cache: %+v", fourth)
	}
	if n := r.fake.count("POST", "/build"); n != 3 {
		t.Errorf("%d builds after a changed input hash", n)
	}
	// and the old inputs still hit their own entry
	r.req.Resolution.InputHash = strings.Repeat("a", 64)
	write(t, r.src, "app", "v1", 0o644)
	again, err := r.build()
	if err != nil || !again.Cached || again.Digest != first.Digest {
		t.Errorf("the first inputs again: %+v %v", again, err)
	}
	// an omitted secret does not change the key
	write(t, r.src, ".env", "A=1", 0o600)
	same, err := r.build()
	if err != nil || !same.Cached {
		t.Errorf("an omitted file changed the key: %+v %v", same, err)
	}
}

func TestACachedImageThatIsGoneIsRebuilt(t *testing.T) {
	r := newRig(t)
	first, err := r.build()
	if err != nil {
		t.Fatal(err)
	}
	r.fake.mu.Lock()
	delete(r.fake.images, first.Digest)
	r.fake.mu.Unlock()
	second, err := r.build()
	if err != nil {
		t.Fatal(err)
	}
	if second.Cached || second.Digest == first.Digest {
		t.Errorf("a missing image was reported as cached: %+v", second)
	}
	// the stale entry is dropped even when the rebuild then fails: a missing image is never served from the cache again
	r2 := newRig(t)
	again, err := r2.build()
	if err != nil {
		t.Fatal(err)
	}
	r2.fake.mu.Lock()
	delete(r2.fake.images, again.Digest)
	r2.fake.mu.Unlock()
	r2.fake.failAt = "error"
	if _, err := r2.build(); !errors.Is(err, ErrBuildFailed) {
		t.Fatalf("the rebuild: %v", err)
	}
	if _, ok := r2.cacheC.Get(again.Key); ok {
		t.Error("a cache entry whose image is gone survived a failed rebuild")
	}
	// a hit whose inspect answers another image is not trusted
	r.fake.wrongID = true
	if res, err := r.build(); err == nil && res.Cached {
		t.Errorf("a mismatching cached image was trusted: %+v", res)
	}
}

func TestBuildLeavesNoContextBehindAndUsesAPrivateDirectory(t *testing.T) {
	r := newRig(t)
	if _, err := r.build(); err != nil {
		t.Fatal(err)
	}
	if es, _ := os.ReadDir(r.work); len(es) != 0 {
		t.Errorf("a context was left after a build: %d entries", len(es))
	}
	r.fake.failAt = "error"
	write(t, r.src, "app", "v9", 0o644)
	if _, err := r.build(); err == nil {
		t.Fatal("no error")
	}
	if es, _ := os.ReadDir(r.work); len(es) != 0 {
		t.Errorf("a context was left after a failed build: %d entries", len(es))
	}
	// a work directory that others can reach is refused
	if err := os.Chmod(r.work, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := r.build(); !errors.Is(err, ErrContext) {
		t.Errorf("an open work directory: %v", err)
	}
	r.b.WorkDir = "relative"
	if _, err := r.build(); !errors.Is(err, ErrContext) {
		t.Errorf("a relative work directory: %v", err)
	}
	// a secret in the context content refuses the build before the daemon is called
	r = newRig(t)
	write(t, r.src, "notes.txt", "ghp_"+strings.Repeat("a", 36), 0o644)
	if _, err := r.build(); !errors.Is(err, ErrSecretInContext) {
		t.Errorf("secret content: %v", err)
	}
	if n := len(r.fake.all()); n != 0 {
		t.Errorf("the daemon was called %d times for a context with a secret", n)
	}
}

func TestBuildHonoursACancelledContext(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.b.Build(ctx, r.req); err == nil {
		t.Error("a cancelled context built")
	}
	if n := r.fake.count("POST", "/build"); n != 0 {
		t.Errorf("a cancelled build reached the daemon: %d", n)
	}
}

// The client's allowlist: the only calls it will ever send are the one build and the inspect of a digest.
func TestTheClientAllowlistIsTheBuildAndTheInspectOnly(t *testing.T) {
	d := "sha256:" + strings.Repeat("a", 64)
	ok := []struct{ m, p, q string }{
		{"POST", "/build", "dockerfile=Dockerfile&rm=1&forcerm=1&nocache=1&memory=1&memswap=1&cpuperiod=100000&cpuquota=1&shmsize=1&networkmode=none"},
		{"GET", "/images/" + d + "/json", ""},
	}
	for _, c := range ok {
		if !allowedCall(c.m, c.p, c.q) {
			t.Errorf("refused %s %s?%s", c.m, c.p, c.q)
		}
	}
	bad := []struct{ m, p, q string }{
		{"DELETE", "/images/" + d, ""},
		{"POST", "/images/create", "fromImage=x"},
		{"POST", "/images/" + d + "/push", ""},
		{"POST", "/images/" + d + "/tag", ""},
		{"GET", "/images/" + d + "/history", ""},
		{"GET", "/images/json", ""},
		{"GET", "/images/ghcr.io/x:1/json", ""},
		{"GET", "/images/sha256:short/json", ""},
		{"GET", "/images/" + d + "/json", "x=1"},
		{"POST", "/images/prune", ""},
		{"POST", "/build/prune", ""},
		{"POST", "/build", "remote=http://evil.example/ctx.tar"},
		{"POST", "/build", "remote=git://x"},
		{"POST", "/build", "t=img:tag"},
		{"POST", "/build", "t=1"},
		{"POST", "/build", "pull=1&rm=1"},
		{"POST", "/build", "squash=1&rm=1"},
		{"POST", "/build", "pull=1"},
		{"POST", "/build", "cachefrom=[\"x\"]"},
		{"POST", "/build", "networkmode=host"},
		{"POST", "/build", "networkmode=container:abc"},
		{"POST", "/build", "extrahosts=x:1.2.3.4"},
		{"POST", "/build", "target=x"},
		{"POST", "/build", "squash=1"},
		{"POST", "/build", "dockerfile=../Dockerfile"},
		{"POST", "/build", "dockerfile=/etc/passwd"},
		{"POST", "/build", "dockerfile=Dockerfile&dockerfile=other"},
		{"POST", "/build", "memory=-1"},
		{"POST", "/build", "memory=abc"},
		{"POST", "/build", "memory=1&memory=2"},
		{"POST", "/build", "buildargs=%7B%22X%22%3A%221%22%7D"},
		{"POST", "/build/", ""},
		{"POST", "/v1.44/build", ""},
		{"POST", "/build?x=1", ""},
		{"post", "/build", ""},
		{"PUT", "/build", ""},
		{"GET", "/build", ""},
		{"POST", "/containers/create", ""},
		{"POST", "/containers/cirak-ws-ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/exec", ""},
		{"GET", "/info", ""},
		{"POST", "/build", "rm=1&rm=1"},
	}
	for _, c := range bad {
		if allowedCall(c.m, c.p, c.q) {
			t.Errorf("allowed %s %s?%s", c.m, c.p, c.q)
		}
	}
	// buildargs are allowed only as the two proxy variables
	if !allowedCall("POST", "/build", "rm=1&buildargs="+url.QueryEscape(`{"HTTP_PROXY":"http://127.0.0.1:3128","HTTPS_PROXY":"http://127.0.0.1:3128"}`)) {
		t.Error("the proxy build args were refused")
	}
	for _, ba := range []string{`{"HTTP_PROXY":"http://u:p@x:1"}`, `{"SECRET":"x"}`, `{"HTTP_PROXY":"http://127.0.0.1:3128","X":"1"}`, `[]`, `{"HTTP_PROXY":1}`, `{`, `{"HTTP_PROXY":"file:///etc"}`} {
		if allowedCall("POST", "/build", "buildargs="+url.QueryEscape(ba)) {
			t.Errorf("allowed buildargs %s", ba)
		}
	}
}
