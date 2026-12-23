package docker

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// Pins for what the UP2 fix of the apps-volume check promises (review #1580 P3-1, P3-2): each test names the mutant it kills.

// slowCountFS counts the opens of a volume and holds the first one for a moment, so connections that are not made to wait for it pile up behind it.
type slowCountFS struct {
	fs.FS
	n    *atomic.Int64
	once *sync.Once
}

func (c slowCountFS) Open(name string) (fs.File, error) {
	c.n.Add(1)
	c.once.Do(func() { time.Sleep(150 * time.Millisecond) })
	return c.FS.Open(name)
}

// swapFS is a volume that can be replaced under the provider.
type swapFS struct {
	mu  *sync.Mutex
	cur *fs.FS
}

func (s swapFS) Open(name string) (fs.File, error) {
	s.mu.Lock()
	f := *s.cur
	s.mu.Unlock()
	return f.Open(name)
}

func appsProvider(t *testing.T, tree fs.FS, clk *stepClock) *Provider {
	t.Helper()
	r := newExecRig(t, func(c *Config) {
		c.AppsFS = func(string) fs.FS { return tree }
		if clk != nil {
			c.Now = clk.Now
		}
	})
	return r.p
}

// A3: a clock that went back is a new check, not an old answer kept past its minute.
func TestAClockThatWentBackTakesANewCheck(t *testing.T) {
	clk := &stepClock{t: time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)}
	tree := goodTree()
	var mu sync.Mutex
	cur := fs.FS(tree)
	p := appsProvider(t, swapFS{&mu, &cur}, clk)
	tpl := workspace.Template{Apps: workspace.Apps{Agent: true, Volume: digestOf(t, tree)}}
	if err := p.checkAppsOncePerMinute(tpl); err != nil {
		t.Fatal(err)
	}
	changed := fstest.MapFS{}
	for k, v := range tree {
		changed[k] = v
	}
	changed["bin/cirak-ws-agent"] = &fstest.MapFile{Data: []byte("evil"), Mode: 0o755}
	mu.Lock()
	cur = changed
	mu.Unlock()
	clk.add(-time.Hour)
	if err := p.checkAppsOncePerMinute(tpl); err == nil {
		t.Error("a clock that went back an hour kept the answer of the old check")
	}
}

// A4: connections that arrive while the check runs wait for it: eight at once read the volume as many times as one does.
func TestConcurrentConnectionsShareTheOneWalk(t *testing.T) {
	tree := goodTree()
	tpl := workspace.Template{Apps: workspace.Apps{Agent: true, Volume: digestOf(t, tree)}}
	var one atomic.Int64
	p1 := appsProvider(t, slowCountFS{tree, &one, &sync.Once{}}, nil)
	if err := p1.checkAppsOncePerMinute(tpl); err != nil {
		t.Fatal(err)
	}
	var many atomic.Int64
	p8 := appsProvider(t, slowCountFS{tree, &many, &sync.Once{}}, nil)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := p8.checkAppsOncePerMinute(tpl); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if many.Load() != one.Load() || one.Load() == 0 {
		t.Errorf("eight concurrent connections read the volume %d times, one reads it %d", many.Load(), one.Load())
	}
}

// M1 and review P3-2: two templates never share an answer unless they ask the same of the volume: not with another pin, not with other enabled apps.
func TestTwoTemplatesNeverShareAnAnswerOfTheVolumeCheck(t *testing.T) {
	tree := fstest.MapFS{ // no code-server entrypoint
		"bin":              {Mode: fs.ModeDir | 0o755},
		"bin/cirak-ws-run": mf("w", 0o755),
		"bin/claude":       mf("c", 0o755),
	}
	good := digestOf(t, tree)
	var mu sync.Mutex
	cur := fs.FS(goodTree()) // the rig is built on a volume its own templates pin; the volume under test is put in after
	p := appsProvider(t, swapFS{&mu, &cur}, nil)
	mu.Lock()
	cur = tree
	mu.Unlock()
	if err := p.checkAppsOncePerMinute(workspace.Template{Apps: workspace.Apps{ClaudeCLI: true, Volume: good}}); err != nil {
		t.Fatal(err)
	}
	other := "sha256:" + string(bytes.Repeat([]byte{'0'}, 64))
	if err := p.checkAppsOncePerMinute(workspace.Template{Apps: workspace.Apps{ClaudeCLI: true, Volume: other}}); err == nil {
		t.Error("a template with another pin was accepted on the answer for the first")
	}
	if err := p.checkAppsOncePerMinute(workspace.Template{Apps: workspace.Apps{ClaudeCLI: true, CodeServer: true, Volume: good}}); err == nil {
		t.Error("a template that enables code-server was accepted on the answer for one that does not (its entrypoint is not in the volume)")
	}
}

// frames builds the daemon's stdout frames: n frames of size bytes.
func frames(n, size int) []byte {
	var b bytes.Buffer
	for i := 0; i < n; i++ {
		var h [8]byte
		h[0] = 1
		binary.BigEndian.PutUint32(h[4:], uint32(size))
		b.Write(h[:])
		b.Write(bytes.Repeat([]byte{byte(i)}, size))
	}
	return b.Bytes()
}

// M4 and M3: the stream is not read further while 256 KiB are unread (the literal, not the constant), and it goes on when the reader catches up.
func TestTheStreamIsHeldAt256KiBUnreadAndGoesOnWhenTheReaderCatchesUp(t *testing.T) {
	cli, srv := net.Pipe()
	defer srv.Close()
	const n, size = 100, 32 << 10
	data := frames(n, size)
	c := newRelayConn(cli, bytes.NewReader(data), func() {})
	defer c.Close()
	time.Sleep(300 * time.Millisecond)
	c.mu.Lock()
	held := c.qBytes
	c.mu.Unlock()
	if held > 256<<10+size {
		t.Errorf("%d bytes unread and the stream still read: the bound is 256 KiB and one frame", held)
	}
	if held < 256<<10 {
		t.Errorf("%d bytes held: the stream stopped early", held)
	}
	_ = c.SetReadDeadline(time.Now().Add(20 * time.Second))
	var got int
	b := make([]byte, 64<<10)
	for {
		k, err := c.Read(b)
		got += k
		if err != nil {
			if !errors.Is(err, io.EOF) {
				t.Fatalf("after %d bytes: %v", got, err)
			}
			break
		}
	}
	if got != n*size {
		t.Errorf("read %d of %d bytes", got, n*size)
	}
}

// M6: a reader that is already waiting is woken by a deadline set afterwards.
func TestAWaitingReaderIsWokenByItsDeadline(t *testing.T) {
	cli, srv := net.Pipe()
	defer srv.Close()
	pr, pw := io.Pipe() // a stream that says nothing
	defer pw.Close()
	c := newRelayConn(cli, pr, func() {})
	defer c.Close()
	res := make(chan error, 1)
	go func() { _, err := c.Read(make([]byte, 8)); res <- err }()
	time.Sleep(100 * time.Millisecond)
	_ = c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	select {
	case err := <-res:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("the waiting reader got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a waiting reader was not woken by its deadline")
	}
}
