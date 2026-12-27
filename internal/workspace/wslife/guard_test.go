package wslife

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// scanSources reads the sources of the package, type-checked with the standard library only, and returns every use of an `os` or `syscall` name that removes, truncates, renames,
// links or rewrites a file, except the two the export needs and which are bound to their place: in `Export` (export.go), the deferred closure's `os.RemoveAll(part)` and one
// `os.Rename(part, final)`, where `part` and `final` are the variables `Export` defines itself (not another variable of the same name). Every use counts, a method value
// (`rm := os.RemoveAll`) as well as a call; `os.O_TRUNC`, `syscall.O_TRUNC` and `(*os.File).Truncate` are uses; an import of `os` or `syscall` under another name, or dotted, is one.
// A scan that could not resolve `os` at all is a failure, not a pass (review #1182 G3).
//
// Review #1184 H3: the package may import only what it imports today (importAllowed): any other import (io/ioutil, os/exec, golang.org/x/sys/unix, reflect, unsafe, a helper
// package that removes files for it) is a finding, so a removal cannot be reached through a package the scan does not read; the `syscall` calls Syscall, Syscall6, RawSyscall,
// RawSyscall6 and every SYS_ number are findings; os.OpenFile must be written from the named flags (so a numeric O_TRUNC cannot hide), and a use of os.OpenFile that is not a call
// is a finding; a Truncate method of any type (an interface included) is a finding. What stays out of its sight: code in another module that the module's own packages already
// import and that is handed to wslife as a function value at run time (the package's `Deps` are interfaces with no delete).
func scanSources(files map[string]string) []string {
	var names []string
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	var fl []*ast.File
	var out []string
	for _, n := range names {
		f, err := parser.ParseFile(scanFset, n, files[n], 0)
		if err != nil {
			return []string{n + ": " + err.Error()}
		}
		fl = append(fl, f)
	}
	info := &types.Info{Uses: map[*ast.Ident]types.Object{}, Defs: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}}
	conf := types.Config{Importer: scanImporter, Error: func(error) {}}
	_, _ = conf.Check("wslife", scanFset, fl, info)

	forbidden := map[string]map[string]bool{
		"os":      set("Remove", "RemoveAll", "Truncate", "Rename", "WriteFile", "Create", "Chtimes", "Symlink", "Link", "Chown", "Lchown", "O_TRUNC"),
		"syscall": set("Unlink", "Unlinkat", "Rmdir", "Rename", "Renameat", "Truncate", "Ftruncate", "O_TRUNC", "Symlink", "Link", "Chown", "Lchown"),
	}
	pkgOf := func(x ast.Expr) string {
		id, ok := x.(*ast.Ident)
		if !ok {
			return ""
		}
		if pn, ok := info.Uses[id].(*types.PkgName); ok {
			return pn.Imported().Path()
		}
		return ""
	}

	forbiddenName := func(p, name string) bool {
		if p == "syscall" && (strings.HasPrefix(name, "SYS_") || strings.HasPrefix(name, "Syscall") || strings.HasPrefix(name, "RawSyscall")) {
			return true
		}
		return forbidden[p][name]
	}
	openFlags := map[string]bool{"os.O_RDONLY": true, "os.O_WRONLY": true, "os.O_RDWR": true, "os.O_CREATE": true, "os.O_EXCL": true, "syscall.O_NOFOLLOW": true}
	// flagsNamed reports whether an OpenFile flag is built only from the named flags above, joined by |.
	var flagsNamed func(e ast.Expr) bool
	flagsNamed = func(e ast.Expr) bool {
		switch x := e.(type) {
		case *ast.ParenExpr:
			return flagsNamed(x.X)
		case *ast.BinaryExpr:
			return x.Op == token.OR && flagsNamed(x.X) && flagsNamed(x.Y)
		case *ast.SelectorExpr:
			p := pkgOf(x.X)
			return p != "" && openFlags[p+"."+x.Sel.Name]
		}
		return false
	}
	openCalls := map[token.Pos]bool{}

	// the two allowed places, found in Export by what they are, not by a name
	allowed := map[token.Pos]bool{}
	for i, n := range names {
		if n != "export.go" {
			continue
		}
		for _, d := range fl[i].Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Name.Name != "Export" || fd.Recv != nil || fd.Body == nil {
				continue
			}
			var part, final types.Object
			for _, st := range fd.Body.List {
				if as, ok := st.(*ast.AssignStmt); ok && as.Tok == token.DEFINE {
					for _, l := range as.Lhs {
						if id, ok := l.(*ast.Ident); ok {
							switch id.Name {
							case "part":
								part = info.Defs[id]
							case "final":
								final = info.Defs[id]
							}
						}
					}
				}
			}
			uses := func(e ast.Expr, o types.Object) bool {
				id, ok := e.(*ast.Ident)
				return ok && o != nil && info.Uses[id] == o
			}
			removed, renamed := false, false
			for _, st := range fd.Body.List {
				if df, ok := st.(*ast.DeferStmt); ok {
					if lit, ok := df.Call.Fun.(*ast.FuncLit); ok {
						ast.Inspect(lit.Body, func(x ast.Node) bool {
							c, ok := x.(*ast.CallExpr)
							if !ok || len(c.Args) != 1 || removed {
								return true
							}
							if se, ok := c.Fun.(*ast.SelectorExpr); ok && pkgOf(se.X) == "os" && se.Sel.Name == "RemoveAll" && uses(c.Args[0], part) {
								allowed[se.Pos()], removed = true, true
							}
							return true
						})
					}
					continue
				}
				ast.Inspect(st, func(x ast.Node) bool {
					if _, ok := x.(*ast.FuncLit); ok {
						return false // a rename inside a closure is not the one
					}
					c, ok := x.(*ast.CallExpr)
					if !ok || len(c.Args) != 2 || renamed {
						return true
					}
					if se, ok := c.Fun.(*ast.SelectorExpr); ok && pkgOf(se.X) == "os" && se.Sel.Name == "Rename" && uses(c.Args[0], part) && uses(c.Args[1], final) {
						allowed[se.Pos()], renamed = true, true
					}
					return true
				})
			}
		}
	}

	resolved := 0
	for i, f := range fl {
		for _, im := range f.Imports {
			p := strings.Trim(im.Path.Value, `"`)
			if (p == "os" || p == "syscall") && im.Name != nil {
				out = append(out, fmt.Sprintf("%s: %s is imported under another name", names[i], p))
			}
			if !importAllowed[p] {
				out = append(out, fmt.Sprintf("%s: imports %s, which the package did not import when the guard was written (a removal could be reached through it): review it and add it to importAllowed", names[i], p))
			}
		}
		ast.Inspect(f, func(x ast.Node) bool {
			if c, ok := x.(*ast.CallExpr); ok {
				if se, ok := c.Fun.(*ast.SelectorExpr); ok && pkgOf(se.X) == "os" && se.Sel.Name == "OpenFile" {
					openCalls[se.Pos()] = true
					if len(c.Args) != 3 || !flagsNamed(c.Args[1]) {
						out = append(out, fmt.Sprintf("%s: os.OpenFile with a flag that is not written from the named flags at %s", names[i], scanFset.Position(se.Pos())))
					}
				}
				return true
			}
			se, ok := x.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if p := pkgOf(se.X); p != "" {
				if p == "os" {
					resolved++
				}
				if p == "os" && se.Sel.Name == "OpenFile" && !openCalls[se.Pos()] {
					out = append(out, fmt.Sprintf("%s: os.OpenFile used other than as a call at %s", names[i], scanFset.Position(se.Pos())))
				}
				if forbiddenName(p, se.Sel.Name) && !allowed[se.Pos()] {
					out = append(out, fmt.Sprintf("%s: %s.%s at %s", names[i], p, se.Sel.Name, scanFset.Position(se.Pos())))
				}
				return true
			}
			if sel, ok := info.Selections[se]; ok {
				if fn, ok := sel.Obj().(*types.Func); ok && fn.Name() == "Truncate" {
					out = append(out, fmt.Sprintf("%s: a Truncate method (%s) at %s", names[i], fn.Type(), scanFset.Position(se.Pos())))
				}
			}
			return true
		})
	}
	if resolved == 0 {
		out = append(out, "the type information of os could not be resolved: the scan proves nothing")
	}
	return out
}

// importAllowed is the set of packages the non-test sources import today (review #1184 H3).
var importAllowed = set("bytes", "context", "crypto/sha256", "encoding/hex", "encoding/json", "errors", "io", "os", "path/filepath", "regexp", "sort", "strings", "sync", "syscall", "time",
	"github.com/nevzatcirak/cirak/internal/workspace",
	// FIX-2142: the start cap's sentence detail; reviewed, a leaf of fmt, regexp, sort and strings only (TestTheReasonTextPackageStaysALeaf), it removes nothing
	"github.com/nevzatcirak/cirak/internal/reasontext")

func set(n ...string) map[string]bool {
	m := map[string]bool{}
	for _, x := range n {
		m[x] = true
	}
	return m
}

var scanFset = token.NewFileSet()

// scanImporter resolves the standard library from source and gives every other import an empty package (the scan needs os and syscall, not the module's own packages).
var scanImporter = importerFunc{std: importer.ForCompiler(scanFset, "source", nil)}

type importerFunc struct{ std types.Importer }

func (i importerFunc) Import(path string) (*types.Package, error) {
	if strings.Contains(strings.Split(path, "/")[0], ".") {
		p := types.NewPackage(path, filepath.Base(path))
		p.MarkComplete()
		return p, nil
	}
	return i.std.Import(path)
}

func packageSources(t *testing.T) map[string]string {
	t.Helper()
	es, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range es {
		n := e.Name()
		if strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
			b, err := os.ReadFile(n)
			if err != nil {
				t.Fatal(err)
			}
			out[n] = string(b)
		}
	}
	if len(out) < 3 {
		t.Fatalf("only %d sources were read", len(out))
	}
	return out
}

func TestTheSourcesOfThePackageHaveOnlyTheTwoAllowedFileRemovals(t *testing.T) {
	if v := scanSources(packageSources(t)); len(v) != 0 {
		t.Fatalf("violations: %v", v)
	}
}

// The guard has teeth: each of these changes to export.go (or another source) is a use it must find.
func TestTheDeleteGuardFindsEveryFormOfARemoval(t *testing.T) {
	const tail = "	ok = true\n	h := sha256.Sum256(raw)"
	for name, edit := range map[string]func(map[string]string){
		"B6: os.RemoveAll of another `part` in Export": func(f map[string]string) {
			f["export.go"] = strings.Replace(f["export.go"], tail, "	if part := filepath.Join(idDir, \"..\", \"x\"); len(files) > 999 {\n		_ = os.RemoveAll(part)\n	}\n"+tail, 1)
		},
		"a shadowing `part` inside the deferred closure": func(f map[string]string) {
			f["export.go"] = strings.Replace(f["export.go"], "		if !ok {\n			_ = os.RemoveAll(part)", "		if part := filepath.Join(idDir, \"..\", \"x\"); !ok {\n			_ = os.RemoveAll(part)", 1)
		},
		"os.RemoveAll(part) outside the deferred closure": func(f map[string]string) {
			f["export.go"] = strings.Replace(f["export.go"], tail, "	_ = os.RemoveAll(part)\n"+tail, 1)
		},
		"a second os.Rename(part, final) elsewhere": func(f map[string]string) {
			f["manager.go"] += "\nfunc zz() {\n	part, final := \"a\", \"b\"\n	_ = os.Rename(part, final)\n}\n"
			f["manager.go"] = strings.Replace(f["manager.go"], "import (", "import (\n	\"os\"", 1)
		},
		"a method value": func(f map[string]string) {
			f["export.go"] = strings.Replace(f["export.go"], tail, "	rm := os.RemoveAll\n	_ = rm\n"+tail, 1)
		},
		"os.OpenFile with O_TRUNC": func(f map[string]string) {
			f["export.go"] = strings.Replace(f["export.go"], tail, "	_, _ = os.OpenFile(\"x\", os.O_WRONLY|os.O_TRUNC, 0)\n"+tail, 1)
		},
		"(*os.File).Truncate": func(f map[string]string) {
			f["export.go"] = strings.Replace(f["export.go"], tail, "	if f2, err := os.Open(\"x\"); err == nil {\n		_ = f2.Truncate(0)\n	}\n"+tail, 1)
		},
		"os.Truncate": func(f map[string]string) {
			f["export.go"] = strings.Replace(f["export.go"], tail, "	_ = os.Truncate(\"x\", 0)\n"+tail, 1)
		},
		"os.WriteFile": func(f map[string]string) {
			f["export.go"] = strings.Replace(f["export.go"], tail, "	_ = os.WriteFile(\"x\", nil, 0o600)\n"+tail, 1)
		},
		"an aliased os import used for a removal": func(f map[string]string) {
			f["manager.go"] = strings.Replace(f["manager.go"], "import (", "import (\n	xos \"os\"", 1) + "\nfunc zq() { _ = xos.RemoveAll(\"x\") }\n"
		},
		"an aliased os import used for nothing yet": func(f map[string]string) {
			f["manager.go"] = strings.Replace(f["manager.go"], "import (", "import (\n	xos \"os\"", 1) + "\nfunc zq() int { return xos.Getpid() }\n"
		},
		"syscall.Unlinkat": func(f map[string]string) {
			f["export.go"] = strings.Replace(f["export.go"], tail, "	_ = syscall.Unlinkat(0, \"x\")\n"+tail, 1)
		},
		"syscall.Ftruncate": func(f map[string]string) {
			f["export.go"] = strings.Replace(f["export.go"], tail, "	_ = syscall.Ftruncate(0, 0)\n"+tail, 1)
		},
		"syscall.O_TRUNC": func(f map[string]string) {
			f["export.go"] = strings.Replace(f["export.go"], tail, "	_ = syscall.O_TRUNC\n"+tail, 1)
		},
		// review #1184 H3: B's bypass probes
		"io/ioutil.WriteFile (it truncates an existing file)": func(f map[string]string) {
			f["manager.go"] = strings.Replace(f["manager.go"], "import (", "import (\n	\"io/ioutil\"", 1) + "\nfunc zi() { _ = ioutil.WriteFile(\"x\", nil, 0o600) }\n"
		},
		"os/exec running rm": func(f map[string]string) {
			f["manager.go"] = strings.Replace(f["manager.go"], "import (", "import (\n	\"os/exec\"", 1) + "\nfunc ze() { _ = exec.Command(\"rm\", \"-rf\", \"x\").Run() }\n"
		},
		"a raw syscall number": func(f map[string]string) {
			f["export.go"] = strings.Replace(f["export.go"], tail, "	_, _, _ = syscall.Syscall(syscall.SYS_UNLINKAT, 0, 0, 0)\n"+tail, 1)
		},
		"a numeric truncate flag": func(f map[string]string) {
			f["export.go"] = strings.Replace(f["export.go"], tail, "	_, _ = os.OpenFile(\"x\", os.O_WRONLY|0x200, 0)\n"+tail, 1)
		},
		"an OpenFile flag held in a variable": func(f map[string]string) {
			f["export.go"] = strings.Replace(f["export.go"], tail, "	fl := os.O_WRONLY\n	_, _ = os.OpenFile(\"x\", fl, 0)\n"+tail, 1)
		},
		"os.OpenFile as a method value": func(f map[string]string) {
			f["export.go"] = strings.Replace(f["export.go"], tail, "	of := os.OpenFile\n	_ = of\n"+tail, 1)
		},
		"Truncate through an interface": func(f map[string]string) {
			f["export.go"] = strings.Replace(f["export.go"], tail, "	if f2, err := os.Open(\"x\"); err == nil {\n		var tr interface{ Truncate(int64) error } = f2\n		_ = tr.Truncate(0)\n	}\n"+tail, 1)
		},
		"golang.org/x/sys/unix": func(f map[string]string) {
			f["manager.go"] = strings.Replace(f["manager.go"], "import (", "import (\n	\"golang.org/x/sys/unix\"", 1) + "\nfunc zu() { _ = unix.Unlinkat(0, \"x\", 0) }\n"
		},
		"a helper package of the module": func(f map[string]string) {
			f["manager.go"] = strings.Replace(f["manager.go"], "import (", "import (\n	\"github.com/nevzatcirak/cirak/internal/zzrm\"", 1) + "\nfunc zh() { zzrm.Do(\"x\") }\n"
		},
		"reflect (a method found by name)": func(f map[string]string) {
			f["manager.go"] = strings.Replace(f["manager.go"], "import (", "import (\n	\"reflect\"", 1) + "\nfunc zr(v any) { _ = reflect.ValueOf(v).MethodByName(\"Truncate\") }\n"
		},
	} {
		f := packageSources(t)
		before := f["export.go"] + f["manager.go"]
		edit(f)
		if f["export.go"]+f["manager.go"] == before {
			t.Fatalf("%s: the edit did not apply", name)
		}
		if v := scanSources(f); len(v) == 0 {
			t.Errorf("%s: the guard found nothing", name)
		}
	}
}

// A scan that cannot see `os` proves nothing and says so.
func TestAScanThatCannotResolveOsIsAFailure(t *testing.T) {
	if v := scanSources(map[string]string{"export.go": "package wslife\n", "a.go": "package wslife\n"}); len(v) == 0 {
		t.Fatal("sources with no os at all passed the guard")
	}
}
