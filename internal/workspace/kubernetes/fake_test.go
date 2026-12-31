package kubernetes

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// fakeAPI is an API server of the namespace cirak-workspaces over TLS: pods, claims (create, get, delete, list by label), pods/exec over a WebSocket. A pod runs as soon as it is
// made (or after pendingGets reads), a deleted pod is going for goneAfter reads, and every request is kept with its bearer token.

type fakeReq struct {
	Method, Path, Query, Auth string
	Body                      map[string]any
}

type fakeAPI struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	objs   map[string]map[string]map[string]any // resource -> name -> object
	reads  map[string]int                       // resource/name -> reads since made or deleted
	reqs   []fakeReq
	nextIP int
	// pendingGets is how many reads a new pod stays Pending; goneAfter is how many reads a deleted pod stays going.
	pendingGets, goneAfter int
	// fail answers this status (and a body with words that must never reach an error) to the requests whose "METHOD path" it matches.
	fail map[string]int
	// exec answers a command: stdout, stderr, and the status message of channel 3 (raw JSON); masked frames break the protocol on purpose.
	exec func(pod string, argv []string) (stdout, stderr, status string)
	// stream, when set, serves an exec with stdin (K8S-5): it reads the client's channel 0 as it comes (closed by v5's close signal) and writes channels 1 and 2 as it goes;
	// its return is the status of channel 3
	stream func(pod string, argv []string, stdin io.Reader, stdout, stderr io.Writer) (status string)
	// witness answers an exec in a pod's witness container (K8S-6b): its stdout and status
	witness     func(pod string, argv []string) (stdout, status string)
	badAccept   bool
	maskFrames  bool
	closeEarly  bool
	pingFirst   bool
	execProto   string
	fragmentOut bool
	// hang keeps the exec stream open with no status; bigFrame announces a frame over the client's bound; conflictOnce makes the next pod create find the pod made already
	// (a 409 after another call made it).
	hang, bigFrame, conflictOnce bool
	// secretRace makes the next create of the proxy secret meet a 409, after another call left this object under the name
	secretRace map[string]any
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{t: t, objs: map[string]map[string]map[string]any{"pods": {}, "persistentvolumeclaims": {}, "secrets": {}}, reads: map[string]int{}, nextIP: 10, fail: map[string]int{},
		execProto: protoV5}
	f.exec = func(string, []string) (string, string, string) { return "", "", `{"metadata":{},"status":"Success"}` }
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) client(token func() (string, error)) *Client {
	return newClient(f.srv.URL, f.srv.Client(), token)
}

func (f *fakeAPI) requests() []fakeReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeReq(nil), f.reqs...)
}

func (f *fakeAPI) object(resource, name string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.objs[resource][name]
}

func (f *fakeAPI) put(resource, name string, o map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objs[resource][name] = o
}

func (f *fakeAPI) count(method, pathPart string) int {
	n := 0
	for _, r := range f.requests() {
		if r.Method == method && strings.Contains(r.Path, pathPart) {
			n++
		}
	}
	return n
}

const nsPrefix = "/api/v1/namespaces/" + Namespace + "/"

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if r.Body != nil {
		raw, _ := io.ReadAll(r.Body)
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
		}
	}
	f.mu.Lock()
	f.reqs = append(f.reqs, fakeReq{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization"), Body: body})
	code := f.fail[r.Method+" "+r.URL.Path]
	f.mu.Unlock()
	if code != 0 {
		w.WriteHeader(code)
		_, _ = io.WriteString(w, `{"kind":"Status","message":"SECRET-API-WORDS internal detail"}`)
		return
	}
	if !strings.HasPrefix(r.URL.Path, nsPrefix) {
		http.Error(w, "SECRET-API-WORDS another namespace", http.StatusForbidden)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, nsPrefix), "/")
	res := parts[0]
	if _, ok := f.objs[res]; !ok {
		http.Error(w, "SECRET-API-WORDS not allowed", http.StatusForbidden)
		return
	}
	switch {
	case len(parts) == 3 && res == "pods" && parts[2] == "exec" && r.Method == http.MethodGet:
		f.serveExec(w, r, parts[1])
	case len(parts) == 1 && r.Method == http.MethodPost:
		f.create(w, res, body)
	case len(parts) == 1 && r.Method == http.MethodGet:
		f.list(w, res, r.URL.Query().Get("labelSelector"))
	case len(parts) == 2 && r.Method == http.MethodGet:
		f.get(w, res, parts[1])
	case len(parts) == 2 && r.Method == http.MethodDelete:
		f.delete(w, res, parts[1])
	default:
		http.Error(w, "SECRET-API-WORDS method", http.StatusMethodNotAllowed)
	}
}

func (f *fakeAPI) create(w http.ResponseWriter, res string, body map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	md, _ := body["metadata"].(map[string]any)
	name, _ := md["name"].(string)
	if md["namespace"] != Namespace || name == "" {
		http.Error(w, "SECRET-API-WORDS namespace", http.StatusBadRequest)
		return
	}
	if _, ok := f.objs[res][name]; ok {
		http.Error(w, `{"reason":"AlreadyExists"}`, http.StatusConflict)
		return
	}
	if res == "secrets" && f.secretRace != nil && strings.HasSuffix(name, "-proxy") {
		f.objs[res][name], f.secretRace = f.secretRace, nil
		http.Error(w, `{"reason":"AlreadyExists"}`, http.StatusConflict)
		return
	}
	if res == "pods" && f.conflictOnce {
		f.conflictOnce = false
		o := deepCopy(body)
		f.nextIP++
		o["status"] = map[string]any{"phase": "Running", "podIP": fmt.Sprintf("10.244.0.%d", f.nextIP), "conditions": []any{map[string]any{"type": "Ready", "status": "True"}}}
		f.objs[res][name] = o
		http.Error(w, `{"reason":"AlreadyExists"}`, http.StatusConflict)
		return
	}
	o := deepCopy(body)
	if res == "pods" {
		f.nextIP++
		o["status"] = map[string]any{"phase": "Pending"}
		o["_ip"] = fmt.Sprintf("10.244.0.%d", f.nextIP)
	} else {
		o["status"] = map[string]any{"phase": "Bound"}
	}
	if sd, ok := o["stringData"].(map[string]any); ok && res == "secrets" { // the API server keeps a Secret's values base64 under data
		d := map[string]any{}
		for k, v := range sd {
			d[k] = base64.StdEncoding.EncodeToString([]byte(v.(string)))
		}
		o["data"] = d
	}
	f.objs[res][name] = o
	f.reads[res+"/"+name] = 0
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(o)
}

// advance moves a pod on by one read: Pending to Running (with an address and Ready), going to gone.
func (f *fakeAPI) advance(res, name string) map[string]any {
	o, ok := f.objs[res][name]
	if !ok || res != "pods" {
		return o
	}
	k := res + "/" + name
	f.reads[k]++
	md := o["metadata"].(map[string]any)
	if md["deletionTimestamp"] != nil {
		if f.reads[k] > f.goneAfter {
			delete(f.objs[res], name)
			return nil
		}
		return o
	}
	if st := o["status"].(map[string]any); st["phase"] == "Pending" && f.reads[k] > f.pendingGets {
		o["status"] = map[string]any{"phase": "Running", "podIP": o["_ip"], "conditions": []any{map[string]any{"type": "Ready", "status": "True"}}}
	}
	return o
}

func (f *fakeAPI) get(w http.ResponseWriter, res, name string) {
	f.mu.Lock()
	o := f.advance(res, name)
	f.mu.Unlock()
	if o == nil {
		http.Error(w, `{"reason":"NotFound"}`, http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(o)
}

func (f *fakeAPI) delete(w http.ResponseWriter, res, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objs[res][name]
	if !ok {
		http.Error(w, `{"reason":"NotFound"}`, http.StatusNotFound)
		return
	}
	if res == "pods" && f.goneAfter > 0 {
		o["metadata"].(map[string]any)["deletionTimestamp"] = time.Now().UTC().Format(time.RFC3339)
		f.reads[res+"/"+name] = 0
	} else {
		delete(f.objs[res], name)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "status": "Success"})
}

func (f *fakeAPI) list(w http.ResponseWriter, res, selector string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	want := map[string]string{}
	for _, kv := range strings.Split(selector, ",") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			want[k] = v
		}
	}
	items := []any{}
	for _, o := range f.objs[res] {
		l, _ := o["metadata"].(map[string]any)["labels"].(map[string]any)
		ok := true
		for k, v := range want {
			ok = ok && l[k] == v
		}
		if ok {
			items = append(items, o)
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"kind": "List", "items": items})
}

func deepCopy(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

// serveExec is the API server's side of pods/exec: the upgrade, then the output on channels 1 and 2 and the status on channel 3, in server frames (unmasked).
func (f *fakeAPI) serveExec(w http.ResponseWriter, r *http.Request, pod string) {
	if r.Header.Get("Upgrade") != "websocket" || r.Header.Get("Sec-WebSocket-Version") != "13" || !strings.Contains(r.Header.Get("Sec-WebSocket-Protocol"), protoV5) {
		http.Error(w, "not a websocket", http.StatusBadRequest)
		return
	}
	// the kubelet's exec route declares no media type, so go-restful (v3.14 matchesAccept) routes it only for an Accept of */* (or none) and answers 406 to anything
	// else; the API server passes that answer back (task #2623: the kind job's exec was 406 with Accept: application/json)
	if acc := r.Header.Get("Accept"); acc != "" && !strings.Contains(acc, "*/*") {
		http.Error(w, "SECRET-API-WORDS not acceptable", http.StatusNotAcceptable)
		return
	}
	q := r.URL.Query()
	if q.Get("stdin") == "true" {
		f.serveStream(w, r, pod)
		return
	}
	container := q.Get("container")
	if container != "workspace" && container != "witness" || q.Get("stdout") != "true" || q.Get("stderr") != "true" || q.Has("stdin") || q.Has("tty") {
		http.Error(w, "SECRET-API-WORDS bad exec", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	run, bad, mask, early, ping, proto, frag := f.exec, f.badAccept, f.maskFrames, f.closeEarly, f.pingFirst, f.execProto, f.fragmentOut
	hang, big := f.hang, f.bigFrame
	f.mu.Unlock()
	if container == "witness" {
		f.mu.Lock()
		h := f.witness
		f.mu.Unlock()
		if h == nil {
			h = func(string, []string) (string, string) { return "", `{"status":"Failure","reason":"InternalError"}` }
		}
		run = func(pod string, argv []string) (string, string, string) { out, st := h(pod, argv); return out, "", st }
	}
	stdout, stderr, status := run(pod, q["command"])
	sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	if bad {
		accept = wrongAccept(accept)
	}
	conn, rw, err := w.(http.Hijacker).Hijack()
	if err != nil {
		f.t.Error(err)
		return
	}
	defer conn.Close()
	fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\nSec-WebSocket-Protocol: %s\r\n\r\n", accept, proto)
	if ping {
		serverFrame(rw.Writer, true, opPing, []byte("hi"), false)
	}
	var send func(ch byte, s string)
	send = func(ch byte, s string) {
		if s == "" {
			return
		}
		for len(s) > frameMax-1 { // the API server sends a long output in pieces, each a message of its channel
			send(ch, s[:frameMax-1])
			s = s[frameMax-1:]
		}
		msg := append([]byte{ch}, s...)
		if frag && len(msg) > 2 {
			serverFrame(rw.Writer, false, opBinary, msg[:2], mask)
			serverFrame(rw.Writer, true, opContinue, msg[2:], mask)
			return
		}
		serverFrame(rw.Writer, true, opBinary, msg, mask)
	}
	if big { // a binary frame of 2 MiB is announced; its bytes never come
		_ = rw.WriteByte(0x82)
		_ = rw.WriteByte(127)
		_ = binary.Write(rw.Writer, binary.BigEndian, uint64(2<<20))
		_ = rw.Flush()
		time.Sleep(2 * time.Second)
		return
	}
	if hang {
		_ = rw.Flush()
		time.Sleep(3 * time.Second)
		return
	}
	send(chanStdout, stdout)
	send(chanStderr, stderr)
	if early {
		serverFrame(rw.Writer, true, opClose, []byte{0x03, 0xe8}, false)
	} else {
		send(chanStatus, status)
	}
	_ = rw.Flush()
	if ping { // the client's pong comes back masked
		br := bufio.NewReader(rw.Reader)
		h := make([]byte, 2)
		if _, err := io.ReadFull(br, h); err == nil && (h[0]&0x0f != opPong || h[1]&0x80 == 0) {
			f.t.Errorf("the client did not answer the ping with a masked pong: %x", h)
		}
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _ = io.Copy(io.Discard, rw.Reader)
}

func serverFrame(w *bufio.Writer, fin bool, op byte, p []byte, mask bool) {
	b0 := op
	if fin {
		b0 |= 0x80
	}
	_ = w.WriteByte(b0)
	m := byte(0)
	if mask {
		m = 0x80
	}
	switch {
	case len(p) < 126:
		_ = w.WriteByte(m | byte(len(p)))
	case len(p) < 1<<16:
		_ = w.WriteByte(m | 126)
		_ = binary.Write(w, binary.BigEndian, uint16(len(p)))
	default:
		_ = w.WriteByte(m | 127)
		_ = binary.Write(w, binary.BigEndian, uint64(len(p)))
	}
	if mask {
		_, _ = w.Write([]byte{1, 2, 3, 4})
		q := make([]byte, len(p))
		for i := range p {
			q[i] = p[i] ^ []byte{1, 2, 3, 4}[i%4]
		}
		p = q
	}
	_, _ = w.Write(p)
}

// rig is a provider over the fake API with two templates: go-worker (egress hosts, so a proxy) and offline (none).
type rig struct {
	f      *fakeAPI
	p      *Provider
	tokens int
	mu     sync.Mutex
}

const (
	testBridge = "0123456789abcdef0123456789abcdef"
	testImage  = "registry.example/ws@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	testProxy  = "registry.example/proxy@sha256:2222222222222222222222222222222222222222222222222222222222222222"
	wsA        = workspace.ID("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa")
	wsB        = workspace.ID("ws_bbbbbbbbbbbbbbbbbbbbbbbbbb")
)

func templates(t *testing.T) *workspace.Templates {
	t.Helper()
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{` +
		`"go-worker":{"image":"` + testImage + `","harnesses":["opencode"],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,"egress":["proxy.golang.org","github.com"]},` +
		`"offline":{"image":"` + testImage + `","harnesses":["opencode"],"cpus":1,"memory_mib":512,"pids":256,"disk_gib":5,"egress":[]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func newRig(t *testing.T, mod func(*Config)) *rig {
	t.Helper()
	r := &rig{f: newFakeAPI(t)}
	cfg := Config{BridgeID: testBridge, Templates: templates(t), ProxyImage: testProxy, Poll: time.Millisecond, Wait: 5 * time.Second}
	if mod != nil {
		mod(&cfg)
	}
	p, err := New(r.f.client(func() (string, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.tokens++
		return fmt.Sprintf("token-%d", r.tokens), nil
	}), cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.p = p
	return r
}

func spec(id workspace.ID, tmpl string) workspace.Spec {
	return workspace.Spec{ID: id, Root: "/srv/projects/api", Template: tmpl}
}

func b64Lines(der []byte) string {
	s := base64.StdEncoding.EncodeToString(der)
	var b strings.Builder
	for len(s) > 64 {
		b.WriteString(s[:64] + "\n")
		s = s[64:]
	}
	b.WriteString(s + "\n")
	return b.String()
}

// serveStream is an exec with stdin: the client's frames must be masked; channel 0 is stdin, the message {255, 0} closes it (v5), anything else on the way is an error of
// the test. The handler's writes go out as server frames under one lock.
func (f *fakeAPI) serveStream(w http.ResponseWriter, r *http.Request, pod string) {
	q := r.URL.Query()
	f.mu.Lock()
	h, proto := f.stream, f.execProto
	f.mu.Unlock()
	if h == nil || q.Get("container") != "workspace" || q.Has("tty") {
		http.Error(w, "SECRET-API-WORDS bad exec", http.StatusBadRequest)
		return
	}
	sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + wsGUID))
	conn, rw, err := w.(http.Hijacker).Hijack()
	if err != nil {
		f.t.Error(err)
		return
	}
	defer conn.Close()
	fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\nSec-WebSocket-Protocol: %s\r\n\r\n",
		base64.StdEncoding.EncodeToString(sum[:]), proto)
	_ = rw.Flush()
	var wmu sync.Mutex
	out := func(ch byte) io.Writer {
		return writerFunc(func(p []byte) (int, error) {
			wmu.Lock()
			defer wmu.Unlock()
			serverFrame(rw.Writer, true, opBinary, append([]byte{ch}, p...), false)
			return len(p), rw.Flush()
		})
	}
	pr, pw := io.Pipe()
	go func() {
		for {
			op, payload, masked, err := readClientFrame(rw.Reader)
			if err != nil {
				pw.CloseWithError(err)
				return
			}
			if !masked {
				f.t.Error("a client frame that is not masked")
			}
			switch {
			case op == opClose:
				pw.Close()
				return
			case op == opBinary && len(payload) > 0 && payload[0] == 0:
				if _, err := pw.Write(payload[1:]); err != nil {
					return
				}
			case op == opBinary && len(payload) == 2 && payload[0] == 255 && payload[1] == 0:
				pw.Close()
			case op == opPong:
			default:
				f.t.Errorf("an unexpected client frame: op %x %x", op, payload)
			}
		}
	}()
	status := h(pod, q["command"], pr, out(chanStdout), out(chanStderr))
	wmu.Lock()
	serverFrame(rw.Writer, true, opBinary, append([]byte{chanStatus}, status...), false)
	_ = rw.Flush()
	wmu.Unlock()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _ = io.Copy(io.Discard, pr)
}

// readClientFrame reads one whole client frame and unmasks it.
func readClientFrame(r io.Reader) (byte, []byte, bool, error) {
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, false, err
	}
	op, masked := h[0]&0x0f, h[1]&0x80 != 0
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, nil, false, err
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, nil, false, err
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	var key [4]byte
	if masked {
		if _, err := io.ReadFull(r, key[:]); err != nil {
			return 0, nil, false, err
		}
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(r, p); err != nil {
		return 0, nil, false, err
	}
	for i := range p {
		p[i] ^= key[i%4]
	}
	return op, p, masked, nil
}

// wrongAccept is an accept value that is never the right one. The old fake wrote "x" over the first letter, and a base64 value starts with "x" once in 64 keys: the "wrong" accept was then
// the right one and the exec went through (PAIR-ANSWER-LOST #2742, the fourth: "a wrong accept: 0 <nil>").
func wrongAccept(accept string) string {
	if accept[0] == 'x' {
		return "y" + accept[1:]
	}
	return "x" + accept[1:]
}
