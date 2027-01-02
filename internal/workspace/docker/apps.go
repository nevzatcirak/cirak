package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 A1 slice VP1 (section 4): Cirak's parts come from a read-only volume, not from the image. The volume is a directory the operator builds like an image (ADR-038 10.3):
// `bin/cirak-ws-run` (the wrapper of U4 (a), a static binary) and, per app the template enables, `bin/claude`, `bin/cirak-ws-agent` and `bin/code-server`. Its digest is pinned in
// the template (`apps.volume`); the provider checks the tree against the pin at create, at start and when a Claude spawner is made, mounts it READ-ONLY at /opt/cirak in every
// workspace (so any devcontainer image works), runs the wrapper and the Claude CLI from it (W4's image-supplied paths are superseded), and refuses at start an app that cannot run
// from it in the workspace's image, with a closed reason: nothing is ever installed into the image. Provider-side and against fakes; no live daemon (W7).

const (
	// AppsMount is the fixed path the volume is mounted at, read-only, in every workspace that has apps.
	AppsMount = "/opt/cirak"
	// WrapperPath, ClaudePath, AgentPath and CodeServerPath are the entrypoints the volume must hold (each executable, a regular file) for the apps a template enables.
	WrapperPath    = AppsMount + "/bin/cirak-ws-run"
	ClaudePath     = AppsMount + "/bin/claude"
	AgentPath      = AppsMount + "/bin/cirak-ws-agent"
	CodeServerPath = AppsMount + "/bin/code-server"
	// OpenCodePath is the operator's own OpenCode program in the volume (OC-C1): the container's OpenCode server is this file, never whatever the image has on its PATH.
	OpenCodePath = AppsMount + "/bin/opencode"

	maxVolumeEntries = 20000
	maxVolumeFile    = 1 << 30 // one file, 1 GiB
	maxVolumeBytes   = 4 << 30 // the whole tree, 4 GiB
	probeOutputMax   = 4096    // what an app's version probe may print
)

var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func refuseApps() error {
	return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAppsVolume}
}
func refuseAppRun() error {
	return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAppCannotRun}
}

// hasApps reports whether the template asks for any of Cirak's parts.
func hasApps(a workspace.Apps) bool { return a.CodeServer || a.Agent || a.ClaudeCLI || a.OpenCode }

// VolumeDigest is the volume's pin: sha256 over the sorted listing of the tree, one line per directory (`d <path> <perm>`) and per regular file (`f <path> <perm> <size>
// <sha256 of the content>`), the permission bits in four octal digits. It REFUSES a tree that is not clean: anything that is not a directory or a regular file (a link, a
// device, a pipe, a socket), a set-uid, set-gid or sticky bit, a group- or world-writable entry, more than maxVolumeEntries entries, a file over maxVolumeFile or a tree over
// maxVolumeBytes. A path is never taken from the tree's content: a tree is read, never followed.
func VolumeDigest(fsys fs.FS) (string, error) {
	h := sha256.New()
	entries, total := 0, int64(0)
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		if entries++; entries > maxVolumeEntries {
			return errors.New("too many entries")
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		m := info.Mode()
		if m&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 || m.Perm()&0o022 != 0 {
			return errors.New("unsafe mode")
		}
		switch {
		case m.IsDir():
			_, _ = fmt.Fprintf(h, "d %s %04o\n", p, m.Perm())
		case m.IsRegular():
			if info.Size() > maxVolumeFile {
				return errors.New("file too large")
			}
			fh, err := fsys.Open(p)
			if err != nil {
				return err
			}
			c := sha256.New()
			n, cerr := io.Copy(c, io.LimitReader(fh, maxVolumeFile+1))
			_ = fh.Close()
			if cerr != nil || n != info.Size() {
				return errors.New("file unreadable or changed")
			}
			if total += n; total > maxVolumeBytes {
				return errors.New("tree too large")
			}
			_, _ = fmt.Fprintf(h, "f %s %04o %d %s\n", p, m.Perm(), n, hex.EncodeToString(c.Sum(nil)))
		default:
			return errors.New("not a directory or a regular file")
		}
		return nil
	})
	if err != nil {
		return "", errors.New("docker: the volume is not a clean tree")
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// appEntrypoints are the files the volume must hold for the apps the template enables: the wrapper whenever there is any app, then each app's own.
func appEntrypoints(a workspace.Apps) []string {
	if !hasApps(a) {
		return nil
	}
	out := []string{"bin/cirak-ws-run"}
	if a.ClaudeCLI {
		out = append(out, "bin/claude")
	}
	if a.OpenCode {
		out = append(out, "bin/opencode")
	}
	if a.Agent {
		out = append(out, "bin/cirak-ws-agent")
	}
	if a.CodeServer {
		out = append(out, "bin/code-server")
	}
	return out
}

// CheckVolume is the check made at create, at start and before a Claude spawner: the pin is well formed, the tree is clean and hashes to the pin, and every entrypoint of the
// enabled apps is a regular executable file.
func CheckVolume(fsys fs.FS, apps workspace.Apps, pin string) error {
	if !digestPattern.MatchString(pin) {
		return errors.New("docker: the volume pin is not a sha256 digest")
	}
	got, err := VolumeDigest(fsys)
	if err != nil {
		return err
	}
	if got != pin {
		return errors.New("docker: the volume is not the pinned one")
	}
	for _, e := range appEntrypoints(apps) {
		i, err := fs.Stat(fsys, e)
		if err != nil || !i.Mode().IsRegular() || i.Mode().Perm()&0o111 == 0 {
			return errors.New("docker: an entrypoint of the volume is missing or not executable")
		}
	}
	return nil
}

// checkAppsDir is the start-time check of the configured volume directory (VP1): clean and absolute, outside the workspaces' state directory (and not containing it), a real
// directory (never a link), the Bridge's own (the operator's), not writable by group or others, and every ancestor root's or the Bridge's, not a link and not writable by group or
// others, so nobody else can swap it. Empty means no volume.
func checkAppsDir(fsx FS, dir, stateDir string, uid uint32) error {
	if dir == "" {
		return nil
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/" || dir == stateDir || strings.HasPrefix(dir, stateDir+"/") || strings.HasPrefix(stateDir, dir+"/") {
		return refuseApps()
	}
	i, err := fsx.Lstat(dir)
	if err != nil || i.Mode&os.ModeSymlink != 0 || !i.Mode.IsDir() || i.UID != uid || i.Mode.Perm()&0o022 != 0 || i.Mode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return refuseApps()
	}
	for d := filepath.Dir(dir); ; d = filepath.Dir(d) {
		p, err := fsx.Lstat(d)
		if err != nil || p.Mode&os.ModeSymlink != 0 || !p.Mode.IsDir() || p.Mode.Perm()&0o022 != 0 || (p.UID != 0 && p.UID != uid) {
			return refuseApps()
		}
		if d == "/" {
			break
		}
	}
	return nil
}

// checkApps is the volume check for a template: nothing for a template without apps; otherwise the template must carry the pin, the provider must have the directory, and the
// tree must be the pinned one.
func (p *Provider) checkApps(tpl workspace.Template) error {
	if !hasApps(tpl.Apps) {
		return nil
	}
	if p.cfg.AppsDir == "" || tpl.Apps.Volume == "" {
		return refuseApps()
	}
	var fsys fs.FS
	if p.cfg.AppsFS != nil {
		fsys = p.cfg.AppsFS(p.cfg.AppsDir)
	} else {
		fsys = os.DirFS(p.cfg.AppsDir)
	}
	if CheckVolume(fsys, tpl.Apps, tpl.Apps.Volume) != nil {
		return refuseApps()
	}
	return nil
}

// appProbes are the commands of the start-time check, the wrapper first: each must exit 0 inside the workspace's container from the read-only volume.
func appProbes(a workspace.Apps) [][]string {
	if !hasApps(a) {
		return nil
	}
	out := [][]string{{WrapperPath, "version"}}
	if a.ClaudeCLI {
		out = append(out, []string{ClaudePath, "--version"})
	}
	if a.OpenCode { // OC-C1: a program that cannot run from the volume in this image refuses the start, as Claude Code does (app_cannot_run)
		out = append(out, []string{OpenCodePath, "--version"})
	}
	if a.Agent {
		out = append(out, []string{AgentPath, "--version"})
	}
	if a.CodeServer {
		out = append(out, []string{CodeServerPath, "--version"})
	}
	return out
}

// probeApps runs, in the started container, the version probe of the wrapper and of every enabled app. An app that exits non-zero, prints too much or ends abnormally cannot run
// from the volume in this image: ReasonAppCannotRun, never the program's output or path. A daemon that cannot run the probe at all is unavailable (not the app's fault).
func (p *Provider) probeApps(ctx context.Context, id workspace.ID, a workspace.Apps) error {
	for _, cmd := range appProbes(a) {
		pctx, cancel := context.WithTimeout(ctx, callTimeout)
		err := p.probeOne(pctx, id, cmd)
		cancel()
		if err != nil {
			return err
		}
	}
	return nil
}

func (p *Provider) probeOne(ctx context.Context, id workspace.ID, cmd []string) error {
	eid, err := p.eng.CreateExec(ctx, ContainerName(id), ExecBody{AttachStdout: true, AttachStderr: true, Env: []string{}, WorkingDir: containerWork, Cmd: cmd})
	if err != nil {
		return fail(err)
	}
	p.ownAdd(eid)
	defer p.ownDrop(eid)
	conn, br, err := p.eng.StartExec(ctx, eid)
	if err != nil {
		return fail(err)
	}
	_ = conn.SetDeadline(time.Now().Add(callTimeout))
	n := 0
	derr := demux(br, func(stream byte, b []byte) error {
		if n += len(b); n > probeOutputMax {
			return errors.New("docker: the probe printed too much")
		}
		return nil
	})
	_ = conn.Close()
	if derr != nil {
		return refuseAppRun()
	}
	i, err := p.eng.InspectExec(ctx, eid)
	if err != nil {
		return fail(err)
	}
	if i.Running || i.ExitCode != 0 {
		return refuseAppRun()
	}
	return nil
}

// startApps is what Start does once the container runs: the probes, and when one fails the workspace is stopped again (nothing stays running that cannot run its apps).
func (p *Provider) startApps(ctx context.Context, id workspace.ID, tpl workspace.Template) error {
	err := p.probeApps(ctx, id, tpl.Apps)
	if err == nil {
		return nil
	}
	if gone, _ := p.containerEnd(ctx, id); gone != nil { // IDLE-MAIN: the probe met a container that ended meanwhile: say that, not that an app cannot run
		err = gone
	}
	_ = p.Stop(ctx, id) // best effort: the refusal is what the caller needs; a stop that fails leaves the record as Status reads it from the daemon
	return err
}

// stillRunning reads the container's state from the daemon and refuses a container that is not running (IDLE-MAIN): ReasonWrapperOld when it ended with the wrapper's own refusal
// of a command line it does not know (125: the volume's wrapper has no `idle`), ReasonContainerExited for any other end. The daemon's own words and the exit code never leave. A
// daemon that cannot be asked is unavailable. The caller stops the workspace again.
func (p *Provider) stillRunning(ctx context.Context, id workspace.ID) error {
	gone, err := p.containerEnd(ctx, id)
	if err != nil {
		return fail(err)
	}
	return gone
}

// containerEnd is the reason a container that is not running gives, or nil when it runs; the second answer is the daemon's, when it could not be asked.
func (p *Provider) containerEnd(ctx context.Context, id workspace.ID) (gone error, asked error) {
	ictx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	info, err := p.eng.InspectContainer(ictx, ContainerName(id))
	if err != nil {
		return nil, err
	}
	switch {
	case info.State.Status == "running":
		return nil, nil
	case info.State.Status == "exited" && info.State.ExitCode == wsrunRefusal:
		return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonWrapperOld}, nil
	}
	return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonContainerExited}, nil
}

// wsrunRefusal is the wrapper's exit code for a command line it refuses (internal/workspace/wsrun: 125).
const wsrunRefusal = 125
