package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// Task #1755 item 4: `cirak config check --daemon-socket <path>` says the daemon's API range against the version Cirak speaks. Without the flag the check stays the
// static one of ADR-027 1.5 (no socket is opened).

func TestConfigCheckWithoutTheFlagOpensNoSocket(t *testing.T) {
	c := newCH(t)
	d := c.deps()
	d.daemonRange = func(context.Context, string, int) (docker.APIRange, error) {
		t.Fatal("the daemon was probed without --daemon-socket")
		return docker.APIRange{}, nil
	}
	_ = runConfigDeps([]string{"check"}, d)
	if strings.Contains(c.out.String(), "--daemon-socket") {
		t.Fatalf("output %s", c.out.String())
	}
}

func TestConfigCheckDaemonSocketSaysTheRange(t *testing.T) {
	base := newCH(t)
	want := runConfigDeps([]string{"check"}, base.deps())
	for _, tc := range []struct {
		name string
		rg   docker.APIRange
		err  error
		code int
		line string
	}{
		{"Docker 29.2", docker.APIRange{Min: "1.44", Max: "1.52"}, nil, want, "ok       daemon (--daemon-socket): the daemon speaks Engine API 1.44 to 1.52, which includes v1.44"},
		{"Docker 25", docker.APIRange{Min: "1.24", Max: "1.44"}, nil, want, "the daemon speaks Engine API 1.24 to 1.44, which includes v1.44"},
		{"Docker 24", docker.APIRange{Min: "1.12", Max: "1.43"}, nil, 2, "the daemon speaks Engine API 1.12 to 1.43, which does not include v1.44 (Docker 25 or newer)"},
		{"minimum above", docker.APIRange{Min: "1.45", Max: "1.60"}, nil, 2, "the daemon speaks Engine API 1.45 to 1.60, which does not include v1.44 (Docker 25 or newer)"},
		{"refused socket", docker.APIRange{}, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonDaemonSocket}, 2, "daemon (--daemon-socket): workspace: FORBIDDEN daemon_socket"},
		{"no daemon", docker.APIRange{}, errors.New("the daemon cannot be reached"), 2, "daemon (--daemon-socket): the daemon cannot be reached"},
	} {
		c := newCH(t)
		d := c.deps()
		var asked []string
		d.daemonRange = func(_ context.Context, socket string, uid int) (docker.APIRange, error) {
			asked = append(asked, socket)
			if uid != d.uid {
				t.Errorf("%s: the probe was made as uid %d, want %d", tc.name, uid, d.uid)
			}
			return tc.rg, tc.err
		}
		code := runConfigDeps([]string{"check", "--daemon-socket", "/run/cirak-ws/docker.sock"}, d)
		out := c.out.String()
		if code != tc.code || !strings.Contains(out, tc.line) {
			t.Errorf("%s: exit %d (want %d), output:\n%s", tc.name, code, tc.code, out)
		}
		if len(asked) != 1 || asked[0] != "/run/cirak-ws/docker.sock" {
			t.Errorf("%s: probed %v", tc.name, asked)
		}
		if strings.Contains(out, "/run/cirak-ws") {
			t.Errorf("%s: the output names the socket's path (the report is value-free)", tc.name)
		}
	}
}

func TestConfigCheckDaemonSocketMustBeAnAbsolutePath(t *testing.T) {
	c := newCH(t)
	d := c.deps()
	d.daemonRange = func(context.Context, string, int) (docker.APIRange, error) {
		t.Fatal("a relative socket was probed")
		return docker.APIRange{}, nil
	}
	if code := runConfigDeps([]string{"check", "--daemon-socket", "docker.sock"}, d); code != 2 {
		t.Fatalf("exit %d", code)
	}
}
