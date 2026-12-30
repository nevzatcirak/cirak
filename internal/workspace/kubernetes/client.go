// Package kubernetes is the kubernetes workspace provider of ADR-038 A16 (slice K8S-3, D183): a workspace is plain Pods and a PersistentVolumeClaim in one namespace,
// `cirak-workspaces`, reached with the namespaced Role of deploy/kubernetes/base and nothing more. A workspace is one claim (its /work), one workspace pod and, when its template
// names egress hosts, one egress proxy pod of its own. Commands run in the workspace pod through `pods/exec`.
//
// It speaks the API server's REST interface with the standard library (the repository has no client-go): JSON bodies, a bearer token read again for every request (a projected
// token rotates), the cluster's CA. An error of the API server is reduced to a closed reason; its text is never carried (section 4.1).
//
// Experimental and not driven by the Bridge yet: the harness (OpenCode by the pod address, Claude by `pods/exec`) is K8S-4, Archive and Delete are K8S-6.
package kubernetes

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// Namespace is the one namespace the provider works in (A16 section 4): it holds only workspace objects.
const Namespace = "cirak-workspaces"

// ServiceAccountDir is where a pod's own token and the cluster's CA are mounted (in-cluster configuration).
const ServiceAccountDir = "/var/run/secrets/kubernetes.io/serviceaccount"

// responseMax bounds what is read of any answer of the API server: a pod or a list of this provider's objects is far smaller.
const responseMax = 4 << 20

// Client reaches the API server.
type Client struct {
	server string // https://host:port, no path
	token  func() (string, error)
	http   *http.Client
}

// NewClient is a client of the API server at server (an https URL with no path), with the token read from tokenFile at every request and the CA of caFile.
func NewClient(server, caFile, tokenFile string) (*Client, error) {
	u, err := url.Parse(server)
	if err != nil || u.Scheme != "https" || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil {
		return nil, errors.New("kubernetes: the API server must be an https URL with no path")
	}
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, errors.New("kubernetes: the cluster's CA cannot be read")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("kubernetes: the cluster's CA holds no certificate")
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}, Proxy: nil, TLSHandshakeTimeout: 10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second, MaxIdleConnsPerHost: 4}
	// an API server does not redirect; a redirect is never followed, so the token never goes to another address (R2592-C P3-2)
	hc := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return newClient(strings.TrimSuffix(server, "/"), hc, func() (string, error) { return readToken(tokenFile) }), nil
}

// InCluster is the client of the pod the Bridge runs in: the API server from KUBERNETES_SERVICE_HOST and KUBERNETES_SERVICE_PORT, the token and CA of its ServiceAccount.
func InCluster(env func(string) string) (*Client, error) {
	h, p := env("KUBERNETES_SERVICE_HOST"), env("KUBERNETES_SERVICE_PORT")
	if h == "" || p == "" {
		return nil, errors.New("kubernetes: not in a pod (KUBERNETES_SERVICE_HOST is not set)")
	}
	return NewClient("https://"+net.JoinHostPort(h, p), filepath.Join(ServiceAccountDir, "ca.crt"), filepath.Join(ServiceAccountDir, "token"))
}

func newClient(server string, hc *http.Client, token func() (string, error)) *Client {
	return &Client{server: server, http: hc, token: token}
}

func readToken(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("kubernetes: the token cannot be read")
	}
	t := strings.TrimSpace(string(b))
	if t == "" || strings.ContainsAny(t, " \r\n\t") {
		return "", errors.New("kubernetes: the token is empty or not one word")
	}
	return t, nil
}

// apiError is an answer of the API server that is not a success: only its status is kept.
type apiError struct{ status int }

func (e *apiError) Error() string {
	return "kubernetes: the API server answered " + http.StatusText(e.status)
}

func statusOf(err error) int {
	var a *apiError
	if errors.As(err, &a) {
		return a.status
	}
	return 0
}

func isNotFound(err error) bool { return statusOf(err) == http.StatusNotFound }

// unavailable is the closed error of every failure the caller cannot fix: never the API server's own words.
func unavailable() error {
	return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonUnavailable}
}

func (c *Client) request(ctx context.Context, method, path string, query url.Values, body any) (*http.Request, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	u := c.server + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	tok, err := c.token()
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// do sends one request and decodes a success into out (nil: the body is dropped).
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	req, err := c.request(ctx, method, path, query, body)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, responseMax+1))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &apiError{status: resp.StatusCode}
	}
	if len(raw) > responseMax {
		return errors.New("kubernetes: the answer is too large")
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func objectPath(resource, name string) string {
	p := "/api/v1/namespaces/" + Namespace + "/" + resource
	if name != "" {
		p += "/" + name
	}
	return p
}
