package oauthstore

import (
	"crypto/rand"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func randReader() io.Reader { return rand.Reader }

// Behind auth.mode: S1 wires the store into nothing that serves /mcp, so bearer mode is byte for byte what it was. No non-test file of the packages that serve the remote boundary imports it.
func TestNoServingPackageImportsTheStoreYet(t *testing.T) {
	for _, dir := range []string{"../security", "../mcp", "../../cmd/cirak"} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, im := range af.Imports {
				if strings.Contains(im.Path.Value, "internal/oauthstore") && !allowedImporter(f) {
					t.Errorf("%s imports the grant store before S2 and S4 wire it", f)
				}
			}
		}
	}
}

// allowedImporter: only the command line of the store (cirak oauth ...) may import it in S1.
func allowedImporter(f string) bool {
	return filepath.Base(f) == "oauth.go" && strings.Contains(filepath.ToSlash(f), "cmd/cirak/")
}

var _ = os.Getenv
