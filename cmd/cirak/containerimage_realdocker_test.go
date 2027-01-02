//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TRIAL-FIX-5 (#3113): the image's folders. `COPY --chmod` changes what is copied and never the folder it is copied to: on Docker 28 the image and every volume made from it had 0755 for
// /run/cirak-console, /etc/cirak-token and /run/cirak-filter, and the Bridge refused to start ("dashboard socket directory must have mode 0700"). The Containerfile now MAKES its folders (`install -d
// -m -o -g`); this test builds the REAL last stage of the file and reads the modes and owners from the image, and from a named volume made from it on first use, which is how the compose files use it.
// Like every REAL-DOCKER test it runs only on a GitHub-hosted runner.
func TestRealDockerTheImageMakesItsFoldersWithTheModesTheBridgeNeeds(t *testing.T) {
	realDockerSocket(t)
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "cirak-container", "Containerfile"))
	if err != nil {
		t.Fatal(err)
	}
	cf := string(raw)
	i := strings.Index(cf, "\nFROM ${RUNTIME_IMAGE}")
	if i < 0 {
		t.Fatal("the Containerfile has no last stage")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "dl"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dl", "cirak"), []byte("not the program: the folders are what this test is about\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// the real file from its last stage on; the fetch stage is a file (what the trial does too: the release download is not what is tested)
	df := "ARG RUNTIME_IMAGE\nFROM scratch AS fetch\nCOPY dl /dl\n" + cf[i+1:]
	if err := os.WriteFile(filepath.Join(dir, "Containerfile"), []byte(df), 0o644); err != nil {
		t.Fatal(err)
	}
	const img = "cirak-rd-folders:t"
	t.Cleanup(func() { dockerQuiet("rmi", "-f", img) })
	dockerCLI(t, "", "pull", "-q", "alpine:3.20")
	dockerCLI(t, "", "build", "-q", "-f", filepath.Join(dir, "Containerfile"), "--build-arg", "RUNTIME_IMAGE=alpine:3.20", "--build-arg", "CIRAK_VERSION=v0.0.1", "-t", img, dir)
	want := map[string]string{
		"/var/lib/cirak":         "755 65532:65532",
		"/etc/cirak":             "755 65532:65532",
		"/var/lib/cirak-console": "755 65532:65532",
		"/run/cirak-console":     "700 65532:65532",
		"/etc/cirak-token":       "700 65532:65532",
		"/run/cirak-filter":      "750 65533:65533",
	}
	check := func(where string, out string) {
		t.Helper()
		seen := 0
		for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
			f := strings.Fields(l)
			if len(f) != 3 || want[f[2]] == "" {
				continue
			}
			seen++
			if got := f[0] + " " + f[1]; got != want[f[2]] {
				t.Errorf("%s: %s is %q, want %q", where, f[2], got, want[f[2]])
			}
		}
		if seen == 0 {
			t.Errorf("%s: stat said nothing of the folders:\n%s", where, out)
		}
	}
	paths := make([]string, 0, len(want))
	for p := range want {
		paths = append(paths, p)
	}
	// the image itself, as the numeric user runs it
	check("the image", dockerCLI(t, "", append([]string{"run", "--rm", "--entrypoint", "stat", img, "-c", "%a %u:%g %n"}, paths...)...))
	// and a named volume made from it on first use, one per folder, which is what the compose files mount
	for p, w := range want {
		vol := "cirak-rd-folder-" + strings.NewReplacer("/", "-").Replace(strings.TrimPrefix(p, "/"))
		dockerQuiet("volume", "rm", "-f", vol)
		t.Cleanup(func() { dockerQuiet("volume", "rm", "-f", vol) })
		dockerCLI(t, "", "volume", "create", vol)
		out := dockerCLI(t, "", "run", "--rm", "-v", vol+":"+p, "--entrypoint", "stat", img, "-c", "%a %u:%g %n", p)
		if f := strings.Fields(strings.TrimSpace(out)); len(f) != 3 || f[0]+" "+f[1] != w {
			t.Errorf("a volume made from the image on %s: %q, want %q", p, strings.TrimSpace(out), w)
		}
	}
}
