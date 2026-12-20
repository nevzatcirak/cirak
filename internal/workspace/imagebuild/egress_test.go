package imagebuild

import (
	"errors"
	"strings"
	"testing"
)

// ADR-038 A1 3.2: the build egress policy is DATA (the registries of the template and the hosts a feature needs), checked before a daemon is asked, and a build that needs
// a host outside the list fails and says which host.

func TestNewEgressPolicyValidates(t *testing.T) {
	ok, err := NewEgressPolicy([]string{"ghcr.io", "docker.io", "registry.example:5000"}, []string{"github.com"}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"ghcr.io", "docker.io", "registry.example:5000", "github.com"} {
		if !ok.Allows(h) {
			t.Errorf("%s is not allowed", h)
		}
	}
	for _, h := range []string{"evil.example", "ghcr.io:5000", "GHCR.IO", "sub.ghcr.io", "ghcr.io.evil.example", "", "registry.example"} {
		if ok.Allows(h) {
			t.Errorf("%q is allowed", h)
		}
	}
	bad := []string{"", "https://ghcr.io", "ghcr.io/team", "user@ghcr.io", "*.ghcr.io", "ghcr io", "GHCR.io", "ghcr.io:0", "ghcr.io:99999", "ghcr.io:", ":5000", "[::1]:5000", "a..b", "-a.io", "a.io-", strings.Repeat("a", 254), "ghcr.io\n", "gh\x00cr.io", "ghcr.io:5000:1"}
	for _, h := range bad {
		if _, err := NewEgressPolicy([]string{h}, nil, ""); !errors.Is(err, ErrEgress) {
			t.Errorf("registry %q: %v", h, err)
		}
		if _, err := NewEgressPolicy(nil, []string{h}, ""); !errors.Is(err, ErrEgress) {
			t.Errorf("feature host %q: %v", h, err)
		}
	}
	many := make([]string, 65)
	for i := range many {
		many[i] = "h" + strings.Repeat("a", i%5) + string(rune('a'+i%26)) + string(rune('a'+i/26)) + ".io"
	}
	if _, err := NewEgressPolicy(many, nil, ""); !errors.Is(err, ErrEgress) {
		t.Errorf("65 hosts: %v", err)
	}
}

func TestEgressPolicyProxy(t *testing.T) {
	for _, p := range []string{"http://127.0.0.1:3128", "http://cirak-px-build:3128", "http://proxy.internal:8080"} {
		if _, err := NewEgressPolicy([]string{"ghcr.io"}, nil, p); err != nil {
			t.Errorf("proxy %q: %v", p, err)
		}
	}
	for _, p := range []string{"https://p:1", "http://u:pw@p:3128", "http://p", "http://p:3128/path", "ftp://p:1", "p:3128", "http://p:3128?x=1", "http://p:0", "http://:3128", "socks5://p:1080", "http://p:3128 ", "http://p:3128\n"} {
		if _, err := NewEgressPolicy([]string{"ghcr.io"}, nil, p); !errors.Is(err, ErrEgress) {
			t.Errorf("proxy %q: %v", p, err)
		}
	}
}

func TestEgressPolicyRenderAndDigestAreData(t *testing.T) {
	a, _ := NewEgressPolicy([]string{"ghcr.io", "docker.io"}, []string{"github.com"}, "")
	b, _ := NewEgressPolicy([]string{"docker.io", "ghcr.io", "ghcr.io"}, []string{"github.com", "github.com"}, "")
	if string(a.Render()) != "docker.io\nghcr.io\ngithub.com\n" {
		t.Errorf("render: %q", a.Render())
	}
	if string(a.Render()) != string(b.Render()) || a.Digest() != b.Digest() {
		t.Error("order or repeats change the policy")
	}
	c, _ := NewEgressPolicy([]string{"ghcr.io"}, []string{"github.com"}, "")
	if c.Digest() == a.Digest() {
		t.Error("a different list has the same digest")
	}
	d, _ := NewEgressPolicy([]string{"ghcr.io", "docker.io"}, []string{"github.com"}, "http://127.0.0.1:3128")
	if d.Digest() == a.Digest() {
		t.Error("the proxy is not part of the digest")
	}
	var zero EgressPolicy
	if zero.Allows("ghcr.io") || len(zero.Render()) != 0 {
		t.Error("the empty policy allows something")
	}
}

func TestEgressCheckNamesTheHost(t *testing.T) {
	p, _ := NewEgressPolicy([]string{"ghcr.io"}, nil, "")
	if err := p.Check([]string{"ghcr.io"}); err != nil {
		t.Fatal(err)
	}
	err := p.Check([]string{"ghcr.io", "evil.example", "other.example"})
	if !errors.Is(err, ErrEgress) || !strings.Contains(err.Error(), "evil.example") {
		t.Fatalf("the error does not name the host: %v", err)
	}
	var zero EgressPolicy
	if err := zero.Check([]string{"docker.io"}); !errors.Is(err, ErrEgress) {
		t.Errorf("the empty policy allowed a host: %v", err)
	}
	if err := zero.Check(nil); err != nil {
		t.Errorf("nothing needed: %v", err)
	}
}

func TestBaseHostsReadsTheFromLines(t *testing.T) {
	d1 := "docker.io/library/golang@sha256:" + strings.Repeat("a", 64)
	g1 := "ghcr.io/team/base@sha256:" + strings.Repeat("b", 64)
	cases := []struct {
		name, df  string
		hosts     []string
		residuals int
		err       bool
	}{
		{"digest pinned", "FROM " + g1 + "\n", []string{"ghcr.io"}, 0, false},
		{"no host is docker hub", "FROM golang@sha256:" + strings.Repeat("a", 64) + "\n", []string{"docker.io"}, 0, false},
		{"explicit docker hub", "FROM " + d1 + " AS build\nRUN true\n", []string{"docker.io"}, 0, false},
		{"scratch", "FROM scratch\n", nil, 0, false},
		{"tag only is a residual", "FROM ghcr.io/team/base:1.2\n", []string{"ghcr.io"}, 1, false},
		{"tag only on hub", "FROM alpine:3.20\n", []string{"docker.io"}, 1, false},
		{"bare name", "FROM alpine\n", []string{"docker.io"}, 1, false},
		{"host with a port", "FROM registry.example:5000/x/y@sha256:" + strings.Repeat("c", 64) + "\n", []string{"registry.example:5000"}, 0, false},
		{"localhost is a host", "FROM localhost/x@sha256:" + strings.Repeat("c", 64) + "\n", []string{"localhost"}, 0, false},
		{"a stage alias is not a host", "FROM " + g1 + " AS base\nFROM base AS final\nRUN true\n", []string{"ghcr.io"}, 0, false},
		{"platform flag", "FROM --platform=linux/amd64 " + g1 + "\n", []string{"ghcr.io"}, 0, false},
		{"lower case keyword", "from " + g1 + "\n", []string{"ghcr.io"}, 0, false},
		{"comments and blanks", "# FROM evil.example/x\n\n  # more\nFROM " + g1 + "\n", []string{"ghcr.io"}, 0, false},
		{"continuation", "FROM \\\n  " + g1 + "\n", []string{"ghcr.io"}, 0, false},
		{"two stages two hosts", "FROM " + g1 + " AS a\nFROM " + d1 + "\n", []string{"docker.io", "ghcr.io"}, 0, false},
		{"parser directive then from", "# syntax=docker/dockerfile:1\nFROM " + g1 + "\n", []string{"ghcr.io"}, 0, false},
		{"COPY --from an image is a host", "FROM " + g1 + "\nCOPY --from=evil.example/x@sha256:" + strings.Repeat("d", 64) + " /a /b\n", []string{"evil.example", "ghcr.io"}, 0, false},
		{"COPY --from a stage is not", "FROM " + g1 + " AS a\nFROM " + g1 + "\nCOPY --from=a /a /b\n", []string{"ghcr.io"}, 0, false},
		{"COPY --from a stage number is not", "FROM " + g1 + "\nFROM " + g1 + "\nCOPY --from=0 /a /b\n", []string{"ghcr.io"}, 0, false},
		{"ADD a url is a host", "FROM " + g1 + "\nADD https://downloads.example/x.tgz /x\n", []string{"downloads.example", "ghcr.io"}, 0, false},
		{"ADD a url with a user and a port", "FROM " + g1 + "\nADD --chown=1:1 http://u:p@files.example:8080/a /a\n", []string{"files.example:8080", "ghcr.io"}, 0, false},
		{"ADD a local file is not a host", "FROM " + g1 + "\nADD app.tgz /app\n", []string{"ghcr.io"}, 0, false},
		{"ADD a url with an upper case host", "FROM " + g1 + "\nADD https://FILES.example/a /a\n", nil, 0, true},
		{"RUN mount from an image", "FROM " + g1 + "\nRUN --mount=type=bind,from=evil.example/t@sha256:" + strings.Repeat("e", 64) + ",target=/m true\n", []string{"evil.example", "ghcr.io"}, 0, false},
		{"RUN mount from a stage", "FROM " + g1 + " AS a\nRUN --mount=type=bind,from=a,target=/m true\n", []string{"ghcr.io"}, 0, false},
		{"a variable reference cannot be checked", "ARG BASE=x\nFROM $BASE\n", nil, 0, true},
		{"a braced variable", "ARG B\nFROM ${B}/x\n", nil, 0, true},
		{"a variable in a later part", "FROM ghcr.io/team/base:${V}\n", nil, 0, true},
		{"no from at all", "RUN true\n", nil, 0, true},
		{"empty", "", nil, 0, true},
		{"from with nothing", "FROM\n", nil, 0, true},
		{"too many stages", strings.Repeat("FROM scratch\n", 65), nil, 0, true},
		{"a uppercase host", "FROM GHCR.io/x@sha256:" + strings.Repeat("c", 64) + "\n", nil, 0, true},
		{"a control character in a comment", "# note\x01\nFROM " + g1 + "\n", nil, 0, true},
		{"a DEL in a comment", "# note\x7f\nFROM " + g1 + "\n", nil, 0, true},
		{"a tab is fine", "FROM\t" + g1 + "\n", []string{"ghcr.io"}, 0, false},
		{"CRLF line ends", "FROM " + g1 + "\r\nRUN true\r\n", []string{"ghcr.io"}, 0, false},
		{"a NUL", "FROM " + g1 + "\x00\n", nil, 0, true},
	}
	for _, c := range cases {
		hosts, res, err := BaseHosts([]byte(c.df), nil)
		if c.err {
			if !errors.Is(err, ErrEgress) {
				t.Errorf("%s: want ErrEgress, got hosts %v err %v", c.name, hosts, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if strings.Join(hosts, ",") != strings.Join(c.hosts, ",") {
			t.Errorf("%s: hosts %v, want %v", c.name, hosts, c.hosts)
		}
		if len(res) != c.residuals {
			t.Errorf("%s: residuals %v, want %d", c.name, res, c.residuals)
		}
	}
	// feature and image references of the devcontainer are hosts too
	hosts, _, err := BaseHosts([]byte("FROM scratch\n"), []string{"ghcr.io/devcontainers/features/go:1", "mcr.microsoft.com/devcontainers/base:ubuntu", "node:20"})
	if err != nil || strings.Join(hosts, ",") != "docker.io,ghcr.io,mcr.microsoft.com" {
		t.Errorf("extra images: %v %v", hosts, err)
	}
	if _, _, err := BaseHosts([]byte("FROM scratch\n"), []string{"$X/y"}); !errors.Is(err, ErrEgress) {
		t.Errorf("a variable in an extra image: %v", err)
	}
}
