package dashboard

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FIX-CN5-2 (task #1724, A P2-1): the device code is drawn only on a request that came through the Unix socket the console gate uses, by construction: the dashboard's own TCP
// listener never draws it, whatever the X-Cirak-Operator header says (any caller of a loopback port can send it) and whatever the caller put in Options.
func codeFlowModel() ProfilesModel {
	m := connModel(ConnectWords{Claude: "not_built", ClaudeLogin: "not_built", GitHub: "enabled"})
	m.GitHub = ConnectFlow{Profile: "work", State: "connecting", Starter: "nevzat", Code: "WDJB-MJHT", Link: ghLink, SecondsLeft: 540}
	return m
}

func profilePage(t *testing.T, c *http.Client, base, operator string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, base+"/profiles/work", nil)
	req.Header.Set(operatorHeader, operator)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return b.String()
}

func TestTheCodeIsDrawnOnTheGatesSocketAndNeverOnTheTCPListener(t *testing.T) {
	src := &fakeProfiles{model: codeFlowModel()}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "d.sock")
	us, err := OpenWithOptions(Config{Socket: sock}, NullSource{}, os.Geteuid(), Options{Profiles: src})
	if err != nil {
		t.Fatal(err)
	}
	defer us.Shutdown(context.Background())
	uc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
	// the socket: the starter sees the code, another operator and a request with no name do not
	if p := profilePage(t, uc, "http://dashboard", "nevzat"); !strings.Contains(p, "<code>WDJB-MJHT</code>") {
		t.Errorf("the starter on the socket does not see the code")
	}
	for _, who := range []string{"mallory", ""} {
		if p := profilePage(t, uc, "http://dashboard", who); strings.Contains(p, "WDJB-MJHT") || strings.Contains(p, ghLink) {
			t.Errorf("operator %q sees the code on the socket", who)
		}
	}
	// the TCP listener: the same forged header, and an Options that asks for the code, still never draw it
	tcp, err := OpenWithOptions(Config{Addr: "127.0.0.1:0"}, NullSource{}, os.Geteuid(), Options{Profiles: src, CodeToStarter: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Shutdown(context.Background())
	base := "http://" + tcp.Addr().String()
	for _, who := range []string{"nevzat", "mallory", ""} {
		p := profilePage(t, http.DefaultClient, base, who)
		if strings.Contains(p, "WDJB-MJHT") || strings.Contains(p, ghLink) || strings.Contains(p, "conn-code") {
			t.Errorf("the TCP listener drew the code for the header %q", who)
		}
		if !strings.Contains(p, "shown only to the operator who started it, on the console") {
			t.Errorf("the TCP page does not say where the code is shown (%q)", who)
		}
	}
}

// the handler built for a test, or by anything but Open, draws no code unless it was built for the socket
func TestAHandlerNotBuiltForTheSocketDrawsNoCode(t *testing.T) {
	row, _ := ghRow2(t, Options{})
	if strings.Contains(row, "WDJB-MJHT") {
		t.Errorf("a plain handler drew the code: %s", row)
	}
	if row, _ := ghRow2(t, Options{CodeToStarter: true}); !strings.Contains(row, "WDJB-MJHT") {
		t.Errorf("a handler built for the socket does not draw the code: %s", row)
	}
}

func ghRow2(t *testing.T, o Options) (string, string) {
	t.Helper()
	o.Profiles, o.Label = &fakeProfiles{model: codeFlowModel()}, "box"
	h := NewHandlerOptions(NullSource{}, nil, o)
	rec := newRecorderGet(h, "/profiles/work", "nevzat")
	return connRowOf(t, connCard(t, rec), "github"), rec
}

func newRecorderGet(h http.Handler, target, operator string) string {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set(operatorHeader, operator)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Body.String()
}
