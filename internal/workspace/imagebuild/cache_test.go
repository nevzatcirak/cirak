package imagebuild

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ADR-038 A1 3.2: the cache is keyed by the hash of the inputs; an entry is an image digest and a timestamp, not a path; old entries are pruned.

var dig = func(c string) string { return "sha256:" + strings.Repeat(c, 64) }

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newCache(t *testing.T) (*Cache, string, *clock) {
	t.Helper()
	p := filepath.Join(shortDir(t), "cache.json")
	ck := &clock{t: time.Unix(1_700_000_000, 0)}
	c, err := OpenCache(p, ck.now)
	if err != nil {
		t.Fatal(err)
	}
	return c, p, ck
}

func TestCacheKeyFollowsEveryInput(t *testing.T) {
	h1, h2 := strings.Repeat("a", 64), strings.Repeat("b", 64)
	c1, c2 := strings.Repeat("c", 64), strings.Repeat("d", 64)
	k := CacheKey(h1, c1)
	if len(k) != 64 || k != CacheKey(h1, c1) {
		t.Errorf("the key is not a stable digest: %q", k)
	}
	if CacheKey(h2, c1) == k {
		t.Error("a changed input hash keeps the key")
	}
	if CacheKey(h1, c2) == k {
		t.Error("a changed context keeps the key")
	}
	// the two parts are not interchangeable and do not run together
	if CacheKey(h1, c1) == CacheKey(c1, h1) || CacheKey("ab", "c") == CacheKey("a", "bc") {
		t.Error("the key is ambiguous")
	}
}

func TestCacheStoresADigestAndATimestampAndNothingElse(t *testing.T) {
	c, p, ck := newCache(t)
	key := CacheKey(strings.Repeat("a", 64), strings.Repeat("b", 64))
	if _, ok := c.Get(key); ok {
		t.Fatal("a hit on an empty cache")
	}
	if err := c.Put(key, dig("1")); err != nil {
		t.Fatal(err)
	}
	if d, ok := c.Get(key); !ok || d != dig("1") {
		t.Errorf("get: %q %v", d, ok)
	}
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the file mode: %v %v", fi, err)
	}
	raw, _ := os.ReadFile(p)
	s := string(raw)
	if strings.Contains(s, "/") && strings.Contains(strings.ReplaceAll(s, "sha256:", ""), "/") {
		t.Errorf("the file holds a path: %s", s)
	}
	for _, want := range []string{key, dig("1"), "1700000000"} {
		if !strings.Contains(s, want) {
			t.Errorf("the file lacks %q: %s", want, s)
		}
	}
	// it survives a reopen
	c2, err := OpenCache(p, ck.now)
	if err != nil {
		t.Fatal(err)
	}
	if d, ok := c2.Get(key); !ok || d != dig("1") {
		t.Errorf("after reopen: %q %v", d, ok)
	}
	// a changed key misses
	if _, ok := c.Get(CacheKey(strings.Repeat("a", 64), strings.Repeat("c", 64))); ok {
		t.Error("a hit on a changed input")
	}
	if err := c.Forget(key); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Get(key); ok || c.Len() != 0 {
		t.Error("a forgotten entry is still there")
	}
	if c3, _ := OpenCache(p, ck.now); c3.Len() != 0 {
		t.Error("a forgotten entry came back after a reopen")
	}
}

func TestCachePutRefusesBadKeysAndDigests(t *testing.T) {
	c, _, _ := newCache(t)
	good := CacheKey(strings.Repeat("a", 64), strings.Repeat("b", 64))
	for _, d := range []string{"", "sha256:short", "sha1:" + strings.Repeat("a", 40), strings.Repeat("a", 64), "sha256:" + strings.Repeat("A", 64), "/var/lib/img", "sha256:" + strings.Repeat("a", 64) + "\n", "name@sha256:" + strings.Repeat("a", 64)} {
		if err := c.Put(good, d); !errors.Is(err, ErrCache) {
			t.Errorf("digest %q: %v", d, err)
		}
	}
	for _, k := range []string{"", "short", strings.Repeat("A", 64), strings.Repeat("a", 63), strings.Repeat("g", 64), "../" + strings.Repeat("a", 61)} {
		if err := c.Put(k, dig("1")); !errors.Is(err, ErrCache) {
			t.Errorf("key %q: %v", k, err)
		}
	}
	if c.Len() != 0 {
		t.Error("a refused put stored something")
	}
}

func TestCachePrunesOldEntries(t *testing.T) {
	c, p, ck := newCache(t)
	k := func(s string) string { return CacheKey(strings.Repeat(s, 64), strings.Repeat("0", 64)) }
	if err := c.Put(k("a"), dig("1")); err != nil {
		t.Fatal(err)
	}
	ck.t = ck.t.Add(48 * time.Hour)
	if err := c.Put(k("b"), dig("2")); err != nil {
		t.Fatal(err)
	}
	ck.t = ck.t.Add(2 * time.Hour)
	n, err := c.Prune(24 * time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("prune: %d %v", n, err)
	}
	if _, ok := c.Get(k("a")); ok {
		t.Error("the old entry survived")
	}
	if _, ok := c.Get(k("b")); !ok {
		t.Error("the young entry was pruned")
	}
	if c2, _ := OpenCache(p, ck.now); c2.Len() != 1 {
		t.Errorf("the prune was not persisted: %d", c2.Len())
	}
	// a non-positive bound prunes nothing and says so
	if n, err := c.Prune(0); err == nil || n != 0 {
		t.Errorf("a zero bound: %d %v", n, err)
	}
}

func TestCacheLoadIsStrictAndBounded(t *testing.T) {
	dir := shortDir(t)
	good := CacheKey(strings.Repeat("a", 64), strings.Repeat("b", 64))
	bad := map[string]string{
		"not json":      "{",
		"wrong version": `{"version":2,"entries":{}}`,
		"unknown field": `{"version":1,"entries":{},"extra":1}`,
		"bad key":       `{"version":1,"entries":{"x":{"digest":"` + dig("1") + `","at":1}}}`,
		"bad digest":    `{"version":1,"entries":{"` + good + `":{"digest":"/var/img","at":1}}}`,
		"a path field":  `{"version":1,"entries":{"` + good + `":{"digest":"` + dig("1") + `","at":1,"path":"/x"}}}`,
		"negative time": `{"version":1,"entries":{"` + good + `":{"digest":"` + dig("1") + `","at":-1}}}`,
		"duplicate key": `{"version":1,"entries":{"` + good + `":{"digest":"` + dig("1") + `","at":1},"` + good + `":{"digest":"` + dig("2") + `","at":1}}}`,
		"trailing data": `{"version":1,"entries":{}} {}`,
		"empty file":    ``,
		"null entries":  `{"version":1,"entries":null}`,
		"array":         `[]`,
	}
	for name, content := range bad {
		p := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".json")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenCache(p, time.Now); !errors.Is(err, ErrCache) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// a file others can read, a link and a directory are refused
	p := filepath.Join(dir, "open.json")
	if err := os.WriteFile(p, []byte(`{"version":1,"entries":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenCache(p, time.Now); !errors.Is(err, ErrCache) {
		t.Errorf("a world-readable file: %v", err)
	}
	ok := filepath.Join(dir, "ok.json")
	if err := os.WriteFile(ok, []byte(`{"version":1,"entries":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ok, filepath.Join(dir, "lnk.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenCache(filepath.Join(dir, "lnk.json"), time.Now); !errors.Is(err, ErrCache) {
		t.Errorf("a link: %v", err)
	}
	if _, err := OpenCache(dir, time.Now); !errors.Is(err, ErrCache) {
		t.Errorf("a directory: %v", err)
	}
	if _, err := OpenCache("rel.json", time.Now); !errors.Is(err, ErrCache) {
		t.Errorf("a relative path: %v", err)
	}
	// a missing file is an empty cache (the first run)
	if c, err := OpenCache(filepath.Join(dir, "new.json"), time.Now); err != nil || c.Len() != 0 {
		t.Errorf("a missing file: %v", err)
	}
	// the entry count is bounded: the oldest entry makes room
	c, _, ck := newCache(t)
	for i := 0; i < 300; i++ {
		ck.t = ck.t.Add(time.Second)
		if err := c.Put(CacheKey(strings.Repeat("a", 64), strings.Repeat("0", 60)+string(rune('0'+i/100))+string(rune('0'+(i/10)%10))+string(rune('0'+i%10))+"0"), dig("1")); err != nil {
			t.Fatal(err)
		}
	}
	if c.Len() > 256 {
		t.Errorf("the cache grew to %d", c.Len())
	}
}
