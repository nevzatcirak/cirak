package ocrender

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ADR-038 A2 section 5 (HP4): "the rendered file is never returned by any route; the file is the only place a key is inlined". The package has no route, no logger,
// no reader of files and no process of its own; the packages that serve a route do not import it. Pinned by syntax.
func TestThePackageHasNoRouteNoLoggerAndNoReader(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range file.Imports {
			switch im.Path.Value {
			case `"net/http"`, `"net"`, `"os/exec"`, `"log"`, `"log/slog"`, `"io/ioutil"`, `"testing/fstest"`, `"github.com/nevzatcirak/cirak/internal/profiles"`:
				t.Errorf("%s imports %s", name, im.Path.Value)
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			switch id.Name + "." + sel.Sel.Name {
			case "os.Open", "os.ReadFile", "os.ReadDir", "os.DirFS", "os.Stdout", "os.Stderr",
				"fmt.Print", "fmt.Printf", "fmt.Println", "fmt.Fprint", "fmt.Fprintf", "fmt.Fprintln", "fmt.Errorf", "fmt.Sprintf":
				t.Errorf("%s: %s", fset.Position(call.Pos()), id.Name+"."+sel.Sel.Name)
			}
			return true
		})
	}
}

func TestNoPackageThatServesARouteImportsTheRenderer(t *testing.T) {
	roots := []string{"../console", "../dashboard", "../mcp", "../mcpclient", "../admin"}
	fset := token.NewFileSet()
	for _, r := range roots {
		_ = filepath.WalkDir(r, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") {
				return nil
			}
			file, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, im := range file.Imports {
				if strings.HasSuffix(im.Path.Value, `internal/ocrender"`) {
					t.Errorf("%s imports the renderer", p)
				}
			}
			return nil
		})
	}
}
