package opencode

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// ADR-031 S4: the dashboard's per-item expand reads ONE message (GET /session/<id>/message/<messageID>), never writes, and
// refuses a malformed identifier before any request.
func TestMessageReadsOneMessageByID(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		_, _ = w.Write([]byte(`{"info":{"id":"msg_1","role":"assistant","time":{"created":1700000000000}},"parts":[{"id":"prt_1","type":"tool","tool":"bash","state":{"status":"completed","output":"ok"}}]}`))
	}))
	defer srv.Close()
	c, err := New(srv.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	m, err := c.Message(context.Background(), "ses_a", "msg_1")
	if err != nil {
		t.Fatal(err)
	}
	if m.Info.ID != "msg_1" || m.Info.Role != "assistant" || len(m.Parts) != 1 {
		t.Fatalf("message = %+v", m)
	}
	if len(seen) != 1 || seen[0] != "GET /session/ses_a/message/msg_1" {
		t.Fatalf("requests = %v", seen)
	}
	for _, bad := range [][2]string{{"ses_a", "../x"}, {"ses_a", "msg_1/../x"}, {"ses_a", "msg 1"}, {"ses_a", ""}, {"ses_a", "prt_1"}, {"x", "msg_1"}, {"ses_a/b", "msg_1"}, {"ses_a", "msg_1?x=1"}} {
		if _, err := c.Message(context.Background(), bad[0], bad[1]); err == nil {
			t.Errorf("Message(%q, %q) was accepted", bad[0], bad[1])
		}
	}
	if len(seen) != 1 {
		t.Fatalf("a malformed identifier reached the server: %v", seen)
	}
}
