package publish

import (
	"crypto/tls"
	"io"
	"net"
	"strconv"
	"testing"
	"time"
)

// FLAKE-PUBLISH-SLOW (task #2483): the "slow" GitHub of these tests stands for an answer that never comes in time. When the client gives up at its deadline, it closes its TLS
// connection: Go's tls.Conn.Close sends close_notify FIRST and closes the socket after. The server reads that alert as the end of the request and cancels the handler's context;
// a handler that then returns normally writes an empty "200 OK", and when that answer reaches the client before its socket is closed, Go's transport hands it over as a
// response that raced the close (net/http transport.go, persistConn.roundTrip, the pcClosed case). create reads that 200 as "not 201": publish_pr_bad_answer (CI run 52503601215
// attempt 1, 0.47 s, under -race). Here the same sequence without timing: the request, then close_notify alone (CloseWrite), then a read. The slow GitHub must write nothing:
// a real GitHub does not answer a request whose client has gone.
func TestTheSlowGitHubWritesNothingWhenItsClientGivesUp(t *testing.T) {
	f := newFakeGH(t)
	f.create = "slow"
	raw, err := net.Dial("tcp", f.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c := tls.Client(raw, &tls.Config{RootCAs: f.pool, ServerName: "api.github.com", MinVersion: tls.VersionTLS12})
	defer c.Close()
	body := `{"title":"t","head":"feat/cirak-main","base":"main","body":"","draft":true}`
	req := "POST /repos/org/repo/pulls HTTP/1.1\r\nHost: api.github.com\r\nAuthorization: Bearer " + ghToken + "\r\nContent-Type: application/json\r\nContent-Length: " +
		strconv.Itoa(len(body)) + "\r\n\r\n" + body
	if _, err := io.WriteString(c, req); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseWrite(); err != nil { // the client's deadline: close_notify, as tls.Conn.Close sends it before it closes the socket
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	got, _ := io.ReadAll(c)
	if len(got) != 0 {
		n := len(got)
		if n > 40 {
			n = 40
		}
		t.Fatalf("the slow GitHub answered a client that had given up: %q", got[:n])
	}
}
