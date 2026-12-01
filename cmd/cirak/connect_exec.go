package main

import (
	"context"
	"io"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// execTunnel is the production tunnelProc: one child process, started without a shell, with the filtered
// environment, no standard input, and its two output streams merged into one pipe that connect reads as data.
type execTunnel struct {
	cmd  *exec.Cmd
	out  *io.PipeReader
	done chan struct{}
	err  error
	once sync.Once
}

func execTunnelStarter(_ context.Context, bin string, args, env []string) (tunnelProc, error) {
	pr, pw := io.Pipe()
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = pw, pw
	cmd.Stdin = nil
	if err := cmd.Start(); err != nil {
		pw.Close()
		return nil, err
	}
	t := &execTunnel{cmd: cmd, out: pr, done: make(chan struct{})}
	go func() {
		t.err = cmd.Wait()
		pw.Close()
		close(t.done)
	}()
	return t, nil
}

func (t *execTunnel) Output() io.Reader { return t.out }

func (t *execTunnel) Wait() error {
	<-t.done
	return t.err
}

func (t *execTunnel) Stop() {
	t.once.Do(func() {
		if t.cmd.Process == nil {
			return
		}
		_ = t.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-t.done:
		case <-time.After(3 * time.Second):
			_ = t.cmd.Process.Kill()
			<-t.done
		}
	})
}
