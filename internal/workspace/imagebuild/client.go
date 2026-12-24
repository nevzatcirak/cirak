package imagebuild

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// apiVersion is the Engine API version the build speaks: the one constant of both Docker clients (workspace.DockerAPIVersion, v1.44). UNVERIFIED against a live rootless daemon.
const apiVersion = workspace.DockerAPIVersion

var (
	reImageDigestPath = regexp.MustCompile(`^/images/sha256:[0-9a-f]{64}/json$`)
	reDecimal         = regexp.MustCompile(`^[1-9][0-9]{0,15}$`)
)

// allowedCall is the whole call set of this client: exactly one `POST /build` with a closed set of query keys, each with a checked value, and `GET /images/sha256:<64 hex>/json`
// without a query. Everything else (a pull, a push, a tag, a prune, a remote context, a tagged result, another network mode, a build target, a duplicate key) is refused
// before a request exists. The method is exact.
func allowedCall(method, path, query string) bool {
	switch {
	case method == "GET" && reImageDigestPath.MatchString(path):
		return query == ""
	case method == "POST" && path == "/build":
		return buildQueryOK(query)
	}
	return false
}

func buildQueryOK(raw string) bool {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return false
	}
	for k, vs := range q {
		if len(vs) != 1 {
			return false
		}
		v := vs[0]
		switch k {
		case "rm", "forcerm", "nocache":
			if v != "1" {
				return false
			}
		case "memory", "memswap", "cpuperiod", "cpuquota", "shmsize":
			if !reDecimal.MatchString(v) {
				return false
			}
			if n, err := strconv.ParseInt(v, 10, 64); err != nil || n > 1<<50 {
				return false
			}
		case "dockerfile":
			if !validRelPath(v) {
				return false
			}
		case "networkmode":
			if v != "none" && v != "default" {
				return false
			}
		case "buildargs":
			if !proxyArgsOK(v) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// proxyArgsOK: the only build arguments the client sends are the two proxy variables, each a valid http://host:port.
func proxyArgsOK(v string) bool {
	var m map[string]string
	dec := json.NewDecoder(strings.NewReader(v))
	if err := dec.Decode(&m); err != nil || dec.More() || len(m) == 0 {
		return false
	}
	for k, p := range m {
		if k != "HTTP_PROXY" && k != "HTTPS_PROXY" || !validProxy(p) {
			return false
		}
	}
	return true
}

// validRelPath is a clean, relative, slash-separated path with no dot segment, empty segment, backslash or control character.
func validRelPath(p string) bool {
	if p == "" || len(p) > 512 || strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	for _, c := range p {
		if c < 0x20 || c == 0x7f || c == '\\' {
			return false
		}
	}
	return true
}

type client struct {
	dial func(context.Context) (net.Conn, error)
}

// do sends one allowed call. Keep-alives are off, so every call dials (and the dialer's own peer check runs on every connection).
func (c client) do(ctx context.Context, method, path, query string, body io.Reader) (*http.Response, error) {
	if !allowedCall(method, path, query) {
		return nil, fmt.Errorf("%w: the call is not one this step may make", ErrDaemon)
	}
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return c.dial(ctx) }, DisableKeepAlives: true}
	u := "http://docker/" + apiVersion + path
	if query != "" {
		u += "?" + query
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, fmt.Errorf("%w: the request cannot be made", ErrDaemon)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/x-tar")
	}
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: the daemon cannot be reached", ErrDaemon)
	}
	return resp, nil
}
