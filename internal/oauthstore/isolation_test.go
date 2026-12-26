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

// Behind auth.mode: S1 wires the store into nothing that serves /mcp, so bearer mode is byte for byte what it was. No non-test Go file of the whole module imports it except the store's own
// command line (cmd/cirak/oauth.go): a later slice that wires it adds its importer here on purpose, not by accident (FIX-1985 P3-7).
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
				t.Errorf("%s imports the grant store before S2 and S4 wire it", f)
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

// allowedImporter: only the command line of the store (cirak oauth ...) may import it in S1.
func allowedImporter(f string) bool {
	return filepath.Base(f) == "oauth.go" && strings.Contains(filepath.ToSlash(f), "cmd/cirak/")
}
