package main

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ARCHIVE-PAGES (task #2722 item 4): the archived agents of a project, read from their exports in workspace.artifact_dir. An agent's archive (AGENT-ARCHIVE) is the export
// <artifact_dir>/<id>/<stamp>/ that holds "<agent>.refs": only the export of one agent writes refs (wsrun.ExportRefs, FIX-2270); a whole workspace's export has none. Every record of the
// project counts, a deleted workspace's too (its exports stay). Nothing is followed: a link is skipped, and the reading is bounded.

var (
	agentRefsFile = regexp.MustCompile(`^([a-z][a-z0-9-]{0,15})\.refs$`)
)

const (
	maxArchiveStamps = 256 // exports read of one workspace
	maxArchiveFiles  = 64  // files of one export
)

func archivedAgents(ctx context.Context, dir string, list func(context.Context) ([]workspace.Record, error), project string) ([]dashboard.ArchivedAgent, error) {
	recs, err := list(ctx)
	if err != nil {
		return nil, err
	}
	var out []dashboard.ArchivedAgent
	for _, r := range recs {
		if r.Binding.Project != project || !workspace.ValidID(string(r.ID)) {
			continue
		}
		ws := r.Binding.Workspace
		if ws == "" {
			ws = "main"
		}
		stamps, err := os.ReadDir(filepath.Join(dir, string(r.ID)))
		if err != nil {
			continue // no export of this workspace
		}
		for i, st := range stamps {
			if i >= maxArchiveStamps {
				break
			}
			if !st.IsDir() {
				continue
			}
			at, err := time.Parse("20060102T150405Z", st.Name()) // the stamp's exact shape: anything else is not an export
			if err != nil {
				continue
			}
			files, err := os.ReadDir(filepath.Join(dir, string(r.ID), st.Name()))
			if err != nil || len(files) > maxArchiveFiles {
				continue
			}
			agent, size := "", int64(0)
			for _, f := range files {
				if !f.Type().IsRegular() {
					continue // a link or a directory is not part of an export
				}
				if m := agentRefsFile.FindStringSubmatch(f.Name()); m != nil {
					agent = m[1]
				}
				if fi, err := f.Info(); err == nil {
					size += fi.Size()
				}
			}
			if agent != "" {
				out = append(out, dashboard.ArchivedAgent{Name: agent, Workspace: ws, At: at.UTC(), Bytes: size})
			}
		}
	}
	return out, nil
}

// ArchivedAgents implements dashboard.ArchivedSource; dashboard.ErrNoArchives on a Bridge without an artifact directory (there is no archive to list).
func (p *projectPages) ArchivedAgents(ctx context.Context, project string) ([]dashboard.ArchivedAgent, error) {
	if p.archived == nil {
		return nil, dashboard.ErrNoArchives
	}
	return p.archived(ctx, project)
}
