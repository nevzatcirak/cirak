package dashboard

import (
	"net/http"
	"os"
	"testing"
)

// TestPublishPageServe serves Settings > GitHub in one of three states for the picture script; skipped unless PUBPORT is set. PUBSTATE is "set" (key set, two projects, one on; the
// default), "none" (no key) or "off" (key set, the Bridge's own switch off).
func TestPublishPageServe(t *testing.T) {
	port := os.Getenv("PUBPORT")
	if port == "" {
		t.Skip("set PUBPORT to serve the GitHub page for the picture script")
	}
	m := pubKeyModel()
	switch os.Getenv("PUBSTATE") {
	case "none":
		m.Publish = &PublishPage{}
	case "off":
		m.Publish.OperatorOn, m.Publish.SameUser = false, true
	}
	t.Fatal(http.ListenAndServe("127.0.0.1:"+port, NewHandlerOptions(NullSource{}, DefaultHosts, Options{Projects: fakeProjectPages{m: m}})))
}
