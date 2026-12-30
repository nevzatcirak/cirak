package kubernetes

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// pods/exec over a WebSocket (RFC 6455) with the API server's channel protocol: every message starts with its channel, 1 stdout, 2 stderr, 3 the status that ends the
// command. v5.channel.k8s.io (Kubernetes 1.30 and later) is asked first, v4 after it; both carry the exit code the same way on channel 3.

const (
	wsGUID       = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	protoV5      = "v5.channel.k8s.io"
	protoV4      = "v4.channel.k8s.io"
	frameMax     = 1 << 20 // one frame of the server: the API server sends output in small pieces
	messageMax   = 4 << 20
	chanStdout   = 1
	chanStderr   = 2
	chanStatus   = 3
	chanStdin    = 0
	chanClose    = 255 // v5: {255, n} closes channel n
	stdinChunk   = 32 << 10
	opContinue   = 0x0
	opText       = 0x1
	opBinary     = 0x2
	opClose      = 0x8
	opPing       = 0x9
	opPong       = 0xa
	maxArgvBytes = 64 << 10
)

var errProtocol = errors.New("kubernetes: the exec stream broke the protocol")

// exec runs argv in container of pod and returns its exit code. An error is a stream that did not end with a status: the command's result is then unknown. With stdin
// (K8S-5) the input goes out on channel 0 while the output comes back, and its end is v5's close signal: v4 cannot close stdin, so stdin needs v5.
func (c *Client) exec(ctx context.Context, pod, container string, argv []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	n := 0
	q := url.Values{"container": {container}, "stdout": {"true"}, "stderr": {"true"}}
	if stdin != nil {
		q.Set("stdin", "true")
	}
	for _, a := range argv {
		n += len(a)
		q.Add("command", a)
	}
	if n > maxArgvBytes {
		return -1, errors.New("kubernetes: the command is too long")
	}
	req, err := c.request(ctx, http.MethodGet, objectPath("pods", pod)+"/exec", q, nil)
	if err != nil {
		return -1, err
	}
	var k [16]byte
	if _, err := rand.Read(k[:]); err != nil {
		return -1, err
	}
	key := base64.StdEncoding.EncodeToString(k[:])
	// the kubelet's exec route declares no media type: go-restful routes it only for an Accept of */*, and answers 406 to application/json, which the API server
	// passes back (task #2623, found by the kind job). The stream is not JSON; the status frame on channel 3 is read as JSON whatever the header says.
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", key)
	req.Header.Set("Sec-WebSocket-Protocol", protoV5+", "+protoV4)
	resp, err := c.http.Do(req)
	if err != nil {
		return -1, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		resp.Body.Close()
		return -1, &apiError{status: resp.StatusCode}
	}
	rwc, ok := resp.Body.(io.ReadWriteCloser)
	if !ok {
		resp.Body.Close()
		return -1, errProtocol
	}
	defer rwc.Close()
	sum := sha1.Sum([]byte(key + wsGUID))
	if !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") || resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		return -1, errProtocol
	}
	proto := resp.Header.Get("Sec-WebSocket-Protocol")
	if proto != protoV5 && proto != protoV4 || stdin != nil && proto != protoV5 {
		return -1, errProtocol
	}
	stop := context.AfterFunc(ctx, func() { rwc.Close() })
	defer stop()
	ws := &wsConn{r: bufio.NewReader(rwc), w: rwc}
	if stdin != nil {
		go ws.feed(stdin)
	}
	code, err := ws.run(stdout, stderr)
	ws.close()
	if ctx.Err() != nil {
		return -1, ctx.Err()
	}
	return code, err
}

type wsConn struct {
	r  *bufio.Reader
	w  io.Writer
	mu sync.Mutex
}

// run reads messages until the status; output after the status is not read.
func (ws *wsConn) run(stdout, stderr io.Writer) (int, error) {
	for {
		op, msg, err := ws.message()
		if err != nil {
			return -1, err
		}
		if op == opClose {
			return -1, errProtocol // closed before the status
		}
		if len(msg) == 0 {
			continue
		}
		data := msg[1:]
		switch msg[0] {
		case chanStdout:
			if stdout != nil {
				if _, err := stdout.Write(data); err != nil {
					return -1, err
				}
			}
		case chanStderr:
			if stderr != nil {
				if _, err := stderr.Write(data); err != nil {
					return -1, err
				}
			}
		case chanStatus:
			return exitCode(data)
		default: // stdin's channel 0 or the resize channel 4 never come from the server; an unknown channel is dropped
		}
	}
}

// message reads one whole message, answering pings on the way.
func (ws *wsConn) message() (byte, []byte, error) {
	var msg []byte
	var first byte
	for {
		fin, op, payload, err := ws.frame()
		if err != nil {
			return 0, nil, err
		}
		switch op {
		case opPing:
			if err := ws.send(opPong, payload); err != nil {
				return 0, nil, err
			}
			continue
		case opPong:
			continue
		case opClose:
			return opClose, nil, nil
		case opText, opBinary:
			if msg != nil {
				return 0, nil, errProtocol
			}
			first, msg = op, append([]byte{}, payload...)
		case opContinue:
			if msg == nil {
				return 0, nil, errProtocol
			}
			msg = append(msg, payload...)
		default:
			return 0, nil, errProtocol
		}
		if len(msg) > messageMax {
			return 0, nil, errProtocol
		}
		if fin {
			return first, msg, nil
		}
	}
}

// frame reads one frame. A server's frame is never masked (RFC 6455 5.1); a control frame is short and whole.
func (ws *wsConn) frame() (bool, byte, []byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(ws.r, h[:]); err != nil {
		return false, 0, nil, err
	}
	fin, op, masked := h[0]&0x80 != 0, h[0]&0x0f, h[1]&0x80 != 0
	if h[0]&0x70 != 0 || masked {
		return false, 0, nil, errProtocol
	}
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(ws.r, b[:]); err != nil {
			return false, 0, nil, err
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(ws.r, b[:]); err != nil {
			return false, 0, nil, err
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if n > frameMax || op >= opClose && (n > 125 || !fin) {
		return false, 0, nil, errProtocol
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(ws.r, p); err != nil {
		return false, 0, nil, err
	}
	return fin, op, p, nil
}

// feed copies the input onto channel 0 in pieces and then closes it (v5). A read error closes it too: the command then sees an end of input, and its status says the rest.
// A write that fails means the stream is gone; run reports that.
func (ws *wsConn) feed(in io.Reader) {
	buf := make([]byte, 1+stdinChunk)
	buf[0] = chanStdin
	for {
		n, err := in.Read(buf[1:])
		if n > 0 {
			if ws.send(opBinary, buf[:1+n]) != nil {
				return
			}
		}
		if err != nil {
			_ = ws.send(opBinary, []byte{chanClose, chanStdin})
			return
		}
	}
}

// send writes one masked frame (a client's frames are always masked); a control frame is at most 125 bytes.
func (ws *wsConn) send(op byte, payload []byte) error {
	if op >= opClose && len(payload) > 125 || len(payload) > 1+stdinChunk {
		return errProtocol
	}
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	b := make([]byte, 0, 14+len(payload))
	b = append(b, 0x80|op)
	switch n := len(payload); {
	case n < 126:
		b = append(b, 0x80|byte(n))
	default: // at most 1+stdinChunk, so two bytes of length always suffice
		b = append(b, 0x80|126, byte(n>>8), byte(n))
	}
	b = append(b, mask[:]...)
	for i, c := range payload {
		b = append(b, c^mask[i%4])
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	_, err := ws.w.Write(b)
	return err
}

func (ws *wsConn) close() { _ = ws.send(opClose, []byte{0x03, 0xe8}) } // 1000, normal closure; best effort

// exitCode reads the status of channel 3: Success is 0; a NonZeroExitCode failure carries the code as the message of its ExitCode cause; any other failure is an error.
func exitCode(raw []byte) (int, error) {
	var st struct {
		Status  string `json:"status"`
		Reason  string `json:"reason"`
		Details struct {
			Causes []struct {
				Reason  string `json:"reason"`
				Message string `json:"message"`
			} `json:"causes"`
		} `json:"details"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return -1, errProtocol
	}
	if st.Status == "Success" {
		return 0, nil
	}
	if st.Status == "Failure" && st.Reason == "NonZeroExitCode" {
		for _, c := range st.Details.Causes {
			if c.Reason == "ExitCode" {
				if n, err := strconv.Atoi(c.Message); err == nil && n > 0 && n < 256 {
					return n, nil
				}
			}
		}
	}
	return -1, errors.New("kubernetes: the command could not be run")
}
