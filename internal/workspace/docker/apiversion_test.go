package docker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// Task #1755: Docker 29.0 to 29.2 refuse every API version below v1.44, so the provider speaks v1.44 (Docker 25.0 and every later release), one constant for both
// Docker clients, with no negotiation; a daemon outside that range is refused by name at the first use.

func TestTheProviderSpeaksDockerAPIv144(t *testing.T) {
	for name, v := range map[string]string{"docker": APIVersion, "workspace": workspace.DockerAPIVersion} {
		if v != "v1.44" {
			t.Errorf("%s %q: both Docker clients speak v1.44", name, v)
		}
	}
}

// A daemon whose newest API is older than v1.44 (Docker 24 and older) answers the versioned call 400; the provider then asks its range and refuses by name.
func TestADaemonOlderThanDocker25IsRefusedByName(t *testing.T) {
	r := newRig(t, nil)
	r.d.APIMin, r.d.APIMax = "1.12", "1.43"
	_, err := r.p.Create(context.Background(), spec)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonDaemonAPITooOld)
	if r.d.Count("POST", "/containers/create") != 0 || r.d.Count("POST", "/networks/create") != 0 {
		t.Fatalf("something was created on a daemon that does not speak v1.44: %v", r.d.Requests())
	}
}

// A daemon whose oldest API is newer than v1.44 (a future Docker that drops it) is refused by name too.
func TestADaemonWhoseMinimumIsAboveV144IsRefusedByName(t *testing.T) {
	r := newRig(t, nil)
	r.d.APIMin, r.d.APIMax = "1.45", "1.60"
	_, err := r.p.Create(context.Background(), spec)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonDaemonAPITooNew)
}

// The ranges of the Docker releases the provider must work with: 25.0 (1.24 to 1.44), 28.x (1.24 to 1.51), 29.0 to 29.2 (1.44 to 1.52), 29.3 and later (1.40 to 1.53).
// A healthy daemon costs no extra call: the version is asked only after a refusal.
func TestDocker25To29AreAcceptedWithNoExtraCall(t *testing.T) {
	for _, rg := range [][2]string{{"1.24", "1.44"}, {"1.24", "1.51"}, {"1.44", "1.52"}, {"1.40", "1.53"}} {
		r := newRig(t, nil)
		r.d.APIMin, r.d.APIMax = rg[0], rg[1]
		if _, err := r.p.Create(context.Background(), spec); err != nil {
			t.Fatalf("range %v: %v", rg, err)
		}
		if n := r.d.Count("GET", "/version"); n != 0 {
			t.Errorf("range %v: the version was asked %d times on a daemon that answered", rg, n)
		}
	}
}

// The version call is the one call with no version prefix (a daemon that refuses v1.44 still answers it), and it is made only after the 400.
func TestTheVersionIsAskedUnversionedOnlyAfterARefusal(t *testing.T) {
	r := newRig(t, nil)
	r.d.APIMin, r.d.APIMax = "1.12", "1.43"
	_, _ = r.p.Create(context.Background(), spec)
	var seq []string
	for _, q := range r.d.Requests() {
		seq = append(seq, q.Method+" "+q.Path)
	}
	want := []string{"GET /" + APIVersion + "/info", "GET /version"}
	if strings.Join(seq, ",") != strings.Join(want, ",") {
		t.Fatalf("requests %v, want %v", seq, want)
	}
}

// A 400 for another reason (the range includes v1.44) stays the plain daemon failure it was, and an answer that cannot be read is no range.
func TestARefusalThatIsNotTheVersionStaysADaemonFailure(t *testing.T) {
	r := newRig(t, nil)
	r.d.FailInfo400 = true
	_, err := r.p.Create(context.Background(), spec)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	for _, body := range []string{`{}`, `{"ApiVersion":"1.43"}`, `{"ApiVersion":"x","MinAPIVersion":"1.12"}`, `{"ApiVersion":"1.43","MinAPIVersion":"1.12.0"}`, `not json`} {
		r := newRig(t, nil)
		r.d.APIMin, r.d.APIMax = "1.12", "1.43"
		r.d.VersionBody = body
		_, err := r.p.Create(context.Background(), spec)
		wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	}
}

func TestTheRangeComparesNumbersNotText(t *testing.T) {
	for _, c := range []struct {
		min, max string
		want     string
	}{
		{"1.12", "1.43", workspace.ReasonDaemonAPITooOld},
		{"1.9", "1.44", ""},   // text order would put 1.9 above 1.44
		{"1.44", "1.100", ""}, // and 1.100 below it
		{"1.45", "1.100", workspace.ReasonDaemonAPITooNew},
		{"1.24", "1.5", workspace.ReasonDaemonAPITooOld},
		{"2.0", "2.5", workspace.ReasonDaemonAPITooNew},
		{"", "1.50", workspace.ReasonDaemonAPITooOld}, // a range that cannot be read is never accepted
		{"1.24", "", workspace.ReasonDaemonAPITooOld},
		{"1.x", "1.50", workspace.ReasonDaemonAPITooOld},
	} {
		err := APIRange{Min: c.min, Max: c.max}.Check()
		got := reasonOf(err)
		if got != c.want || (c.want == "") != (err == nil) {
			t.Errorf("range %s..%s: %v, want %q", c.min, c.max, err, c.want)
		}
	}
}

// v1.44 deprecates CheckDuplicate (a duplicate name always fails): the network body no longer carries it.
func TestTheNetworkBodyHasNoCheckDuplicate(t *testing.T) {
	r := newRig(t, nil)
	if _, err := r.p.Create(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	for _, q := range r.d.Requests() {
		if q.Method == "POST" && strings.HasSuffix(q.Path, "/networks/create") {
			var b map[string]any
			if err := json.Unmarshal(q.Body, &b); err != nil {
				t.Fatal(err)
			}
			if _, ok := b["CheckDuplicate"]; ok || len(b) != 4 {
				t.Fatalf("network body %s", q.Body)
			}
		}
	}
}

// The fake answers like a real daemon: a version outside its range is a 400 before any route, an unversioned call is served.
func TestTheFakeRefusesAVersionOutsideItsRange(t *testing.T) {
	d := newFakeDaemon(t)
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", d.Socket)
	}}}
	for path, want := range map[string]int{"/v1.41/info": 400, "/v1.53/info": 400, "/" + APIVersion + "/info": 200, "/version": 200} {
		resp, err := c.Get("http://docker" + path)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s: %d, want %d", path, resp.StatusCode, want)
		}
	}
	d.Mu.Lock()
	d.Reqs = nil // the raw calls above are the test's, not the provider's
	d.Mu.Unlock()
}

// DaemonRange is the probe of `cirak config check --daemon-socket`: the provider's socket checks, the peer check on the connection, then GET /version only.
func TestDaemonRangeReadsTheRangeWithTheProvidersChecks(t *testing.T) {
	d := newFakeDaemon(t)
	f := newFakeFS()
	f.socket(d.Socket, 1005)
	d.APIMin, d.APIMax = "1.40", "1.53"
	peer := func(net.Conn) (uint32, error) { return 1005, nil }
	rg, err := DaemonRange(context.Background(), f, d.Socket, 1000, peer)
	if err != nil || rg.Min != "1.40" || rg.Max != "1.53" {
		t.Fatalf("range %+v, %v", rg, err)
	}
	if got := d.Requests(); len(got) != 1 || got[0].Method != "GET" || got[0].Path != "/version" {
		t.Fatalf("requests %v", got)
	}
	// a peer that is root, the Bridge or not the socket's owner never gets a request
	for _, uid := range []uint32{0, 1000, 1006} {
		u := uid
		_, err := DaemonRange(context.Background(), f, d.Socket, 1000, func(net.Conn) (uint32, error) { return u, nil })
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonDaemonSocket)
	}
	// a socket the static check refuses is never dialled
	g := newFakeFS()
	g.socket(d.Socket, 1000)
	if _, err := DaemonRange(context.Background(), g, d.Socket, 1000, peer); err == nil {
		t.Fatal("a socket owned by the Bridge was probed")
	}
	if n := len(d.Requests()); n != 1 {
		t.Fatalf("%d requests after the refusals, want 1", n)
	}
	var we *workspace.Error
	if _, err := DaemonRange(context.Background(), f, "/nonexistent.sock", 1000, peer); err == nil || errors.As(err, &we) && we.Reason == "" {
		t.Fatalf("a missing socket: %v", err)
	}
}
