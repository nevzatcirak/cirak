package oauthstore

import (
	"crypto/rand"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func randReader() io.Reader { return rand.Reader }

// Behind auth.mode: the store is wired only through the files allowedImporter names, so bearer mode is byte for byte what it was. No other non-test Go file of the whole module imports it:
// a later slice that wires it adds its importer here on purpose, not by accident (FIX-1985 P3-7).
func TestNoServingPackageImportsTheStoreYet(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("not the module root: %v", err)
	}
	seen := 0
	err = filepath.WalkDir(root, func(f string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == ".git" || n == ".gc" || n == "oauthstore" && strings.HasSuffix(filepath.ToSlash(f), "internal/oauthstore") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(f, ".go") || strings.HasSuffix(f, "_test.go") {
			return nil
		}
		seen++
		af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			return nil // a file of another build or a fixture that does not parse is not an importer
		}
		for _, im := range af.Imports {
			if strings.Contains(im.Path.Value, "internal/oauthstore") && !allowedImporter(f) {
				t.Errorf("%s imports the grant store; only the command line, the wiring, the configuration check, /authorize and /token may (S4 adds the resource check on purpose)", f)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen < 100 {
		t.Errorf("only %d Go files were scanned: the walk does not reach the module", seen)
	}
}

// allowedImporter: the store's own command line (cirak oauth ...), the Bridge's wiring of it (S2: cmd/cirak/oauthwire.go) and the two server files that serve /authorize and /token (internal/mcp). Nothing
// else may import it, so the bearer mode cannot reach it by accident.
func allowedImporter(f string) bool {
	f = filepath.ToSlash(f)
	for _, ok := range []string{"cmd/cirak/oauth.go", "cmd/cirak/oauthwire.go", "cmd/cirak/oauthcheck.go", "internal/mcp/server.go", "internal/mcp/authorize.go", "internal/mcp/token.go"} {
		if strings.HasSuffix(f, "/"+ok) {
			return true
		}
	}
	return false
}
