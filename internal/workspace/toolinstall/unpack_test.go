package toolinstall

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type tarEntry struct {
	name, link, body string
	typ              byte
	mode             int64
}

func makeTarGz(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Name: e.name, Typeflag: typ, Mode: e.mode, Linkname: e.link, Size: int64(len(e.body))}
		if typ != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			_, _ = tw.Write([]byte(e.body))
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func unpackBytes(t *testing.T, b []byte, strip int) (string, string, error) {
	t.Helper()
	parent := t.TempDir()
	src := filepath.Join(parent, "a.tar.gz")
	if err := os.WriteFile(src, b, 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(parent, "dest")
	if err := os.Mkdir(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	return parent, dest, unpackTarGz(src, dest, strip)
}

func TestUnpackKeepsAGoodTreeStripsOwnerBitsAndGroupWrite(t *testing.T) {
	b := makeTarGz(t, []tarEntry{
		{name: "top/", typ: tar.TypeDir, mode: 0o777},
		{name: "top/bin/", typ: tar.TypeDir, mode: 0o755},
		{name: "top/bin/tool", body: "#!/bin/sh\n", mode: 0o4777},
		{name: "top/lib/data", body: "x", mode: 0o666},
		{name: "top/bin/alias", typ: tar.TypeSymlink, link: "tool"},
		{name: "top/bin/up", typ: tar.TypeSymlink, link: "../lib/data"},
		{name: "top/bin/hard", typ: tar.TypeLink, link: "top/bin/tool"},
	})
	_, dest, err := unpackBytes(t, b, 1)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dest, "bin/tool"))
	if err != nil || fi.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 || fi.Mode().Perm()&0o022 != 0 || fi.Mode().Perm()&0o111 == 0 {
		t.Errorf("bin/tool: %v %v", fi, err)
	}
	for _, p := range []string{".", "bin", "lib", "lib/data"} {
		if fi, err := os.Stat(filepath.Join(dest, p)); err != nil || fi.Mode().Perm()&0o022 != 0 {
			t.Errorf("%s: %v %v", p, fi, err)
		}
	}
	if l, err := os.Readlink(filepath.Join(dest, "bin/alias")); err != nil || l != "tool" {
		t.Errorf("alias: %q %v", l, err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "bin/up")); err != nil || string(b) != "x" {
		t.Errorf("up: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "bin/hard")); err != nil || string(b) != "#!/bin/sh\n" {
		t.Errorf("hard: %q %v", b, err)
	}
}

func TestUnpackRefusesAHostileArchiveAndLeavesNothingOutside(t *testing.T) {
	for name, es := range map[string][]tarEntry{
		"dotdot":                        {{name: "top/../../evil", body: "x", mode: 0o644}},
		"dotdot first":                  {{name: "../evil", body: "x", mode: 0o644}},
		"absolute":                      {{name: "/etc/evil", body: "x", mode: 0o644}},
		"absolute symlink":              {{name: "top/l", typ: tar.TypeSymlink, link: "/etc/passwd"}},
		"escaping symlink":              {{name: "top/l", typ: tar.TypeSymlink, link: "../../../etc/passwd"}},
		"write through link":            {{name: "top/l", typ: tar.TypeSymlink, link: ".."}, {name: "top/l/evil", body: "x", mode: 0o644}},
		"hardlink outside":              {{name: "top/h", typ: tar.TypeLink, link: "../evil"}},
		"hardlink absolute":             {{name: "top/h", typ: tar.TypeLink, link: "/etc/passwd"}},
		"hardlink to the top directory": {{name: "top/h", typ: tar.TypeLink, link: "top"}},
		"device":                        {{name: "top/d", typ: tar.TypeChar}},
		"fifo":                          {{name: "top/f", typ: tar.TypeFifo}},
		"control byte":                  {{name: "top/a\x01b", body: "x", mode: 0o644}},
	} {
		parent, dest, err := unpackBytes(t, makeTarGz(t, es), 1)
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
		ents, _ := os.ReadDir(parent)
		for _, e := range ents {
			if e.Name() != "a.tar.gz" && e.Name() != "dest" {
				t.Errorf("%s: %s appeared next to the destination", name, e.Name())
			}
		}
		if _, e := os.Lstat(filepath.Join(dest, "..", "evil")); e == nil {
			t.Errorf("%s: a file was written outside", name)
		}
	}
}

func TestUnpackBoundsTheSizeAndTheNumberOfEntries(t *testing.T) {
	defer func(a int64, b int) { maxUnpackedBytes, maxEntries = a, b }(maxUnpackedBytes, maxEntries)
	maxUnpackedBytes, maxEntries = 1000, 3
	if _, _, err := unpackBytes(t, makeTarGz(t, []tarEntry{{name: "t/a", body: strings.Repeat("x", 1500), mode: 0o644}}), 1); err == nil {
		t.Error("an archive over the size bound was accepted")
	}
	if _, _, err := unpackBytes(t, makeTarGz(t, []tarEntry{{name: "t/a", body: "1", mode: 0o644}, {name: "t/b", body: "1", mode: 0o644}, {name: "t/c", body: "1", mode: 0o644}, {name: "t/d", body: "1", mode: 0o644}}), 1); err == nil {
		t.Error("an archive over the entry bound was accepted")
	}
	if _, _, err := unpackBytes(t, []byte("not a gzip"), 1); err == nil {
		t.Error("a file that is not a gzip tar was accepted")
	}
}

// R1939-B P2-1: a link whose target passes through an earlier link must not leave the tree, whichever order the archive has them in, while the ordinary `..` links of a real toolchain
// (node's bin/npm, a link to a link, a link to a file that comes later) are kept.
func TestUnpackRefusesAChainOfLinksThatLeavesTheTreeInEitherOrder(t *testing.T) {
	for name, es := range map[string][]tarEntry{
		"the probe of review 1944":     {{name: "top/sub/a", typ: tar.TypeSymlink, link: ".."}, {name: "top/e", typ: tar.TypeSymlink, link: "sub/a/.."}},
		"the same, the other order":    {{name: "top/e", typ: tar.TypeSymlink, link: "sub/a/.."}, {name: "top/sub/a", typ: tar.TypeSymlink, link: ".."}},
		"a deeper chain":               {{name: "top/a/b/c", typ: tar.TypeSymlink, link: "../.."}, {name: "top/x", typ: tar.TypeSymlink, link: "a/b/c/../.."}},
		"a link to a link that leaves": {{name: "top/one", typ: tar.TypeSymlink, link: ".."}, {name: "top/two", typ: tar.TypeSymlink, link: "one/.."}},
		"a loop":                       {{name: "top/p", typ: tar.TypeSymlink, link: "q"}, {name: "top/q", typ: tar.TypeSymlink, link: "p"}},
	} {
		parent, dest, err := unpackBytes(t, makeTarGz(t, es), 1)
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
		ents, _ := os.ReadDir(parent)
		for _, e := range ents {
			if e.Name() != "a.tar.gz" && e.Name() != "dest" {
				t.Errorf("%s: %s appeared next to the destination", name, e.Name())
			}
		}
		_ = dest
	}
	good := makeTarGz(t, []tarEntry{
		{name: "top/bin/", typ: tar.TypeDir, mode: 0o755},
		{name: "top/bin/npm", typ: tar.TypeSymlink, link: "../lib/node_modules/npm/bin/npm-cli.js"}, // the link comes before its target
		{name: "top/lib/node_modules/npm/bin/npm-cli.js", body: "x", mode: 0o755},
		{name: "top/bin/python", typ: tar.TypeSymlink, link: "python3"},
		{name: "top/bin/python3", typ: tar.TypeSymlink, link: "python3.12"},
		{name: "top/bin/python3.12", body: "py", mode: 0o755},
		{name: "top/sub/up", typ: tar.TypeSymlink, link: ".."}, // to the root of the tree itself: inside
		{name: "top/dangling", typ: tar.TypeSymlink, link: "nothing/here"},
	})
	_, dest, err := unpackBytes(t, good, 1)
	if err != nil {
		t.Fatalf("a real toolchain's links were refused: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "bin/npm")); err != nil || string(b) != "x" {
		t.Errorf("bin/npm: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "bin/python")); err != nil || string(b) != "py" {
		t.Errorf("bin/python: %q %v", b, err)
	}
}
