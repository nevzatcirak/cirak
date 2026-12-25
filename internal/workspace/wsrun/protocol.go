// Package wsrun is ADR-038 U4 (a): the in-container wrapper that the Docker provider's Claude spawner (W4) execs instead of `claude`.
//
// The Engine API's exec has no call that signals or kills an exec instance, and the exec'd process lives in the rootless daemon's namespaces, where the Bridge cannot
// signal it. So the wrapper owns the child: it starts it in its own process group, forwards the Bridge's stop requests (SIGINT, SIGTERM, never a kill: ADR-021 section
// 4), enforces the run deadline itself, reaps every member of the child's group, and only then writes its reap marker and exits 0. The marker is necessary for the
// runner's release, never sufficient: a same-uid child can write the wrapper's own stderr and kill the wrapper, so the Bridge also needs the wrapper's normal exit and a
// witness from outside the container (review #1171 F1).
//
// The Bridge-to-wrapper direction (the exec's stdin) is framed, so a stop request can never be confused with the child's input and can still be sent after the child's
// stdin was closed: one type byte, a 4-byte big-endian length, the payload. The wrapper-to-Bridge direction is the exec's two streams: stdout is the child's stdout,
// byte for byte; stderr is the child's stderr with every record separator (0x1e) removed, followed by the wrapper's one marker line, which starts with 0x1e: the child
// cannot put a marker through its own stderr (it can through the wrapper's, see above).
package wsrun

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Frame types of the Bridge-to-wrapper stream.
const (
	FrameData byte = 'D' // payload: bytes for the child's stdin
	FrameEOF  byte = 'E' // close the child's stdin (the runner's CloseStdin)
	FrameInt  byte = 'I' // SIGINT to the child's process group (the interrupt)
	FrameTerm byte = 'T' // SIGTERM to the child's process group (the second escalation step)
)

// MaxFrame bounds one frame's payload.
const MaxFrame = 64 << 10

// Sep is the record separator that starts the marker; it is removed from everything the child writes to stderr.
const Sep = 0x1e

const markerHead = "\x1ecirak-ws-run reaped "

// MaxLeft bounds the count a marker may carry (a larger count is written as this number, and a larger one in a marker is not a marker).
const MaxLeft = 4096

// SandboxActive is the line the sandbox probe prints when bubblewrap could build its namespaces inside the container (ADR-038 U6).
const SandboxActive = "cirak-ws-run: sandbox active"

// AppendFrame appends one frame. A payload over MaxFrame is the caller's error: it must split it.
func AppendFrame(dst []byte, typ byte, payload []byte) []byte {
	var h [5]byte
	h[0] = typ
	binary.BigEndian.PutUint32(h[1:], uint32(len(payload)))
	return append(append(dst, h[:]...), payload...)
}

// ReadFrame reads one frame. A frame of an unknown type, or longer than MaxFrame, is an error (the wrapper treats it as a lost Bridge: it stops the child).
func ReadFrame(r io.Reader) (byte, []byte, error) {
	var h [5]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	switch h[0] {
	case FrameData, FrameEOF, FrameInt, FrameTerm:
	default:
		return 0, nil, errors.New("wsrun: unknown frame type")
	}
	n := binary.BigEndian.Uint32(h[1:])
	if n > MaxFrame || h[0] != FrameData && n != 0 {
		return 0, nil, errors.New("wsrun: bad frame length")
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(r, p); err != nil {
		return 0, nil, err
	}
	return h[0], p, nil
}

// Result is what the marker reports: the child's exit code (128+n for a signal), the signal number (0 for none) and whether the child's whole process group was
// reaped before the wrapper exited.
type Result struct {
	Code       int
	Signal     int
	GroupEmpty bool
	// Left is the number of live processes of the child's group that stayed after the child was reaped (D122): a dev server, a `nohup`, a `cmd &`. It is only ever counted when the group
	// stayed, and says nothing of a process outside the group (a `setsid`), which the Bridge sees from outside. Zero is "none counted", never "none".
	Left int
}

// Marker is the wrapper's last stderr line.
func Marker(r Result) string {
	g := "busy"
	if r.GroupEmpty {
		g = "empty"
	}
	if r.Left > 0 { // D122: the count follows only when something stayed; every other marker is the line it always was
		return fmt.Sprintf("%sexit=%d signal=%d group=%s left=%d\n", markerHead, r.Code, r.Signal, g, r.Left)
	}
	return fmt.Sprintf("%sexit=%d signal=%d group=%s\n", markerHead, r.Code, r.Signal, g)
}

// ParseMarker reads a marker line (with or without its newline). Anything else is not a marker.
func ParseMarker(line string) (Result, bool) {
	line = strings.TrimSuffix(line, "\n")
	if !strings.HasPrefix(line, markerHead) {
		return Result{}, false
	}
	f := strings.Fields(line[len(markerHead):])
	if len(f) != 3 && len(f) != 4 || !strings.HasPrefix(f[0], "exit=") || !strings.HasPrefix(f[1], "signal=") || !strings.HasPrefix(f[2], "group=") {
		return Result{}, false
	}
	left := 0
	if len(f) == 4 { // D122: `left=N`, N from 1 to MaxLeft, only on a busy group
		n, err := strconv.Atoi(strings.TrimPrefix(f[3], "left="))
		if !strings.HasPrefix(f[3], "left=") || err != nil || n < 1 || n > MaxLeft || f[2] != "group=busy" {
			return Result{}, false
		}
		left = n
	}
	code, err1 := strconv.Atoi(f[0][5:])
	sig, err2 := strconv.Atoi(f[1][7:])
	g := f[2][6:]
	if err1 != nil || err2 != nil || code < 0 || code > 255 || sig < 0 || sig > 64 || g != "empty" && g != "busy" {
		return Result{}, false
	}
	return Result{Code: code, Signal: sig, GroupEmpty: g == "empty", Left: left}, true
}
