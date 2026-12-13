package wslife

import (
	"os"
	"strings"
	"testing"
)

// scanSources reads the sources of the package and returns every use of a call that removes, truncates, renames or rewrites a file that is not the one allowed place (STUB).
func scanSources(files map[string]string) []string { return nil }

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
		"an aliased os import": func(f map[string]string) {
			f["manager.go"] = strings.Replace(f["manager.go"], "import (", "import (\n	xos \"os\"", 1) + "\nfunc zq() { _ = xos.RemoveAll(\"x\") }\n"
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
