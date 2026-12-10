package opencode

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// ADR-036 S1: the pinned 1.19.x route DELETE /session/:id (boolean body) and GET /session/:id/children.

func TestDeleteSessionPinsTheRouteAndTheBooleanBody(t *testing.T) {
	var method, path, dir string
	body, status := `true`, 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, dir = r.Method, r.URL.Path, r.URL.Query().Get("directory")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c, err := New(srv.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	c = c.WithDirectory("/srv/w/repo")
	ok, err := c.DeleteSession(context.Background(), "ses_a1")
	if err != nil || !ok || method != http.MethodDelete || path != "/session/ses_a1" || dir != "/srv/w/repo" {
		t.Fatalf("delete: %v %v %s %s %q", ok, err, method, path, dir)
	}
	body = `false`
	if ok, err := c.DeleteSession(context.Background(), "ses_a1"); err != nil || ok {
		t.Fatalf("false body: %v %v", ok, err)
	}
	// Anything but a bare JSON boolean is not the pinned shape (O9: the newer route answers 204).
	for _, b := range []string{``, `null`, `"true"`, `1`, `{"ok":true}`, `true true`} {
		body = b
		if _, err := c.DeleteSession(context.Background(), "ses_a1"); !errors.Is(err, ErrInvalidResponse) {
			t.Errorf("body %q: %v", b, err)
		}
	}
	body, status = `true`, 204
	if _, err := c.DeleteSession(context.Background(), "ses_a1"); err == nil {
		t.Error("204 accepted")
	}
	body, status = ``, 404
	var he *HTTPError
	if _, err := c.DeleteSession(context.Background(), "ses_a1"); !errors.As(err, &he) || he.Status != 404 {
		t.Errorf("404: %v", err)
	}
	if _, err := c.DeleteSession(context.Background(), "../x"); err == nil {
		t.Error("an invalid id was sent")
	}
	if _, err := New(srv.URL, "", ""); err != nil {
		t.Fatal(err)
	}
	bare, _ := New(srv.URL, "", "")
	if _, err := bare.DeleteSession(context.Background(), "ses_a1"); err == nil {
		t.Error("a delete without a directory was sent")
	}
}

func TestChildrenReadsTheChildrenRoute(t *testing.T) {
	var path, dir string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, dir = r.URL.Path, r.URL.Query().Get("directory")
		_, _ = w.Write([]byte(`[{"id":"ses_c1","directory":"/other","parentID":"ses_a1"}]`))
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "", "")
	kids, err := c.WithDirectory("/srv/w/repo").Children(context.Background(), "ses_a1")
	if err != nil || len(kids) != 1 || kids[0].ID != "ses_c1" || kids[0].Directory != "/other" || path != "/session/ses_a1/children" || dir != "/srv/w/repo" {
		t.Fatalf("children: %+v %v %s %q", kids, err, path, dir)
	}
	if _, err := c.Children(context.Background(), "x/y"); err == nil {
		t.Error("an invalid id was read")
	}
}
