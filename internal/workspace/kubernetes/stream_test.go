package kubernetes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"strings"
	"testing"
	"time"
)

// K8S-5 (task #2640): pods/exec with stdin. The input goes out on channel 0 in masked frames of any length, ends with v5's close signal, and the output and the exit code
// come back while the command reads; a server that offers only v4 cannot close stdin, so stdin is refused there instead of hanging.
func TestExecWithStdinStreamsBothWaysAndClosesTheInput(t *testing.T) {
	r := newRig(t, nil)
	in := bytes.Repeat([]byte("0123456789abcdef"), 200<<10/16) // 200 KiB: frames of the extended lengths
	r.f.stream = func(pod string, argv []string, stdin io.Reader, stdout, stderr io.Writer) string {
		if pod != "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa" || strings.Join(argv, " ") != "tar -x -C /work" {
			return `{"status":"Failure","reason":"InternalError"}`
		}
		h := sha256.New()
		n, err := io.Copy(h, stdin) // returns only at the close signal
		if err != nil {
			return `{"status":"Failure","reason":"InternalError"}`
		}
		_, _ = io.WriteString(stdout, "read "+strings.Repeat("x", int(n%7)))
		_, _ = stderr.Write(h.Sum(nil)[:4])
		return `{"metadata":{},"status":"Failure","reason":"NonZeroExitCode","details":{"causes":[{"reason":"ExitCode","message":"3"}]}}`
	}
	var out, errb bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	code, err := r.p.c.exec(ctx, "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa", "workspace", []string{"tar", "-x", "-C", "/work"}, bytes.NewReader(in), &out, &errb)
	sum := sha256.Sum256(in)
	if err != nil || code != 3 || out.String() != "read "+strings.Repeat("x", len(in)%7) || !bytes.Equal(errb.Bytes(), sum[:4]) {
		t.Errorf("exit %d %v; stdout %q stderr %x", code, err, out.String(), errb.Bytes())
	}
	r.f.execProto = protoV4
	if _, err := r.p.c.exec(ctx, "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa", "workspace", []string{"tar", "-x", "-C", "/work"}, strings.NewReader("x"), nil, nil); err == nil {
		t.Error("stdin over v4, which cannot close it")
	}
}
