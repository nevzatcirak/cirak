package kubernetes

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// fakeTar plays the pod's side of a seed: `ls -A` of the target answers what is there, `tar` reads the stream and keeps its entries.
type fakeTar struct {
	there   string            // what ls -A prints
	entries map[string]string // name -> "d", "f:<content>", "l:<target>"
	argv    [][]string
	status  string
}

func (ft *fakeTar) exec(_ string, argv []string) (string, string, string) {
	ft.argv = append(ft.argv, argv)
	if argv[0] == "mkdir" && ft.there != "" {
		return "", "", `{"status":"Failure","reason":"NonZeroExitCode","details":{"causes":[{"reason":"ExitCode","message":"1"}]}}`
	}
	return ft.there, "", okStatus
}

func (ft *fakeTar) stream(_ string, argv []string, stdin io.Reader, _, _ io.Writer) string {
	ft.argv = append(ft.argv, argv)
	ft.entries = map[string]string{}
	tr := tar.NewReader(stdin)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return `{"status":"Failure","reason":"InternalError"}`
		}
		switch h.Typeflag {
		case tar.TypeDir:
			ft.entries[h.Name] = "d"
		case tar.TypeReg:
			b, _ := io.ReadAll(tr)
			ft.entries[h.Name] = "f" + strconv.FormatInt(h.Mode, 8) + ":" + string(b)
		case tar.TypeSymlink:
			ft.entries[h.Name] = "l:" + h.Linkname
		default:
			ft.entries[h.Name] = "?"
		}
	}
	_, _ = io.Copy(io.Discard, stdin)
	if ft.status != "" {
		return ft.status
	}
	return okStatus
}

func seedTree(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(d, ".git", "refs"), 0o755))
	must(os.WriteFile(filepath.Join(d, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644))
	must(os.WriteFile(filepath.Join(d, "run.sh"), []byte("#!/bin/sh\n"), 0o755))
	must(os.Symlink("run.sh", filepath.Join(d, "link")))
	return d
}

// K8S-6 (task #2640, D197 DQ-2633-1): the project goes into the claim as a tar stream over pods/exec from the Bridge's own copy, into an empty /work (or a new /work/<agent>);
// no credential and no network. Only directories, regular files and links go; the mode's execute bit is kept, the owner is never the stream's.
func TestTheSeedIsATarStreamIntoAnEmptyWorkOverExec(t *testing.T) {
	r, _ := claudeRig(t, nil)
	ft := &fakeTar{}
	r.f.exec, r.f.stream = ft.exec, ft.stream
	ctx := context.Background()
	if err := r.p.SeedTree(ctx, wsClaude, seedTree(t), "", 1<<20); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{".git/": "d", ".git/refs/": "d", ".git/HEAD": "f644:ref: refs/heads/main\n", "run.sh": "f755:#!/bin/sh\n", "link": "l:run.sh"}
	if len(ft.entries) != len(want) {
		t.Errorf("entries %v", ft.entries)
	}
	for k, v := range want {
		if ft.entries[k] != v {
			t.Errorf("%s: %q, want %q (all %v)", k, ft.entries[k], v, ft.entries)
		}
	}
	got := []string{}
	for _, a := range ft.argv {
		got = append(got, strings.Join(a, " "))
	}
	if strings.Join(got, "|") != "ls -A /work|tar -x -o -m -f - -C /work" {
		t.Errorf("argv %q", got)
	}
	// an agent's copy goes into a new directory of its own
	ft.argv = nil
	if err := r.p.SeedTree(ctx, wsClaude, seedTree(t), "api", 1<<20); err != nil {
		t.Fatal(err)
	}
	if len(ft.argv) != 2 || strings.Join(ft.argv[0], " ") != "mkdir /work/api" || strings.Join(ft.argv[1], " ") != "tar -x -o -m -f - -C /work/api" {
		t.Errorf("agent argv %q", ft.argv)
	}
}

func TestTheSeedIsRefusedBeforeItWritesAnything(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		prep func(t *testing.T, ft *fakeTar, dir string) (string, int64)
		want string
	}{
		"work is not empty":            {func(t *testing.T, ft *fakeTar, dir string) (string, int64) { ft.there = "x\n"; return "", 1 << 20 }, "seed_workdir_not_empty"},
		"the agent's directory exists": {func(t *testing.T, ft *fakeTar, dir string) (string, int64) { ft.there = "x"; return "api", 1 << 20 }, "seed_workdir_not_empty"},
		"too large":                    {func(t *testing.T, ft *fakeTar, dir string) (string, int64) { return "", 5 }, "seed_too_large"},
		"a bad agent":                  {func(t *testing.T, ft *fakeTar, dir string) (string, int64) { return "../x", 1 << 20 }, "seed_invalid_request"},
		"a fifo": {func(t *testing.T, ft *fakeTar, dir string) (string, int64) {
			if err := mkfifo(filepath.Join(dir, "p")); err != nil {
				t.Skip(err)
			}
			return "", 1 << 20
		}, "seed_source_unsafe"},
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := claudeRig(t, nil)
			ft := &fakeTar{}
			r.f.exec, r.f.stream = ft.exec, ft.stream
			dir := seedTree(t)
			sub, max := tc.prep(t, ft, dir)
			err := r.p.SeedTree(ctx, wsClaude, dir, sub, max)
			var se *SeedError
			if !errors.As(err, &se) || se.Reason != tc.want {
				t.Fatalf("%v, want %s", err, tc.want)
			}
			for _, a := range ft.argv {
				if a[0] == "tar" {
					t.Errorf("tar ran: %q", ft.argv)
				}
			}
		})
	}
	// tar's failure in the pod, and a pod that does not run
	r, _ := claudeRig(t, nil)
	ft := &fakeTar{status: `{"status":"Failure","reason":"NonZeroExitCode","details":{"causes":[{"reason":"ExitCode","message":"2"}]}}`}
	r.f.exec, r.f.stream = ft.exec, ft.stream
	var se *SeedError
	if err := r.p.SeedTree(ctx, wsClaude, seedTree(t), "", 1<<20); !errors.As(err, &se) || se.Reason != "seed_failed" {
		t.Errorf("tar failed: %v", err)
	}
	if err := r.p.Stop(ctx, wsClaude); err != nil {
		t.Fatal(err)
	}
	if err := r.p.SeedTree(ctx, wsClaude, seedTree(t), "", 1<<20); reason(err) != workspace.ReasonUnavailable {
		t.Errorf("stopped: %v", err)
	}
}
