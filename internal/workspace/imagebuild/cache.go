package imagebuild

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"
)

// The cache (ADR-038 A1 3.2): keyed by the hash of the inputs, an entry is an image digest and a timestamp, not a path. The key is the resolver's input hash (devcontainer,
// Dockerfile, features, base digests, preset, template version) AND the digest of the copied context: the resolver's key does not see a repository file that the Dockerfile
// COPYs, so the cache would serve a stale image (the open question of #1334 and #1339) unless the context is part of the key.

const (
	cacheVersion    = 1
	maxCacheEntries = 256
	maxCacheFile    = 1 << 20
)

var (
	reKey    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// CacheKey is domain-separated and length-prefixed over the resolver's input hash and the context digest.
func CacheKey(inputHash, contextDigest string) string {
	s := sha256.New()
	put := func(b string) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(b)))
		s.Write(n[:])
		s.Write([]byte(b))
	}
	put("cirak-build-cache-v1")
	put(inputHash)
	put(contextDigest)
	return hex.EncodeToString(s.Sum(nil))
}

type cacheEntry struct {
	Digest string `json:"digest"`
	At     int64  `json:"at"`
}

type cacheFile struct {
	Version int                   `json:"version"`
	Entries map[string]cacheEntry `json:"entries"`
}

// Cache is a small file (0600, written atomically) of key -> {image digest, unix time}. It is safe for concurrent use.
type Cache struct {
	mu   sync.Mutex
	path string
	now  func() time.Time
	m    map[string]cacheEntry
}

// OpenCache loads the file strictly (a closed set of fields, valid keys and digests, no duplicate key, no trailing data, a private regular file) or starts empty when it
// does not exist. A file it cannot trust is an error, never an empty cache that would overwrite it.
func OpenCache(path string, now func() time.Time) (*Cache, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("%w: the path is not absolute and clean", ErrCache)
	}
	if now == nil {
		now = time.Now
	}
	c := &Cache{path: path, now: now, m: map[string]cacheEntry{}}
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return c, nil
	}
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 || fi.Size() > maxCacheFile {
		return nil, fmt.Errorf("%w: not a private regular file of a bounded size", ErrCache)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w: unreadable", ErrCache)
	}
	if err := rejectDuplicateKeys(raw); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var f cacheFile
	if err := dec.Decode(&f); err != nil || dec.More() || f.Version != cacheVersion || f.Entries == nil || len(f.Entries) > maxCacheEntries {
		return nil, fmt.Errorf("%w: not the cache format", ErrCache)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("%w: trailing data", ErrCache)
	}
	for k, e := range f.Entries {
		if !reKey.MatchString(k) || !reDigest.MatchString(e.Digest) || e.At < 0 {
			return nil, fmt.Errorf("%w: a bad entry", ErrCache)
		}
	}
	c.m = f.Entries
	return c, nil
}

// rejectDuplicateKeys walks the object tokens: the decoder into a map would keep the last of two equal keys.
func rejectDuplicateKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var walk func() error
	walk = func() error {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		d, ok := t.(json.Delim)
		if !ok {
			return nil
		}
		switch d {
		case '{':
			seen := map[string]bool{}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return err
				}
				k, _ := kt.(string)
				if seen[k] {
					return fmt.Errorf("duplicate")
				}
				seen[k] = true
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		case '[':
			for dec.More() {
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		}
		return nil
	}
	if err := walk(); err != nil {
		if err.Error() == "duplicate" {
			return fmt.Errorf("%w: a duplicate key", ErrCache)
		}
		return fmt.Errorf("%w: not the cache format", ErrCache)
	}
	return nil
}

func (c *Cache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}

func (c *Cache) Get(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	return e.Digest, ok
}

func (c *Cache) Put(key, digest string) error {
	if !reKey.MatchString(key) || !reDigest.MatchString(digest) {
		return fmt.Errorf("%w: a bad key or digest", ErrCache)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[key] = cacheEntry{Digest: digest, At: c.now().Unix()}
	for len(c.m) > maxCacheEntries { // the oldest entry makes room
		var oldest string
		for k, e := range c.m {
			if oldest == "" || e.At < c.m[oldest].At || e.At == c.m[oldest].At && k < oldest {
				oldest = k
			}
		}
		delete(c.m, oldest)
	}
	return c.saveLocked()
}

func (c *Cache) Forget(key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.m[key]; !ok {
		return nil
	}
	delete(c.m, key)
	return c.saveLocked()
}

// Prune drops the entries older than maxAge (the watermark of ADR-038 7.6 will call it; it is not wired here) and says how many.
func (c *Cache) Prune(maxAge time.Duration) (int, error) {
	if maxAge <= 0 {
		return 0, fmt.Errorf("%w: a prune needs a positive age", ErrCache)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cut := c.now().Add(-maxAge).Unix()
	var gone []string
	for k, e := range c.m {
		if e.At < cut {
			gone = append(gone, k)
		}
	}
	sort.Strings(gone)
	for _, k := range gone {
		delete(c.m, k)
	}
	if len(gone) == 0 {
		return 0, nil
	}
	return len(gone), c.saveLocked()
}

func (c *Cache) saveLocked() error {
	raw, err := json.Marshal(cacheFile{Version: cacheVersion, Entries: c.m})
	if err != nil {
		return fmt.Errorf("%w: not encodable", ErrCache)
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.path), ".cache-*")
	if err != nil {
		return fmt.Errorf("%w: cannot write", ErrCache)
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("%w: cannot write", ErrCache)
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("%w: cannot write", ErrCache)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("%w: cannot write", ErrCache)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("%w: cannot write", ErrCache)
	}
	if err := os.Rename(name, c.path); err != nil {
		return fmt.Errorf("%w: cannot write", ErrCache)
	}
	return nil
}
