package docker

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// ADR-038 A1 VP1 and W7 (task #1693): the operator's one command that makes the apps volume's directory, `bin/cirak-ws-run`, `bin/cirak-ws-agent` and `bin/claude`, from the files of a
// release and the operator's own Claude Code binary, and prints its pin. Nothing here reads the network, runs a program or follows a link: the release archive and the Claude binary
// arrive as bytes (the command verified the archive against `checksums.txt` before it got here), and what is written is a clean tree that VolumeDigest accepts.
//
// Claude Code is not redistributed by Cirak. Its terms (https://code.claude.com/docs/en/legal-and-compliance: "All rights reserved", use subject to Anthropic's terms) do not let
// a third party publish the binary, so no release or image of Cirak holds it: the operator copies the binary they are licensed to use, and the volume holds that copy.

const (
	// wsPartsPrefix: the release asset of the two parts built from this repository, one per architecture: `cirak-ws-parts_linux_<amd64|arm64>.tar.gz`, listed in checksums.txt
	// and covered by the signature of checksums.txt like every other asset (.goreleaser.yaml).
	wsPartsPrefix = "cirak-ws-parts_linux_"

	maxPartBytes   = 96 << 20 // one program of the archive (the wrapper and the agent are a few MiB)
	maxClaudeBytes = maxVolumeFile
	maxPartMembers = 8 // the archive holds two programs, and may hold a licence file; more is refused
)

// WsPartsAssetName is the name of the release asset for an architecture ("amd64" or "arm64"), or "" for any other.
func WsPartsAssetName(goarch string) string {
	if goarch != "amd64" && goarch != "arm64" {
		return ""
	}
	return wsPartsPrefix + goarch + ".tar.gz"
}

// AppsBuild is what BuildAppsDir was given and what it made.
type AppsBuild struct {
	Digest       string // the pin, `sha256:<64 hex>`
	ClaudeSHA256 string // sha256 of the Claude binary that was copied (for the operator's record)
	// OpenCodeSHA256 is the sha256 of the OpenCode program that was copied (OC-C1), "" when none was.
	OpenCodeSHA256 string
	Machine        string // the ELF machine of the three programs: "amd64" or "arm64"
}

var (
	partNames = []string{"cirak-ws-run", "cirak-ws-agent"}
	machines  = map[elf.Machine]string{elf.EM_X86_64: "amd64", elf.EM_AARCH64: "arm64"}
)

// BuildAppsDir makes the directory `out` (it must not exist; its parent must) from the release archive (a .tar.gz holding `cirak-ws-run` and `cirak-ws-agent` as regular files and
// nothing else but, at most, a licence text) and the Claude binary, and returns the volume's pin. A part that is not an ELF program of the same machine as the others, a wrapper or agent
// that is not statically linked (the ADR relies on it: a dynamic one would need the image's loader), a member that is a link, a directory or has a path, a duplicate, or an
// oversize file is refused; on any refusal nothing is left behind. The tree is 0755 directories and 0755 programs, which VolumeDigest accepts.
func BuildAppsDir(archive, claude []byte, out string) (AppsBuild, error) {
	return BuildAppsDirFor(archive, claude, out, "")
}

// BuildAppsDirFor is BuildAppsDir for a named architecture ("amd64" or "arm64"; "" means whichever the programs are for): the programs and the Claude binary must be for exactly
// that machine, so that an asset name and the bytes in it cannot disagree.
func BuildAppsDirFor(archive, claude []byte, out, goarch string) (AppsBuild, error) {
	return buildAppsDir(archive, claude, true, out, goarch)
}

// BuildPartsOnlyFor is BuildAppsDirFor without Claude Code (DOCKER-8-2, D240): the volume holds `bin/cirak-ws-run` and `bin/cirak-ws-agent` and nothing else. A first install brings these, for
// Cirak never brings Claude Code along; removal, export, publish and clean need the volume, and a template with `agent` and no `claude_cli` needs no `bin/claude`. Every refusal of the build with
// Claude is kept. ClaudeSHA256 of the result is "".
func BuildPartsOnlyFor(archive []byte, out, goarch string) (AppsBuild, error) {
	return buildAppsDir(archive, nil, false, out, goarch)
}

func buildAppsDir(archive, claude []byte, withClaude bool, out, goarch string) (AppsBuild, error) {
	return buildAppsDirWith(archive, claude, withClaude, nil, out, goarch)
}

// BuildAppsDirWithOpenCode is BuildAppsDirFor or BuildPartsOnlyFor (withClaude says which) with the operator's own OpenCode program as `bin/opencode` as well (OC-C1, ADR-038 A19 part 2): an ELF program
// of the same machine as the parts, checked like the Claude binary, its sha256 returned for the operator's record. Nil opencode is none: the result is the same as without it.
func BuildAppsDirWithOpenCode(archive, claude []byte, withClaude bool, opencode []byte, out, goarch string) (AppsBuild, error) {
	return buildAppsDirWith(archive, claude, withClaude, opencode, out, goarch)
}

func buildAppsDirWith(archive, claude []byte, withClaude bool, opencode []byte, out, goarch string) (AppsBuild, error) {
	var res AppsBuild
	if goarch != "" && WsPartsAssetName(goarch) == "" {
		return res, fmt.Errorf("apps: no parts are built for the architecture %q", goarch)
	}
	if !filepath.IsAbs(out) || filepath.Clean(out) != out {
		return res, errors.New("apps: the output directory must be a clean absolute path")
	}
	parts, err := readWsParts(archive)
	if err != nil {
		return res, err
	}
	if withClaude && (len(claude) == 0 || int64(len(claude)) > maxClaudeBytes) {
		return res, errors.New("apps: the Claude binary is empty or too large")
	}
	if opencode != nil && (len(opencode) == 0 || int64(len(opencode)) > maxClaudeBytes) {
		return res, errors.New("apps: the OpenCode program is empty or too large")
	}
	machine := ""
	for _, n := range partNames {
		m, static, err := elfInfo(parts[n])
		if err != nil {
			return res, fmt.Errorf("apps: %s: %w", n, err)
		}
		if !static {
			return res, fmt.Errorf("apps: %s is not a statically linked program", n)
		}
		if machine != "" && m != machine {
			return res, errors.New("apps: the programs of the archive are for different machines")
		}
		machine = m
	}
	if goarch != "" && machine != goarch {
		return res, fmt.Errorf("apps: the programs of the archive are for %s, but %s was asked", machine, goarch)
	}
	if withClaude {
		cm, _, err := elfInfo(claude)
		if err != nil {
			return res, fmt.Errorf("apps: the Claude binary: %w", err)
		}
		if cm != machine {
			return res, fmt.Errorf("apps: the Claude binary is for %s, the programs of the release are for %s", cm, machine)
		}
	}
	if opencode != nil {
		om, _, err := elfInfo(opencode)
		if err != nil {
			return res, fmt.Errorf("apps: the OpenCode program: %w", err)
		}
		if om != machine {
			return res, fmt.Errorf("apps: the OpenCode program is for %s, the programs of the release are for %s", om, machine)
		}
	}
	if err := os.Mkdir(out, 0o700); err != nil { // fails when it exists: nothing is overwritten
		return res, fmt.Errorf("apps: cannot make %s: %w", out, err)
	}
	fail := func(err error) (AppsBuild, error) {
		_ = os.RemoveAll(out)
		return AppsBuild{}, err
	}
	if err := os.Chmod(out, 0o755); err != nil {
		return fail(err)
	}
	bin := filepath.Join(out, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		return fail(err)
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		return fail(err)
	}
	files := []struct {
		name string
		data []byte
	}{{"cirak-ws-run", parts["cirak-ws-run"]}, {"cirak-ws-agent", parts["cirak-ws-agent"]}}
	if withClaude {
		files = append(files, struct {
			name string
			data []byte
		}{"claude", claude})
	}
	if opencode != nil {
		files = append(files, struct {
			name string
			data []byte
		}{"opencode", opencode})
	}
	for _, f := range files {
		if err := writeProgram(filepath.Join(bin, f.name), f.data); err != nil {
			return fail(err)
		}
	}
	d, err := VolumeDigest(os.DirFS(out))
	if err != nil {
		return fail(err)
	}
	res = AppsBuild{Digest: d, Machine: machine}
	if withClaude {
		sum := sha256.Sum256(claude)
		res.ClaudeSHA256 = hex.EncodeToString(sum[:])
	}
	if opencode != nil {
		sum := sha256.Sum256(opencode)
		res.OpenCodeSHA256 = hex.EncodeToString(sum[:])
	}
	return res, nil
}

// writeProgram writes a new file (never over one, never through a link) and sets 0755 whatever the umask.
func writeProgram(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o755); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// readWsParts reads the archive and returns the two programs by name. Every member is checked as it is read: a regular file at the top of the archive, a plain name, no duplicate, at
// most maxPartBytes; the two programs must be there.
func readWsParts(archive []byte) (map[string][]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, errors.New("apps: the archive is not a gzip file")
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	parts := map[string][]byte{}
	seen := map[string]bool{}
	for n := 0; ; n++ {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errors.New("apps: the archive cannot be read")
		}
		if n >= maxPartMembers {
			return nil, errors.New("apps: the archive holds too many members")
		}
		if hdr.Typeflag != tar.TypeReg || filepath.Base(hdr.Name) != hdr.Name || hdr.Name == "." || hdr.Name == ".." {
			return nil, fmt.Errorf("apps: the archive member %q is not a regular file with a plain name", hdr.Name)
		}
		if seen[hdr.Name] {
			return nil, fmt.Errorf("apps: the archive holds %q twice", hdr.Name)
		}
		seen[hdr.Name] = true
		want := hdr.Name == partNames[0] || hdr.Name == partNames[1]
		if !want { // a licence text is allowed and ignored; anything that could be run is not taken from here
			if hdr.Size > 1<<20 {
				return nil, fmt.Errorf("apps: the archive member %q is too large", hdr.Name)
			}
			if _, err := io.Copy(io.Discard, io.LimitReader(tr, hdr.Size)); err != nil {
				return nil, errors.New("apps: the archive cannot be read")
			}
			continue
		}
		if hdr.Size <= 0 || hdr.Size > maxPartBytes {
			return nil, fmt.Errorf("apps: %s is empty or over %d bytes", hdr.Name, maxPartBytes)
		}
		b, err := io.ReadAll(io.LimitReader(tr, hdr.Size))
		if err != nil || int64(len(b)) != hdr.Size {
			return nil, errors.New("apps: the archive cannot be read")
		}
		parts[hdr.Name] = b
	}
	for _, n := range partNames {
		if len(parts[n]) == 0 {
			return nil, fmt.Errorf("apps: the archive has no %s", n)
		}
	}
	return parts, nil
}

// elfInfo says which machine an ELF program is for and whether it is static (no interpreter segment). Anything that is not a 64-bit little-endian executable of amd64 or arm64 is refused.
func elfInfo(b []byte) (machine string, static bool, err error) {
	f, err := elf.NewFile(bytes.NewReader(b))
	if err != nil {
		return "", false, errors.New("not an ELF program")
	}
	defer f.Close()
	if f.Class != elf.ELFCLASS64 || f.Data != elf.ELFDATA2LSB || (f.Type != elf.ET_EXEC && f.Type != elf.ET_DYN) {
		return "", false, errors.New("not a 64-bit little-endian executable")
	}
	m, ok := machines[f.Machine]
	if !ok {
		return "", false, errors.New("not for amd64 or arm64")
	}
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			return m, false, nil
		}
	}
	return m, true, nil
}
