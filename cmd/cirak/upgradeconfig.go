package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

// This runs the program the upgrade has verified and extracted, and nothing else: it is in its own file because upgrade.go never runs a program (TestUpgradeNeverRunsCosignFromThePath).

// execNewConfigCheck writes the new program into a private directory, runs `config check` with the upgrade's own environment (a nil Env is the process's) and removes it. An output over the bound is cut; the exit code is the answer.
func execNewConfigCheck(ctx context.Context, binary []byte) configAnswer {
	dir, err := os.MkdirTemp("", "cirak-upgrade-check-")
	if err != nil {
		return configAnswer{Err: err}
	}
	defer os.RemoveAll(dir)
	exe := filepath.Join(dir, "cirak")
	if err := os.WriteFile(exe, binary, 0o700); err != nil {
		return configAnswer{Err: err}
	}
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, exe, "config", "check")
	cmd.Stdout, cmd.Stderr = &limitedWriter{w: &out, n: 64 << 10}, io.Discard
	err = cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return configAnswerOf(0, out.String())
	case errors.As(err, &ee):
		return configAnswerOf(ee.ExitCode(), out.String())
	}
	return configAnswer{Err: err}
}

// limitedWriter keeps the first n bytes and drops the rest without failing the writer.
type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := len(p)
		if k > l.n {
			k = l.n
		}
		l.w.Write(p[:k])
		l.n -= k
	}
	return len(p), nil
}
