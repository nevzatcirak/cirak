package main

import (
	"errors"
	"io"

	"github.com/nevzatcirak/cirak/internal/archives"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// ARCHIVE-DOWNLOAD (task #2723, D213): the dashboard's reader of the archived agents. The dashboard is the Bridge's own read-only server behind the console gate's one socket (console.socket), so no
// socket of its own is needed: the source is in the process, reads the record of the archives under workspace.artifact_dir, and has no method that writes.

// archivesSourceFromEnv is nil without workspace.artifact_dir (no archive is ever made then).
func archivesSourceFromEnv(env func(string) string, maxBytes int64) dashboard.ArchivesSource {
	dir := env("CIRAK_WORKSPACE_ARTIFACT_DIR")
	if dir == "" || maxBytes <= 0 {
		return nil
	}
	return archivesReader{dir: dir, max: maxBytes}
}

type archivesReader struct {
	dir string
	max int64
}

func archivedRowOf(a archives.Archive) dashboard.ArchivedRow {
	return dashboard.ArchivedRow{Kind: a.Kind, WorkspaceID: a.Workspace, ID: a.ID, Project: a.Project, Workspace: a.Name, Agent: a.Agent, At: a.At, Bytes: a.Bytes, Files: a.Files, LastJob: a.LastJob, Branch: a.Branch, OnGitHub: a.Published != ""}
}

func (r archivesReader) Archived() ([]dashboard.ArchivedRow, int, error) {
	all, bad, err := archives.ListArchives(r.dir)
	if err != nil {
		return nil, 0, err
	}
	rows := make([]dashboard.ArchivedRow, 0, len(all))
	for _, a := range all {
		rows = append(rows, archivedRowOf(a))
	}
	return rows, bad, nil
}

func (r archivesReader) ArchivedPolicy() (int, error) { return archives.ReadPolicy(r.dir) }

func (r archivesReader) ArchivedAlso() (int, error) {
	_, also, err := archives.ReadPolicyFull(r.dir)
	return also, err
}

func (r archivesReader) ArchivedOne(id string) (dashboard.ArchivedRow, bool) {
	a, ok := archives.FindArchive(r.dir, id)
	if !ok {
		return dashboard.ArchivedRow{}, false
	}
	return archivedRowOf(a), true
}

func (r archivesReader) ArchivedDownload(id string) (dashboard.ArchivedSend, error) {
	a, ok := archives.FindArchive(r.dir, id)
	if !ok {
		return nil, dashboard.ErrArchivedUnverified
	}
	d, err := archives.PrepareDownload(r.dir, a, r.max)
	switch {
	case errors.Is(err, archives.ErrDownloadBusy):
		return nil, dashboard.ErrArchivedBusy
	case errors.Is(err, archives.ErrDownloadTooBig):
		return nil, dashboard.ErrArchivedTooBig
	case err != nil:
		return nil, dashboard.ErrArchivedUnverified
	}
	return sendOf{d}, nil
}

type sendOf struct{ d *archives.Download }

func (s sendOf) Name() string { return s.d.Name }
func (s sendOf) Size() int64  { return s.d.Size }
func (s sendOf) Close()       { s.d.Close() }
func (s sendOf) Send(w io.Writer) error {
	err := s.d.Send(w)
	if errors.Is(err, archives.ErrDownloadBroken) {
		return dashboard.ErrArchivedBroken
	}
	return err
}
