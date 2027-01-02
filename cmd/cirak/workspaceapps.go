package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/release"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// W7 (task #1693): `cirak workspace apps build` makes the apps volume's directory of ADR-038 A1 VP1 and prints its pin; `cirak workspace apps pin DIR` prints the pin of a directory that
// exists. The directory holds `bin/cirak-ws-run` and `bin/cirak-ws-agent` from a release of this repository (verified like `cirak upgrade`, or against a checksums.txt the operator
// already verified) and `bin/claude`, the operator's own Claude Code binary: Cirak does not publish it (its terms, https://code.claude.com/docs/en/legal-and-compliance, reserve
// the rights), so it is only ever copied from a path the operator names. No daemon, no configuration file and no key is read.

const appsUsage = "usage: cirak workspace apps build --out DIR (--claude FILE [--claude-sha256 HEX] | --without-claude) [--opencode FILE [--opencode-sha256 HEX]] [--arch amd64|arm64] (--from-release TAG | --archive FILE --checksums FILE)\n" +
	"       cirak workspace apps pin DIR\n"

// maxChecksumsBytes bounds checksums.txt read from a file.
const maxChecksumsBytes = 1 << 20

type appsDeps struct {
	ctx            context.Context
	goarch         string
	stdout, stderr io.Writer
	stdin          io.Reader // the person's typed confirmation of `cirak workspace delete`; nil reads nothing (the command then does not confirm)
	// fetch is the https client of the fixed release base and verify checks the Sigstore bundle over checksums.txt, as for `cirak console install-extension --from-release`.
	fetch  func(ctx context.Context, base, tag, name string) ([]byte, error)
	verify func(bundle, checksums []byte) (*release.Verified, error)
	// env and adminConfig resolve the admin socket of `cirak workspace cache clear` (WS-CLEAN-2), as release-guard does; nil consults nothing.
	env         func(string) string
	adminConfig func() (string, string, error)
}

func productionAppsDeps(ctx context.Context, stdout, stderr io.Writer) appsDeps {
	return appsDeps{ctx: ctx, goarch: runtime.GOARCH, stdout: stdout, stderr: stderr, stdin: os.Stdin, fetch: httpsFetch,
		verify: func(bundle, checksums []byte) (*release.Verified, error) {
			return release.Verify(bundle, checksums, release.VerifyOptions{})
		}}
}

// runWorkspace is `cirak workspace`: `apps build|pin` and `cache clear` (WS-CLEAN-2).
func runWorkspace(args []string, d appsDeps) int {
	if len(args) >= 1 && args[0] == "cache" {
		return runCacheClear(args[1:], d)
	}
	if len(args) >= 1 && args[0] == "delete" { // WS-DELETE-2 (ADR-038 A14 slice 3)
		return runWorkspaceDelete(args[1:], d)
	}
	if len(args) < 2 || args[0] != "apps" {
		fmt.Fprint(d.stderr, appsUsage)
		return 2
	}
	switch args[1] {
	case "build":
		return runAppsBuild(args[2:], d)
	case "pin":
		return runAppsPin(args[2:], d)
	}
	fmt.Fprint(d.stderr, appsUsage)
	return 2
}

func runAppsPin(args []string, d appsDeps) int {
	if len(args) != 1 || !filepath.IsAbs(args[0]) || filepath.Clean(args[0]) != args[0] {
		fmt.Fprint(d.stderr, appsUsage)
		return 2
	}
	pin, err := docker.VolumeDigest(os.DirFS(args[0]))
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak workspace apps: refused: %v\n", err)
		return 1
	}
	fmt.Fprintln(d.stdout, pin)
	return 0
}

func runAppsBuild(args []string, d appsDeps) int {
	fs := flag.NewFlagSet("workspace apps build", flag.ContinueOnError)
	fs.SetOutput(d.stderr)
	fs.Usage = func() { fmt.Fprint(d.stderr, appsUsage) }
	out := fs.String("out", "", "the directory to make (absolute, it must not exist)")
	claudePath := fs.String("claude", "", "the Claude Code binary you are licensed to use, copied into the volume (a regular file, not a link)")
	openCodePath := fs.String("opencode", "", "the OpenCode program you run (your own copy), copied into the volume as bin/opencode (a regular ELF file, not a link; OC-C1, ADR-038 A19 part 2)")
	openCodeSum := fs.String("opencode-sha256", "", "the sha256 of that program, when you know it: the command refuses a file with another sum")
	withoutClaude := fs.Bool("without-claude", false, "make the parts only (the wrapper and the agent), with no Claude Code in them: for a template with no claude_cli; Cirak never brings Claude Code along")
	claudeSum := fs.String("claude-sha256", "", "the sha256 of that binary, when you know it: the command refuses a file with another sum")
	arch := fs.String("arch", d.goarch, "the architecture of the volume: amd64 or arm64 (default: this machine's)")
	fromRelease := fs.String("from-release", "", "take the parts of this release tag (v...), downloaded and verified like `cirak upgrade`")
	archive := fs.String("archive", "", "a cirak-ws-parts_linux_<arch>.tar.gz you downloaded, with --checksums")
	checksums := fs.String("checksums", "", "the checksums.txt of that release (verify its signature yourself: this mode does not)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(d.stderr, appsUsage)
		return 2
	}
	fromSet := false
	fs.Visit(func(f *flag.Flag) { fromSet = fromSet || f.Name == "from-release" })
	asset := docker.WsPartsAssetName(*arch)
	offline := *archive != "" || *checksums != ""
	switch {
	case *withoutClaude && (*claudePath != "" || *claudeSum != ""): // the parts have no Claude to name: asking for both is a mistake, not a choice
		fmt.Fprint(d.stderr, appsUsage)
		return 2
	case *out == "" || (*claudePath == "" && !*withoutClaude) || asset == "":
		fmt.Fprint(d.stderr, appsUsage)
		return 2
	case fromSet == offline, offline && (*archive == "" || *checksums == ""):
		fmt.Fprint(d.stderr, appsUsage)
		return 2
	case *claudeSum != "" && !isHex64(*claudeSum):
		fmt.Fprintln(d.stderr, "cirak workspace apps: --claude-sha256 is 64 lower-case hex digits")
		return 2
	case *openCodeSum != "" && (*openCodePath == "" || !isHex64(*openCodeSum)):
		fmt.Fprintln(d.stderr, "cirak workspace apps: --opencode-sha256 is 64 lower-case hex digits and goes with --opencode")
		return 2
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintf(d.stderr, "cirak workspace apps: "+format+"\n", a...)
		return 1
	}
	// the output path before anything is downloaded: a clean absolute path that does not exist yet (nothing is ever overwritten)
	if !filepath.IsAbs(*out) || filepath.Clean(*out) != *out {
		fmt.Fprintln(d.stderr, "cirak workspace apps: --out must be a clean absolute path")
		return 2
	}
	if _, err := os.Lstat(*out); err == nil {
		return fail("%s exists; choose a new directory (nothing is overwritten)", *out)
	}
	// the Claude binary first: a wrong path costs nothing, and nothing is downloaded for it
	var claude []byte
	if !*withoutClaude {
		var err error
		if claude, err = readRegular(*claudePath, 1<<30); err != nil {
			return fail("--claude %s: %v", *claudePath, err)
		}
		if got := sha256Hex(claude); *claudeSum != "" && got != *claudeSum {
			return fail("--claude %s has sha256 %s, not the %s you named", *claudePath, got, *claudeSum)
		}
	}
	var openCode []byte // the operator's own OpenCode program (OC-C1): read first, like the Claude binary, before anything is downloaded
	if *openCodePath != "" {
		var err error
		if openCode, err = readRegular(*openCodePath, 1<<30); err != nil {
			return fail("--opencode %s: %v", *openCodePath, err)
		}
		if got := sha256Hex(openCode); *openCodeSum != "" && got != *openCodeSum {
			return fail("--opencode %s has sha256 %s, not the %s you named", *openCodePath, got, *openCodeSum)
		}
	}
	var parts []byte
	if fromSet {
		var code int
		if parts, code = appsFromRelease(*fromRelease, asset, d); code != 0 {
			return code
		}
	} else {
		sums, err := readRegular(*checksums, maxChecksumsBytes)
		if err != nil {
			return fail("--checksums %s: %v", *checksums, err)
		}
		if parts, err = readRegular(*archive, 256<<20); err != nil {
			return fail("--archive %s: %v", *archive, err)
		}
		if filepath.Base(*archive) != asset {
			return fail("--archive is named %s, this volume needs %s", filepath.Base(*archive), asset)
		}
		want := checksumsEntry(sums, asset)
		if want == "" {
			return fail("%s does not list %s", *checksums, asset)
		}
		if got := sha256Hex(parts); got != want {
			return fail("checksum mismatch for %s (checksums.txt says %s, the file is %s)", asset, want, got)
		}
		fmt.Fprintf(d.stdout, "checksum matched: %s has the sha256 %s that %s lists. This is NOT a verification: the signature of that checksums.txt was NOT checked here (cosign verify-blob, see the release notes).\n", asset, want, filepath.Base(*checksums))
	}
	if *withoutClaude {
		res, err := docker.BuildAppsDirWithOpenCode(parts, nil, false, openCode, *out, *arch)
		if err != nil {
			return fail("%v", err)
		}
		fmt.Fprintf(d.stdout, "made %s for %s: bin/cirak-ws-run, bin/cirak-ws-agent from %s, without Claude Code (Cirak does not bring it: a template that asks for claude_cli needs a build with --claude)\n", *out, res.Machine, asset)
		if res.OpenCodeSHA256 != "" {
			fmt.Fprintf(d.stdout, "bin/opencode (sha256 %s, your own copy: a template that asks for apps.opencode runs it)\n", res.OpenCodeSHA256)
		}
		fmt.Fprintf(d.stdout, "apps.volume pin:\n%s\n", res.Digest)
		return 0
	}
	res, err := docker.BuildAppsDirWithOpenCode(parts, claude, true, openCode, *out, *arch)
	if err != nil {
		return fail("%v", err)
	}
	fmt.Fprintf(d.stdout, "made %s for %s: bin/cirak-ws-run, bin/cirak-ws-agent from %s, bin/claude (sha256 %s, your own copy: Cirak does not publish Claude Code)\n", *out, res.Machine, asset, res.ClaudeSHA256)
	if res.OpenCodeSHA256 != "" {
		fmt.Fprintf(d.stdout, "bin/opencode (sha256 %s, your own copy: a template that asks for apps.opencode runs it)\n", res.OpenCodeSHA256)
	}
	fmt.Fprintf(d.stdout, "apps.volume pin:\n%s\n", res.Digest)
	return 0
}

// appsFromRelease is the verified download: checksums.txt and its Sigstore bundle, the signature naming this very tag, then the asset, whose sha256 must be its entry. It is the
// order of `cirak console install-extension --from-release`; there is no mode that skips the signature.
func appsFromRelease(tag, asset string, d appsDeps) ([]byte, int) {
	fail := func(format string, a ...any) ([]byte, int) {
		fmt.Fprintf(d.stderr, "cirak workspace apps: "+format+"\n", a...)
		return nil, 1
	}
	if err := validateTarget(tag); err != nil {
		fmt.Fprintf(d.stderr, "cirak workspace apps: --from-release wants an explicit release tag such as v0.2.0 (%v)\n", err)
		return nil, 2
	}
	if d.fetch == nil {
		return fail("--from-release has no release client in this process")
	}
	get := func(name string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(d.ctx, 120*time.Second)
		defer cancel()
		return d.fetch(ctx, release.DefaultBase, tag, name)
	}
	sums, err := get(release.ChecksumsName)
	if err != nil {
		return fail("cannot get %s of %s: %v", release.ChecksumsName, tag, err)
	}
	bundle, err := get(release.BundleName)
	if err != nil {
		return fail("the release %s has no signature bundle (%s); refusing unsigned parts: %v", tag, release.BundleName, err)
	}
	verify := d.verify
	if verify == nil {
		verify = func(b, c []byte) (*release.Verified, error) { return release.Verify(b, c, release.VerifyOptions{}) }
	}
	v, err := verify(bundle, sums)
	if err != nil {
		return fail("signature verification failed: %v", err)
	}
	switch signed := v.Tag(); {
	case signed == "":
		return fail("the signature names no release tag, so it is not a release of this repository")
	case signed != tag:
		return fail("the signature names %s, not the requested %s", signed, tag)
	}
	want := checksumsEntry(sums, asset)
	if want == "" {
		return fail("%s of %s does not list %s (a release before the one that ships the parts?)", release.ChecksumsName, tag, asset)
	}
	data, err := get(asset)
	if err != nil {
		return fail("cannot get %s of %s: %v", asset, tag, err)
	}
	if got := sha256Hex(data); got != want {
		return fail("checksum mismatch for %s (checksums.txt says %s, the file is %s)", asset, want, got)
	}
	fmt.Fprintf(d.stdout, "verified: the Sigstore signature of %s names release.yml at %s; %s has sha256 %s, equal to its entry\n", release.ChecksumsName, tag, asset, want)
	return data, 0
}

// readRegular reads a regular file (never a link) of at most max bytes.
func readRegular(path string, max int64) ([]byte, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("a clean absolute path is needed")
	}
	li, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !li.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file (a link is refused)")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !os.SameFile(li, st) || st.Size() <= 0 || st.Size() > max {
		return nil, fmt.Errorf("not a non-empty file of at most %d bytes", max)
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || int64(len(b)) != st.Size() {
		return nil, fmt.Errorf("the file changed while it was read")
	}
	return b, nil
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	return strings.Trim(s, "0123456789abcdef") == ""
}
