//go:build !linux

package wsrun

import (
	"io"
	"time"
)

// The wrapper runs inside a Linux container only.
func run(time.Duration, string, []string, Options) int {
	return startFailed(Options{}, nil)
}

func startFailed(o Options, _ error) int {
	if o.Stderr != nil {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: Linux only\n")
	}
	return 127
}

func probe(o Options) int {
	if o.Stderr != nil {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: sandbox not active: Linux only\n")
	}
	return 1
}

func serveCode(_ []string, o Options) int {
	if o.Stderr != nil {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: Linux only\n")
	}
	return 127
}

func idle(_ []string, o Options) int {
	if o.Stderr != nil {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: Linux only\n")
	}
	return 127
}

func clean(_ []string, o Options) int {
	if o.Stderr != nil {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: Linux only\n")
	}
	return 127
}

func bundle(_ []string, o Options) int {
	if o.Stderr != nil {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: Linux only\n")
	}
	return 127
}

func catchUp(_ []string, o Options) int {
	if o.Stderr != nil {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: Linux only\n")
	}
	return 127
}

func export(_ []string, o Options) int {
	if o.Stderr != nil {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: Linux only\n")
	}
	return 127
}

func tree(_ []string, o Options) int {
	if o.Stderr != nil {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: Linux only\n")
	}
	return 127
}

func read(_ []string, o Options) int {
	if o.Stderr != nil {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: Linux only\n")
	}
	return 127
}
