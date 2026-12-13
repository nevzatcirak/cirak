package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"
)

// APIVersion is the Engine API version the provider speaks (Docker 20.10 and later answer it). It is a pinned constant: UNVERIFIED against the live daemon (W7).
const APIVersion = "v1.41"

const (
	maxEngineBody = 1 << 20
	callTimeout   = 60 * time.Second
)

// Engine is a minimal client of the Docker Engine API over the daemon's Unix socket (stdlib HTTP, no SDK). It has no method that deletes, pulls, execs or kills: the
// provider cannot ask for them.
type Engine struct {
	c       *http.Client
	refused atomic.Int64
}

// Refused counts the calls the allowlist refused before sending (a provider that never asks for a forbidden one leaves it at 0).
func (e *Engine) Refused() int64 { return e.refused.Load() }

// allowed is the allowlist of section 7: STUB (no behaviour yet).
func allowed(method, path string) bool { return true }

// NewEngine dials only the given socket, whatever the URL says.
func NewEngine(socket string) *Engine {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", socket)
		},
		ResponseHeaderTimeout: callTimeout,
		MaxIdleConns:          2,
		IdleConnTimeout:       30 * time.Second,
	}
	return &Engine{c: &http.Client{Transport: tr, Timeout: callTimeout + 10*time.Second}}
}

type engineError struct{ Status int }

func (e *engineError) Error() string { return fmt.Sprintf("the daemon answered %d", e.Status) }

// call makes one request. The daemon's own error text is read (bounded) and dropped: only the status leaves.
func (e *Engine) call(ctx context.Context, method, path string, q url.Values, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	u := "http://docker/" + APIVersion + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.c.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("the daemon cannot be reached")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxEngineBody+1))
	if err != nil || len(data) > maxEngineBody {
		return errors.New("the daemon's answer cannot be read")
	}
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotModified {
		return &engineError{Status: resp.StatusCode}
	}
	if resp.StatusCode == http.StatusNotModified {
		return &engineError{Status: resp.StatusCode}
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return errors.New("the daemon's answer is not understood")
		}
	}
	return nil
}

type info struct {
	SecurityOptions []string `json:"SecurityOptions"`
}

func (e *Engine) Info(ctx context.Context) (info, error) {
	var i info
	return i, e.call(ctx, http.MethodGet, "/info", nil, nil, &i)
}

type imageInfo struct {
	Config struct {
		User string `json:"User"`
	} `json:"Config"`
}

// InspectImage reads an image the daemon already has. There is no pull: the Bridge never pulls (7.3).
func (e *Engine) InspectImage(ctx context.Context, ref string) (imageInfo, error) {
	var i imageInfo
	return i, e.call(ctx, http.MethodGet, "/images/"+ref+"/json", nil, nil, &i)
}

func (e *Engine) CreateNetwork(ctx context.Context, name string, labels map[string]string) error {
	return e.call(ctx, http.MethodPost, "/networks/create", nil, map[string]any{"Name": name, "Driver": "bridge", "Internal": true, "CheckDuplicate": true, "Labels": labels}, nil)
}

func (e *Engine) CreateContainer(ctx context.Context, name string, body ContainerBody) error {
	return e.call(ctx, http.MethodPost, "/containers/create", url.Values{"name": {name}}, body, nil)
}

func (e *Engine) StartContainer(ctx context.Context, name string) error {
	return e.call(ctx, http.MethodPost, "/containers/"+name+"/start", nil, nil, nil)
}

func (e *Engine) StopContainer(ctx context.Context, name string) error {
	return e.call(ctx, http.MethodPost, "/containers/"+name+"/stop", url.Values{"t": {"10"}}, nil, nil)
}

type containerInfo struct {
	State struct {
		Status string `json:"Status"`
	} `json:"State"`
}

func (e *Engine) InspectContainer(ctx context.Context, name string) (containerInfo, error) {
	var c containerInfo
	return c, e.call(ctx, http.MethodGet, "/containers/"+name+"/json", nil, nil, &c)
}

type listed struct {
	Labels map[string]string `json:"Labels"`
	State  string            `json:"State"`
}

// ListByLabel lists every container (running or not) that has the label key=value.
func (e *Engine) ListByLabel(ctx context.Context, key, value string) ([]listed, error) {
	f, _ := json.Marshal(map[string][]string{"label": {key + "=" + value}})
	var out []listed
	return out, e.call(ctx, http.MethodGet, "/containers/json", url.Values{"all": {"1"}, "filters": {string(f)}}, nil, &out)
}
