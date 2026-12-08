//go:build linux

package admin

import (
	"context"
	"os"
	"testing"
)

// R985-FIX-1 (#988, review #986 A finding 6): the hello request is exactly {"op":"hello"} on the server side too.
func TestHelloWithExtraFieldsIsRefused(t *testing.T) {
	h := start(t, os.Geteuid(), &stubReleaser{})
	h.srv.Version = "v0.4.0"
	for _, line := range []string{
		`{"op":"hello","ticket":"T-1"}`,
		`{"op":"hello","session_id":"ses_x"}`,
		`{"op":"hello","execution_id":"exe_x"}`,
		`{"op":"hello","allow_missing_user_message":true}`,
	} {
		resp, err := callLine(context.Background(), h.socket, []byte(line))
		if err != nil {
			t.Fatal(err)
		}
		if resp.Outcome != "refused" || resp.Protocol != 0 || len(resp.Ops) != 0 {
			t.Errorf("%s answered %+v", line, resp)
		}
	}
	if h.stub.count() != 0 {
		t.Fatal("a hello reached the release path")
	}
	if got, err := CallHello(context.Background(), h.socket); err != nil || got.Protocol != 1 {
		t.Fatalf("the plain hello stopped working: %+v %v", got, err)
	}
}
