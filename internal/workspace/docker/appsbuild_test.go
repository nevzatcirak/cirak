package docker

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"debug/elf"
	"encoding/binary"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// W7 / task #1693: the command that makes the apps volume's directory from a release archive and the operator's Claude binary. Fake ELF programs (a header and program headers: enough for
// debug/elf), a real directory in a temporary tree.

// fakeELF is a 64-bit little-endian executable of the machine, with a PT_INTERP segment when dynamic.
func fakeELF(m elf.Machine, dynamic bool, pad int) []byte {
	var b bytes.Buffer
	phnum := uint16(1)
	if dynamic {
		phnum = 2
	}
	b.Write([]byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	for _, v := range []any{uint16(elf.ET_EXEC), uint16(m), uint32(1), uint64(0x400000), uint64(64), uint64(0), uint32(0), uint16(64), uint16(56), phnum, uint16(64), uint16(0), uint16(0)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	ph := func(t elf.ProgType) {
		for _, v := range []any{uint32(t), uint32(5), uint64(0), uint64(0), uint64(0), uint64(0), uint64(0), uint64(8)} {
			_ = binary.Write(&b, binary.LittleEndian, v)
		}
	}
	ph(elf.PT_LOAD)
	if dynamic {
		ph(elf.PT_INTERP)
	}
	b.Write(bytes.Repeat([]byte{0}, pad))
	return b.Bytes()
}

type member struct {
	name string
	typ  byte
	data []byte
	link string
}

func makeArchive(t *testing.T, ms ...member) []byte {
	t.Helper()
	var raw bytes.Buffer
	zw := gzip.NewWriter(&raw)
	tw := tar.NewWriter(zw)
	for _, m := range ms {
		typ := m.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		if err := tw.WriteHeader(&tar.Header{Name: m.name, Typeflag: typ, Mode: 0o755, Size: int64(len(m.data)), Linkname: m.link}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(m.data); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	zw.Close()
	return raw.Bytes()
}

func goodArchive(t *testing.T, m elf.Machine) []byte {
	return makeArchive(t, member{name: "cirak-ws-run", data: fakeELF(m, false, 10)}, member{name: "cirak-ws-agent", data: fakeELF(m, false, 20)}, member{name: "LICENSE", data: []byte("Apache-2.0")})
}

func outDir(t *testing.T) string { return filepath.Join(t.TempDir(), "apps") }

func TestTheAppsDirectoryIsBuiltCleanAndItsPinIsTheProviders(t *testing.T) {
	out := outDir(t)
	claude := fakeELF(elf.EM_AARCH64, true, 30) // the Claude binary may be dynamic
	res, err := BuildAppsDir(goodArchive(t, elf.EM_AARCH64), claude, out)
	if err != nil {
		t.Fatal(err)
	}
	if res.Machine != "arm64" || !digestPattern.MatchString(res.Digest) || len(res.ClaudeSHA256) != 64 {
		t.Fatalf("result %+v", res)
	}
	// the pin is what the provider computes over the tree, and the provider's own check accepts the tree for every app
	got, err := VolumeDigest(os.DirFS(out))
	if err != nil || got != res.Digest {
		t.Fatalf("VolumeDigest %q %v, want %q", got, err, res.Digest)
	}
	for _, p := range []string{"bin/cirak-ws-run", "bin/cirak-ws-agent", "bin/claude"} {
		i, err := os.Lstat(filepath.Join(out, p))
		if err != nil || !i.Mode().IsRegular() || i.Mode().Perm() != 0o755 {
			t.Errorf("%s: %v %v", p, i, err)
		}
	}
	if i, _ := os.Lstat(out); i.Mode().Perm() != 0o755 {
		t.Errorf("the directory is %o", i.Mode().Perm())
	}
	if _, err := os.Lstat(filepath.Join(out, "LICENSE")); err == nil {
		t.Error("a licence text of the archive was copied into the volume")
	}
	// the same inputs give the same pin; another Claude binary gives another
	res2, err := BuildAppsDir(goodArchive(t, elf.EM_AARCH64), claude, outDir(t))
	if err != nil || res2.Digest != res.Digest {
		t.Errorf("a second build: %v %v", res2.Digest, err)
	}
	res3, _ := BuildAppsDir(goodArchive(t, elf.EM_AARCH64), fakeELF(elf.EM_AARCH64, true, 31), outDir(t))
	if res3.Digest == res.Digest {
		t.Error("another claude gave the same pin")
	}
}

func TestTheAppsDirectoryRefusesWhatIsNotAReleaseOfCirak(t *testing.T) {
	run := fakeELF(elf.EM_X86_64, false, 1)
	cl := fakeELF(elf.EM_X86_64, true, 1)
	big := make([]byte, maxPartBytes+1)
	cases := map[string]struct {
		archive, claude []byte
	}{
		"not gzip":               {[]byte("hello"), cl},
		"the agent is missing":   {makeArchive(t, member{name: "cirak-ws-run", data: run}), cl},
		"the wrapper is missing": {makeArchive(t, member{name: "cirak-ws-agent", data: run}), cl},
		"a link":                 {makeArchive(t, member{name: "cirak-ws-run", data: run}, member{name: "cirak-ws-agent", typ: tar.TypeSymlink, link: "/bin/sh"}), cl},
		"a hard link":            {makeArchive(t, member{name: "cirak-ws-run", data: run}, member{name: "cirak-ws-agent", typ: tar.TypeLink, link: "cirak-ws-run"}), cl},
		"a directory":            {makeArchive(t, member{name: "cirak-ws-run", data: run}, member{name: "cirak-ws-agent", data: run}, member{name: "bin", typ: tar.TypeDir}), cl},
		"a path":                 {makeArchive(t, member{name: "x/cirak-ws-run", data: run}, member{name: "cirak-ws-agent", data: run}), cl},
		"a parent path":          {makeArchive(t, member{name: "../cirak-ws-run", data: run}, member{name: "cirak-ws-agent", data: run}), cl},
		"a duplicate":            {makeArchive(t, member{name: "cirak-ws-run", data: run}, member{name: "cirak-ws-run", data: run}, member{name: "cirak-ws-agent", data: run}), cl},
		"too many members":       {makeArchive(t, member{name: "cirak-ws-run", data: run}, member{name: "cirak-ws-agent", data: run}, member{name: "a"}, member{name: "b"}, member{name: "c"}, member{name: "d"}, member{name: "e"}, member{name: "f"}, member{name: "g"}), cl},
		"an oversize program":    {makeArchive(t, member{name: "cirak-ws-run", data: big}, member{name: "cirak-ws-agent", data: run}), cl},
		"an empty program":       {makeArchive(t, member{name: "cirak-ws-run"}, member{name: "cirak-ws-agent", data: run}), cl},
		"not an ELF program":     {makeArchive(t, member{name: "cirak-ws-run", data: []byte("#!/bin/sh\n")}, member{name: "cirak-ws-agent", data: run}), cl},
		"a dynamic wrapper":      {makeArchive(t, member{name: "cirak-ws-run", data: fakeELF(elf.EM_X86_64, true, 1)}, member{name: "cirak-ws-agent", data: run}), cl},
		"a dynamic agent":        {makeArchive(t, member{name: "cirak-ws-run", data: run}, member{name: "cirak-ws-agent", data: fakeELF(elf.EM_X86_64, true, 1)}), cl},
		"a 32-bit machine":       {makeArchive(t, member{name: "cirak-ws-run", data: fakeELF(elf.EM_386, false, 1)}, member{name: "cirak-ws-agent", data: run}), cl},
		"two machines":           {makeArchive(t, member{name: "cirak-ws-run", data: fakeELF(elf.EM_AARCH64, false, 1)}, member{name: "cirak-ws-agent", data: run}), cl},
		"claude for another cpu": {goodArchive(t, elf.EM_X86_64), fakeELF(elf.EM_AARCH64, true, 1)},
		"claude is not an ELF":   {goodArchive(t, elf.EM_X86_64), []byte("#!/usr/bin/env node\n")},
		"claude is empty":        {goodArchive(t, elf.EM_X86_64), nil},
	}
	for name, c := range cases {
		out := outDir(t)
		if _, err := BuildAppsDir(c.archive, c.claude, out); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := os.Lstat(out); err == nil {
			t.Errorf("%s: left %s behind", name, out)
		}
	}
	// the output path: relative, unclean, or already there (nothing is overwritten)
	for name, out := range map[string]string{"relative": "apps", "unclean": t.TempDir() + "/a/../apps"} {
		if _, err := BuildAppsDir(goodArchive(t, elf.EM_X86_64), cl, out); err == nil {
			t.Errorf("%s output path accepted", name)
		}
	}
	existing := t.TempDir()
	marker := filepath.Join(existing, "keep")
	if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildAppsDir(goodArchive(t, elf.EM_X86_64), cl, existing); err == nil {
		t.Error("an existing directory was used")
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "x" {
		t.Error("an existing directory was changed or removed")
	}
}

func TestTheAppsDirectoryIsMadeWhateverTheUmaskIs(t *testing.T) {
	old := setUmask(0o077)
	defer setUmask(old)
	out := outDir(t)
	if _, err := BuildAppsDir(goodArchive(t, elf.EM_X86_64), fakeELF(elf.EM_X86_64, true, 1), out); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"", "bin", "bin/claude", "bin/cirak-ws-run"} {
		i, err := os.Lstat(filepath.Join(out, p))
		if err != nil || i.Mode().Perm() != 0o755 {
			t.Errorf("%q: %v %v", p, i, err)
		}
	}
}

func TestTheReleaseAssetNameIsOneOfTwoArchitectures(t *testing.T) {
	if WsPartsAssetName("amd64") != "cirak-ws-parts_linux_amd64.tar.gz" || WsPartsAssetName("arm64") != "cirak-ws-parts_linux_arm64.tar.gz" {
		t.Error("the asset names")
	}
	for _, a := range []string{"", "386", "arm", "../amd64", strings.Repeat("a", 100)} {
		if WsPartsAssetName(a) != "" {
			t.Errorf("%q has an asset", a)
		}
	}
}

// BuildAppsDirFor is BuildAppsDir for a named architecture: the programs must be for it (A P3-2 of #1705).
func TestTheAppsDirectoryIsBuiltOnlyForTheArchitectureAsked(t *testing.T) {
	cl := fakeELF(elf.EM_X86_64, true, 3)
	for arch, ok := range map[string]bool{"amd64": true, "arm64": false, "": true, "386": false} {
		out := filepath.Join(t.TempDir(), "apps")
		_, err := BuildAppsDirFor(goodArchive(t, elf.EM_X86_64), cl, out, arch)
		if (err == nil) != ok {
			t.Errorf("arch %q: err %v", arch, err)
		}
		if _, e := os.Lstat(out); (e == nil) != ok {
			t.Errorf("arch %q: directory present %v", arch, e == nil)
		}
	}
}

// DOCKER-8-2 (D240): the parts without Claude. A first install brings the wrapper and the agent and never Claude Code (Cirak does not redistribute it); removal, export, publish and clean need
// the volume, and a template with no `claude_cli` needs no bin/claude.
func TestThePartsWithoutClaudeAreBuiltCleanAndFitATemplateWithNoClaude(t *testing.T) {
	out := outDir(t)
	res, err := BuildPartsOnlyFor(goodArchive(t, elf.EM_AARCH64), out, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	if res.Machine != "arm64" || !digestPattern.MatchString(res.Digest) || res.ClaudeSHA256 != "" {
		t.Fatalf("result %+v", res)
	}
	if got, err := VolumeDigest(os.DirFS(out)); err != nil || got != res.Digest {
		t.Fatalf("VolumeDigest %q %v, want %q", got, err, res.Digest)
	}
	for _, p := range []string{"bin/cirak-ws-run", "bin/cirak-ws-agent"} {
		if i, err := os.Lstat(filepath.Join(out, p)); err != nil || !i.Mode().IsRegular() || i.Mode().Perm() != 0o755 {
			t.Errorf("%s: %v %v", p, i, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(out, "bin", "claude")); err == nil {
		t.Error("a Claude binary is in a volume that was built without one")
	}
	if ents, _ := os.ReadDir(filepath.Join(out, "bin")); len(ents) != 2 {
		t.Errorf("bin holds %d entries, want the two parts", len(ents))
	}
	// the provider's own check takes the tree for a template with the agent and no Claude, and refuses it for one that asks for Claude
	if err := CheckVolume(os.DirFS(out), workspace.Apps{Agent: true, Volume: res.Digest}, res.Digest); err != nil {
		t.Errorf("the agent without Claude: %v", err)
	}
	if err := CheckVolume(os.DirFS(out), workspace.Apps{Agent: true, ClaudeCLI: true, Volume: res.Digest}, res.Digest); err == nil {
		t.Error("a template that asks for Claude was given a volume with none")
	}
	// the same archive gives the same pin; a build with Claude gives another (the pin says which kind of volume it is)
	again, err := BuildPartsOnlyFor(goodArchive(t, elf.EM_AARCH64), outDir(t), "arm64")
	if err != nil || again.Digest != res.Digest {
		t.Errorf("a second build: %v %v", again.Digest, err)
	}
	with, _ := BuildAppsDirFor(goodArchive(t, elf.EM_AARCH64), fakeELF(elf.EM_AARCH64, true, 30), outDir(t), "arm64")
	if with.Digest == res.Digest {
		t.Error("a volume with Claude and one without have the same pin")
	}
}

func TestThePartsWithoutClaudeKeepEveryRefusalOfTheBuildWithIt(t *testing.T) {
	good := goodArchive(t, elf.EM_X86_64)
	for name, c := range map[string]struct {
		archive []byte
		out     string
		arch    string
	}{
		"programs of another machine than asked": {good, outDir(t), "arm64"},
		"a dynamic wrapper":                      {makeArchive(t, member{name: "cirak-ws-run", data: fakeELF(elf.EM_X86_64, true, 10)}, member{name: "cirak-ws-agent", data: fakeELF(elf.EM_X86_64, false, 20)}), outDir(t), "amd64"},
		"a relative output":                      {good, "apps", "amd64"},
		"an architecture with no asset":          {good, outDir(t), "386"},
		"a part missing":                         {makeArchive(t, member{name: "cirak-ws-run", data: fakeELF(elf.EM_X86_64, false, 10)}), outDir(t), "amd64"},
	} {
		if _, err := BuildPartsOnlyFor(c.archive, c.out, c.arch); err == nil {
			t.Errorf("%s: accepted", name)
		} else if filepath.IsAbs(c.out) {
			if _, serr := os.Lstat(c.out); serr == nil {
				t.Errorf("%s: a directory was left behind", name)
			}
		}
	}
	out := outDir(t)
	if err := os.Mkdir(out, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildPartsOnlyFor(good, out, "amd64"); err == nil {
		t.Error("an existing output directory was used")
	}
}

// D's P3 in #2972 (TRIAL-D244): the Claude binary's size guard is pinned at its edge. One byte over the volume's file bound is "too large" (and nothing is made); exactly at the bound the size is fine and
// the refusal is the ELF check's, a different word: so `>` cannot become `>=` and the bound cannot go. (A slice of zeros of that size is address space, not memory: nothing reads it.)
func TestAClaudeBinaryOverTheVolumesFileBoundIsTooLargeAndOneAtTheBoundIsNot(t *testing.T) {
	for name, tc := range map[string]struct {
		size     int
		tooLarge bool
	}{
		"empty":                {0, true},
		"one byte over":        {maxClaudeBytes + 1, true},
		"exactly at the bound": {maxClaudeBytes, false},
	} {
		out := outDir(t)
		_, err := BuildAppsDir(goodArchive(t, elf.EM_X86_64), make([]byte, tc.size), out)
		if err == nil {
			t.Fatalf("%s: accepted", name)
		}
		if got := strings.Contains(err.Error(), "empty or too large"); got != tc.tooLarge {
			t.Errorf("%s: %q says too large = %v, want %v", name, err, got, tc.tooLarge)
		}
		if _, serr := os.Lstat(out); serr == nil {
			t.Errorf("%s: %s was left behind", name, out)
		}
	}
}
