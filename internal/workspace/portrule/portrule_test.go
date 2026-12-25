package portrule

import (
	"bufio"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Case is one line of testdata/rule.txt.
type ruleCase struct {
	Text string
	App  bool
}

func readTable(t *testing.T) []ruleCase {
	t.Helper()
	f, err := os.Open("testdata/rule.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []ruleCase
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := sc.Text()
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		i := strings.LastIndexByte(l, ' ')
		txt, err := strconv.Unquote(l[:i])
		if err != nil || (l[i+1:] != "app" && l[i+1:] != "no") {
			t.Fatalf("bad line %q", l)
		}
		out = append(out, ruleCase{txt, l[i+1:] == "app"})
	}
	if len(out) < 30 {
		t.Fatalf("the table has %d rows", len(out))
	}
	return out
}

func TestTheRuleOfAnApplicationPortIsTheTable(t *testing.T) {
	for _, c := range readTable(t) {
		n, ok := AppText(c.Text)
		if ok != c.App {
			t.Errorf("AppText(%q) = %v, want %v", c.Text, ok, c.App)
		}
		if ok && strconv.Itoa(n) != c.Text {
			t.Errorf("AppText(%q) = %d: not the same number", c.Text, n)
		}
		if p, pok := Parse(c.Text); pok && App(p) != c.App {
			t.Errorf("App(%d) = %v, want %v", p, App(p), c.App)
		}
	}
}

func TestEveryPortFromOneTo65535FollowsTheRuleAndParsesBackItsOwnText(t *testing.T) {
	for p := 1; p <= Max; p++ {
		want := p >= Min && p != OpenCode && p != CodeServer
		if App(p) != want {
			t.Fatalf("App(%d) = %v", p, App(p))
		}
		if n, ok := Parse(strconv.Itoa(p)); !ok || n != p {
			t.Fatalf("Parse(%d) = %d %v", p, n, ok)
		}
	}
	for _, p := range []int{-1, 0, Max + 1, 1 << 20} {
		if App(p) {
			t.Errorf("App(%d)", p)
		}
	}
}

func TestTheRefusedSetIsCiraksOwnListeningPorts(t *testing.T) {
	if Refused() != [2]int{4096, 8080} {
		t.Errorf("refused: %v", Refused())
	}
	r := Refused()
	r[0] = 3000 // a copy: the rule does not change
	if !App(3000) || App(4096) {
		t.Error("the refused set was changed through its copy")
	}
}

func TestThePackageHasNoDependency(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "portrule.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Imports) != 0 {
		t.Errorf("portrule imports %d packages: the wrapper and the record must read one rule with nothing behind it", len(f.Imports))
	}
	names, _ := filepath.Glob("*.go")
	for _, n := range names {
		if !strings.HasSuffix(n, "_test.go") && n != "portrule.go" {
			t.Errorf("another file in portrule: %s", n)
		}
	}
}
