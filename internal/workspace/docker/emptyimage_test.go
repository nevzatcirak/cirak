package docker

import (
	"context"
	"errors"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// P3 roll-up (#1393), review #1329 P3-3: a format 2 template whose toolchain source is not "image" carries no image (the resolver that fills it is not wired yet). Create
// must refuse it before the daemon is asked anything, never ask for the image "" (GET /images//json).
func TestCreateRefusesATemplateWithNoImage(t *testing.T) {
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"go-worker":{"version":1,"harnesses":["claudecode"],` +
		`"toolchain":{"source":"detect"},"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(t, func(c *Config) { c.Templates = ts })
	before := len(r.d.requests())
	_, err = r.p.Create(context.Background(), spec)
	var we *workspace.Error
	if err == nil || !errors.As(err, &we) || we.Code != workspace.CodeInvalid {
		t.Fatalf("Create with no image: %v", err)
	}
	if got := len(r.d.requests()); got != before {
		t.Errorf("the daemon was asked %d calls for a template with no image", got-before)
	}
}
