package docker

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// ADR-038 A3 UP1 through the fake daemon: an exec whose command is the wrapper's `relay <port>` runs the REAL wrapper in the fake's process, with the container's loopback
// port answered by a listener of the test (the fake's relayDial), and the bytes cross the upgraded, multiplexed stream both ways. Nothing selects this for a workspace (UP2).

type relayDialLog struct {
	mu    sync.Mutex
	asked []string
	to    string
}

func (l *relayDialLog) dial(network, addr string) (net.Conn, error) {
	l.mu.Lock()
	l.asked = append(l.asked, network+" "+addr)
	to := l.to
	l.mu.Unlock()
	if addr != "127.0.0.1:4096" && addr != "127.0.0.1:8080" {
		return nil, errors.New("not a port of the closed list")
	}
	return net.Dial("tcp", to)
}

func (l *relayDialLog) calls() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.asked...)
}

// relayOut is what the exec's stream carried out: stdout bytes and the largest stdout frame.
type relayOut struct {
	mu  sync.Mutex
	out bytes.Buffer
	max int
}

func (o *relayOut) stdout() ([]byte, int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]byte(nil), o.out.Bytes()...), o.max
}

func (r *execRig) relayExec(t *testing.T, cmd ...string) (net.Conn, *relayOut, string) {
	t.Helper()
	ctx := context.Background()
	id, err := r.p.eng.CreateExec(ctx, ContainerName(wsA), ExecBody{AttachStdin: true, AttachStdout: true, AttachStderr: true, WorkingDir: "/home/ws", Cmd: cmd})
	if err != nil {
		t.Fatal(err)
	}
	conn, br, err := r.p.eng.StartExec(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	o := &relayOut{}
	go func() {
		_ = demux(br, func(stream byte, p []byte) error {
			if stream != 1 {
				return nil
			}
			o.mu.Lock()
			defer o.mu.Unlock()
			if len(p) > o.max {
				o.max = len(p)
			}
			o.out.Write(p)
			return nil
		})
	}()
	return conn, o, id
}

func TestARelayExecCarriesAMebibyteBothWaysThroughTheFakeDaemon(t *testing.T) {
	r := newExecRig(t, nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback:", err)
	}
	defer ln.Close()
	dl := &relayDialLog{to: ln.Addr().String()}
	r.d.Mu.Lock()
	r.d.RelayDial = dl.dial
	r.d.Mu.Unlock()
	up, down := make([]byte, 1<<20), make([]byte, 1<<20)
	_, _ = rand.Read(up)
	_, _ = rand.Read(down)
	got := make(chan []byte, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			got <- nil
			return
		}
		defer c.Close()
		// both directions are full at the same time: the answer goes out while the input comes in, and this side closes only when its whole answer is written. (The first version closed
		// as soon as it had read the input: a close that landed while the 1 MiB answer was still on its way cut it, and the stream "did not carry 1 MiB out" on a loaded runner: PAIR-ANSWER-LOST #2742.
		// The relay is not at fault: its two pumps are independent, neither waits for the other to copy; closing is another matter: the close of one end ends both.)
		wrote := make(chan error, 1)
		go func() { _, err := c.Write(down); wrote <- err }()
		b := make([]byte, len(up))
		if _, err := io.ReadFull(c, b); err != nil {
			got <- nil
			return
		}
		got <- b
		if err := <-wrote; err != nil {
			t.Errorf("the server could not write its answer: %v", err)
		}
	}()
	conn, o, id := r.relayExec(t, WrapperPath, "relay", "4096")
	go func() { _, _ = conn.Write(up) }()
	select {
	case b := <-got:
		if !bytes.Equal(b, up) {
			t.Error("the server got other bytes than the stream carried in")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the server did not get 1 MiB")
	case <-r.exited(id):
		t.Fatal("the exec ended before 1 MiB crossed")
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if b, _ := o.stdout(); len(b) >= len(down) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stream did not carry 1 MiB out")
		}
	}
	b, max := o.stdout()
	if !bytes.Equal(b, down) {
		t.Error("the stdout frames are not the bytes the server sent")
	}
	if max > maxMuxFrame/8 || max == 0 { // the relay writes in small chunks, far under the 1 MiB frame the engine accepts
		t.Errorf("largest frame %d", max)
	}
	if c := dl.calls(); len(c) != 1 || c[0] != "tcp 127.0.0.1:4096" {
		t.Errorf("dialled %v", c)
	}
	if a := r.d.RelayExecs(); len(a) != 1 {
		t.Errorf("relay execs %v", a)
	}
	_ = conn.Close() // the client ends: the relay ends and the exec is over
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		i, err := r.p.eng.InspectExec(context.Background(), id)
		if err == nil && !i.Running && i.ExitCode == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the exec did not end with 0: %+v %v", i, err)
		}
	}
}

// Any other command line of the relay is refused inside the container with 125 and nothing is dialled, whatever reaches the exec.
func TestARelayExecWithAnotherPortOrArgumentIsRefusedThroughTheFakeDaemon(t *testing.T) {
	r := newExecRig(t, nil)
	dl := &relayDialLog{to: "127.0.0.1:1"}
	r.d.Mu.Lock()
	r.d.RelayDial = dl.dial
	r.d.Mu.Unlock()
	for _, cmd := range [][]string{
		{WrapperPath, "relay", "22"}, {WrapperPath, "relay", "4096", "x"}, {WrapperPath, "relay", "127.0.0.1:4096"}, {WrapperPath, "relay"}, {WrapperPath, "relay", "localhost"},
	} {
		conn, _, id := r.relayExec(t, cmd...)
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			i, err := r.p.eng.InspectExec(context.Background(), id)
			if err == nil && !i.Running {
				if i.ExitCode != 125 {
					t.Errorf("%v: exit %d", cmd, i.ExitCode)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%v: the exec did not end", cmd)
			}
		}
		conn.Close()
	}
	if c := dl.calls(); len(c) != 0 {
		t.Errorf("dialled %v", c)
	}
}

// exited is closed when the exec is no longer running.
func (r *execRig) exited(id string) <-chan struct{} {
	c := make(chan struct{})
	go func() {
		defer close(c)
		for {
			i, err := r.p.eng.InspectExec(context.Background(), id)
			if err != nil || !i.Running {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	return c
}
