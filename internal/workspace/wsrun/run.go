package wsrun

import (
	"io"
	"time"
)

// Options is the wrapper's world: in the container it is the process's own (Main); tests and the fake daemon give their own.
type Options struct {
	Env    []string // the child's environment, exactly
	Dir    string   // the child's working directory
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Grace is the pause between SIGINT and SIGTERM when the wrapper stops the child itself (deadline, lost Bridge). Zero means 10 s.
	Grace time.Duration
	// GroupWait bounds how long the wrapper waits for the child's process group to empty after the child exited. Zero means 5 s.
	GroupWait time.Duration
	// Bwrap, Socat and ProbeCmd are the sandbox probe's tools (ADR-038 U6): bubblewrap, socat and the command run inside the probe sandbox.
	Bwrap, Socat string
	ProbeCmd     []string
}

// Run is the wrapper. argv is `run --deadline-seconds N -- /abs/claude args...` or `probe-sandbox`. It returns the process's exit code.
func Run(argv []string, o Options) int {
	return 125 // W4 RED stub
}
