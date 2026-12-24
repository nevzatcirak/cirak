package imagebuild

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// The build client speaks the version the provider pins: the one constant of both Docker clients (task #1755).
func TestTheAPIVersionIsTheProvidersVersion(t *testing.T) {
	for name, v := range map[string]string{"imagebuild": apiVersion, "docker": docker.APIVersion, "workspace": workspace.DockerAPIVersion} {
		if v != "v1.44" {
			t.Errorf("%s %q, want v1.44", name, v)
		}
	}
}

// ADR-038 A1 T2: no real daemon, no registry, no push, no process. The package's imports are pinned: only the client file touches `net` and `net/http`, nothing runs a
// process or opens a registry client, and nothing outside the standard library and the resolver's package is imported.
func TestImportsStayInsideTheFakeDaemonBoundary(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range pkgs {
		for name, f := range pkg.Files {
			for _, im := range f.Imports {
				p := strings.Trim(im.Path.Value, `"`)
				switch {
				case p == "os/exec" || p == "plugin" || p == "unsafe" || strings.HasPrefix(p, "net/rpc") || p == "crypto/tls" || p == "net/smtp":
					t.Errorf("%s imports %s", name, p)
				case strings.Contains(p, ".") && !strings.HasPrefix(p, "github.com/nevzatcirak/cirak/"):
					t.Errorf("%s imports a third-party package %s", name, p)
				case strings.HasPrefix(p, "github.com/nevzatcirak/cirak/") && p != "github.com/nevzatcirak/cirak/internal/workspace":
					t.Errorf("%s imports %s (only the resolver's package is allowed)", name, p)
				case (p == "net/http" || p == "net") && filepath.Base(name) != "client.go" && filepath.Base(name) != "build.go":
					t.Errorf("%s imports %s: only client.go and build.go (the dialer's type) may", name, p)
				}
			}
		}
	}
	// nothing in the sources names a registry credential header, a pull or a push
	for _, name := range []string{"client.go", "build.go", "context.go", "cache.go", "egress.go", "dockerfile.go", "limits.go"} {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		for _, bad := range []string{"X-Registry", "/images/create", "/push", "/auth", "os/exec", "exec.Command", "syscall.Mount", "http.DefaultClient", "http.DefaultTransport"} {
			if strings.Contains(src, bad) {
				t.Errorf("%s mentions %q", name, bad)
			}
		}
	}
}
