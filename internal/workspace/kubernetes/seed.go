package kubernetes

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// K8S-6 (task #2640, D197 DQ-2633-1 (a)): the project goes into the claim as a tar stream over pods/exec from the Bridge's own copy (the seeder's clone, made and checked on the
// Bridge's side as for a Docker workspace); the pod gets no credential and no network for it. The pod's own `tar` unpacks it as the workspace's user, so nothing in the stream
// can be more than that user already is; the owner in the stream is never used (-o) and times are the pod's (-m).

// SeedError is a closed refusal of the seed, with the seeder's words (internal/workspace/seed).
type SeedError struct{ Reason string }

func (e *SeedError) Error() string { return "workspace seed refused: " + e.Reason }

const (
	seedInvalid  = "seed_invalid_request"
	seedSource   = "seed_source_unsafe"
	seedTooLarge = "seed_too_large"
	seedFailed   = "seed_failed"
	seedNotEmpty = "seed_workdir_not_empty"
	seedEntries  = 2_000_000 // the seeder's bound on a source's entries
)

var seedAgent = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`) // seed.ValidAgent: a directory name under /work, never a path

// SeedTree copies dir into the running pod's /work (agent "") or into a new /work/<agent> (layout 2), refusing a /work that holds anything and an agent's directory that exists.
// The tree is read twice: once to check it (only directories, regular files and links; at most maxBytes of files) before anything is written, once to stream it.
func (p *Provider) SeedTree(ctx context.Context, id workspace.ID, dir, agent string, maxBytes int64) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || agent != "" && !seedAgent.MatchString(agent) || maxBytes <= 0 {
		return &SeedError{seedInvalid}
	}
	if err := checkTree(dir, maxBytes); err != nil {
		return err
	}
	if _, err := p.claim(ctx, id); err != nil {
		return err
	}
	o, found, err := p.pod(ctx, id, podName(id), ComponentWorkspace)
	if err != nil {
		return err
	}
	if !found || o.Metadata.DeletionTimestamp != nil || o.Status.Phase != "Running" {
		return &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonUnavailable}
	}
	ctx, cancel := context.WithTimeout(ctx, p.cfg.ExecTimeout)
	defer cancel()
	target := WorkDir
	if agent == "" {
		var out limitBuffer
		out.max = 64
		code, err := p.c.exec(ctx, podName(id), "workspace", []string{"ls", "-A", WorkDir}, nil, &out, io.Discard)
		if err != nil || code != 0 {
			return unavailable()
		}
		if out.over || out.b.Len() > 0 {
			return &SeedError{seedNotEmpty}
		}
	} else {
		target = WorkDir + "/" + agent
		code, err := p.c.exec(ctx, podName(id), "workspace", []string{"mkdir", target}, nil, io.Discard, io.Discard)
		if err != nil {
			return unavailable()
		}
		if code != 0 {
			return &SeedError{seedNotEmpty}
		}
	}
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(writeTree(pw, dir, maxBytes)) }()
	code, err := p.c.exec(ctx, podName(id), "workspace", []string{"tar", "-x", "-o", "-m", "-f", "-", "-C", target}, pr, io.Discard, io.Discard)
	_ = pr.Close()
	if err != nil || code != 0 {
		return &SeedError{seedFailed}
	}
	return nil
}

var errTree = errors.New("kubernetes: the tree changed or is not clean")

// checkTree is the first read: the kinds and the bounds, with no byte written anywhere.
func checkTree(dir string, maxBytes int64) error {
	var total int64
	n := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if n++; n > seedEntries {
			return &SeedError{seedTooLarge}
		}
		switch t := d.Type(); {
		case t.IsDir(), t&fs.ModeSymlink != 0:
		case t.IsRegular():
			i, err := d.Info()
			if err != nil {
				return err
			}
			if total += i.Size(); total > maxBytes {
				return &SeedError{seedTooLarge}
			}
		default:
			return &SeedError{seedSource}
		}
		return nil
	})
	var se *SeedError
	switch {
	case errors.As(err, &se):
		return se
	case err != nil:
		return &SeedError{seedSource}
	}
	return nil
}

// writeTree is the second read: the stream, bounded again (a tree that grew since the check ends the stream, and tar's exit then fails the seed).
func writeTree(w io.Writer, dir string, maxBytes int64) error {
	tw := tar.NewWriter(w)
	var total int64
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel := filepath.ToSlash(p[len(dir)+1:])
		i, err := os.Lstat(p)
		if err != nil {
			return err
		}
		mode := int64(0o644)
		if i.Mode().Perm()&0o100 != 0 {
			mode = 0o755
		}
		switch t := i.Mode().Type(); {
		case t.IsDir():
			return tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: rel + "/", Mode: 0o755, Format: tar.FormatPAX})
		case t&fs.ModeSymlink != 0:
			l, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return tw.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: rel, Linkname: l, Mode: 0o777, Format: tar.FormatPAX})
		case t.IsRegular():
			if total += i.Size(); total > maxBytes {
				return errTree
			}
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			defer f.Close()
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: rel, Size: i.Size(), Mode: mode, Format: tar.FormatPAX}); err != nil {
				return err
			}
			_, err = io.CopyN(tw, f, i.Size())
			return err
		}
		return errTree
	})
	if err != nil {
		return err
	}
	return tw.Close()
}
