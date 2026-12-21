package profiles

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Review #1486 P2-1: "no function reads a secret file" (ADR-038 A2 2.2) is pinned over every non-test file of the package, by syntax, not by a few
// substrings. Opening a file for reading is allowed in exactly two places: `load`, for profiles.json, and `OpenSecret`, for one secret. Every other open is write-only, and no
// whole-file reader (ReadFile, DirFS, ioutil) appears at all. HP2 adds exactly one more read-open: OpenSecret, the one reader of a secret file (O_NOFOLLOW).
func TestNoCodeOfTheStoreOpensAFileForReadingButTheRecord(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("no source file")
	}
	fset := token.NewFileSet()
	reads, secretReads, writes := 0, 0, 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range file.Imports {
			if im.Path.Value == `"io/ioutil"` || im.Path.Value == `"testing/fstest"` {
				t.Errorf("%s imports %s", name, im.Path.Value)
			}
		}
		var walk func(fn string, n ast.Node)
		walk = func(fn string, n ast.Node) {
			ast.Inspect(n, func(x ast.Node) bool {
				call, ok := x.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkg, _ := sel.X.(*ast.Ident)
				if pkg == nil {
					return true
				}
				p, m := pkg.Name, sel.Sel.Name
				pos := fset.Position(call.Pos()).String()
				switch {
				case m == "ReadFile" || m == "DirFS" || m == "ReadDir":
					t.Errorf("%s: %s.%s reads whole files or directories", pos, p, m)
				case (p == "os" && (m == "Open" || m == "OpenFile" || m == "Create")) || (p == "syscall" && (m == "Open" || m == "Openat")):
					t.Errorf("%s: %s.%s is not allowed here (use unix.Open with a stated mode)", pos, p, m)
				case p == "unix" && (m == "Open" || m == "Openat" || m == "Openat2"):
					flags := ""
					if len(call.Args) > 1 {
						flags = exprText(fset, call.Args[1])
					}
					switch {
					case strings.Contains(flags, "O_WRONLY") && !strings.Contains(flags, "O_RDONLY") && !strings.Contains(flags, "O_RDWR"):
						writes++
					case fn == "load" && name == "store.go" && strings.Contains(flags, "O_RDONLY") && strings.Contains(exprText(fset, call.Args[0]), "FileName"):
						reads++
					case fn == "OpenSecret" && name == "store.go" && strings.Contains(flags, "O_RDONLY") && strings.Contains(flags, "O_NOFOLLOW") && strings.Contains(exprText(fset, call.Args[0]), "SecretsDir"):
						secretReads++ // ADR-038 A2 HP2: the one reader of a secret file
					default:
						t.Errorf("%s: unix.%s(%s) in %s is neither a write-only open nor the read of the record", pos, m, flags, fn)
					}
				}
				return true
			})
		}
		for _, d := range file.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok {
				walk("(package)", d)
				continue
			}
			walk(fd.Name.Name, fd)
		}
	}
	if reads != 1 || secretReads != 1 || writes != 1 {
		t.Errorf("the scan saw %d record read-open, %d secret read-open and %d write-only open; want exactly one of each (it may be looking in the wrong place)", reads, secretReads, writes)
	}
}

func exprText(fset *token.FileSet, e ast.Expr) string {
	b, err := os.ReadFile(fset.Position(e.Pos()).Filename)
	if err != nil {
		return ""
	}
	return string(b[fset.Position(e.Pos()).Offset:fset.Position(e.End()).Offset])
}

// The behavioural half: with every secret file made unreadable (0200), every public function still works, so none of them needs to read one.
func TestEveryFunctionWorksWithTheSecretFilesUnreadable(t *testing.T) {
	s := newStore(t)
	for _, n := range []string{"alpha", "beta"} {
		if _, _, err := s.PutSecret("default", n, canary, false, t0.AddDate(0, 0, 20)); err != nil {
			t.Fatal(err)
		}
	}
	var files []string
	_ = filepath.Walk(filepath.Join(s.Dir, SecretsDir), func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			files = append(files, p)
			if err := os.Chmod(p, 0o200); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	sort.Strings(files)
	if len(files) != 2 {
		t.Fatalf("files %v", files)
	}
	steps := map[string]func() error{
		"List":        func() error { _, err := s.List(); return err },
		"ListIfExist": func() error { _, err := s.ListIfExists(); return err },
		"Get":         func() error { _, err := s.Get("default"); return err },
		"SetFields":   func() error { _, err := s.SetFields("default", 3, Fields{Description: "x"}); return err },
		"Replace": func() error {
			_, _, err := s.PutSecret("default", "alpha", canary+"2", true, t0.AddDate(0, 0, 40))
			return err
		},
		"Delete": func() error { _, err := s.DeleteSecret("default", "beta"); return err },
	}
	// OpenSecret is the one function that reads: with the files unreadable it must fail closed (so the others, which all succeeded, do not read)
	if _, err := s.OpenSecret("default", "alpha"); err == nil {
		t.Error("OpenSecret opened an unreadable file")
	}
	for _, n := range []string{"List", "ListIfExist", "Get", "SetFields", "Replace", "Delete"} {
		if err := steps[n](); err != nil {
			t.Errorf("%s with unreadable secret files: %v", n, err)
		}
	}
}
