package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// #555 P3-1 and P3-2: the structural pin that main parses the liveness thresholds from the effective environment
// before it builds anything must not be satisfiable by a second, later assignment, and an invalid value must stop the
// start at once: exactly one call of execution.ParseLivenessEnv, and the statement right after it is
// `if err != nil { log.Fatal... }`.
func TestMainParsesTheLivenessThresholdsOnceAndStopsOnAnError(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var body *ast.BlockStmt
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == "main" {
			body = fd.Body
		}
	}
	if body == nil {
		t.Fatal("main.go has no func main")
	}
	calls := 0
	ast.Inspect(body, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "ParseLivenessEnv" {
				calls++
			}
		}
		return true
	})
	if calls != 1 {
		t.Fatalf("main calls ParseLivenessEnv %d times, want exactly 1", calls)
	}
	for i, st := range body.List {
		as, ok := st.(*ast.AssignStmt)
		if !ok || len(as.Rhs) != 1 {
			continue
		}
		c, ok := as.Rhs[0].(*ast.CallExpr)
		if !ok {
			continue
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "ParseLivenessEnv" {
			continue
		}
		if i+1 >= len(body.List) {
			t.Fatal("nothing follows ParseLivenessEnv")
		}
		next, ok := body.List[i+1].(*ast.IfStmt)
		if !ok {
			t.Fatal("the statement after ParseLivenessEnv is not an if on its error")
		}
		cond, ok := next.Cond.(*ast.BinaryExpr)
		if !ok || cond.Op != token.NEQ {
			t.Fatal("the statement after ParseLivenessEnv does not test err != nil")
		}
		fatal := false
		for _, s := range next.Body.List {
			if es, ok := s.(*ast.ExprStmt); ok {
				if call, ok := es.X.(*ast.CallExpr); ok {
					if fs, ok := call.Fun.(*ast.SelectorExpr); ok && (fs.Sel.Name == "Fatal" || fs.Sel.Name == "Fatalf") {
						fatal = true
					}
				}
			}
			if _, ok := s.(*ast.ReturnStmt); ok {
				fatal = true
			}
		}
		if !fatal {
			t.Fatal("an invalid liveness threshold does not stop the start")
		}
		return
	}
	t.Fatal("main does not assign the result of ParseLivenessEnv at the top level of its body")
}
