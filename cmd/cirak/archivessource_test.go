package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/archives"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// ARCHIVE-DOWNLOAD (#2723): the Bridge's reader of the archived agents, over a real export in a fake tree.

type oneItem struct{ names, data []string }

func (s oneItem) Export(_ context.Context, _ workspace.ID, emit func(wslife.Item) error) (wslife.NotKept, error) {
	for i, n := range s.names {
		if err := emit(wslife.Item{Name: n, Data: strings.NewReader(s.data[i])}); err != nil {
			return wslife.NotKept{}, err
		}
	}
	return wslife.NotKept{}, nil
}

func TestTheBridgeReadsTheArchivesOfTheArtifactDirAndSendsOneVerifiedTar(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ws := workspace.ID("ws_abcdefghijklmnopqrstuvwxyz")
	at := time.Date(2026, 12, 13, 10, 20, 30, 0, time.UTC)
	res, err := wslife.Export(context.Background(), dir, ws, oneItem{[]string{"a.bundle", "a.diff"}, []string{"BUNDLE", "DIFF"}}, 1<<20, at)
	if err != nil {
		t.Fatal(err)
	}
	a, err := archives.AppendArchive(dir, archives.Archive{Stamp: res.Stamp, Receipt: res.Manifest, Workspace: string(ws), Name: "main", Project: "portfolio", Agent: "hopper", At: at, Bytes: res.Bytes, Files: res.Files, Published: strings.Repeat("a", 40), Branch: "fix/x"})
	if err != nil {
		t.Fatal(err)
	}
	env := func(k string) string {
		if k == "CIRAK_WORKSPACE_ARTIFACT_DIR" {
			return dir
		}
		return ""
	}
	if archivesSourceFromEnv(func(string) string { return "" }, 1<<20) != nil {
		t.Fatal("a source without an artifact directory")
	}
	src := archivesSourceFromEnv(env, 1<<20)
	rows, bad, err := src.Archived()
	if err != nil || bad != 0 || len(rows) != 1 || rows[0].ID != a.ID || rows[0].Agent != "hopper" || !rows[0].OnGitHub || rows[0].Branch != "fix/x" {
		t.Fatalf("%+v %d %v", rows, bad, err)
	}
	if _, ok := src.ArchivedOne("ffffffffffff"); ok {
		t.Error("an unknown id was found")
	}
	s, err := src.ArchivedDownload(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.ArchivedDownload(a.ID); !errors.Is(err, dashboard.ErrArchivedBusy) {
		t.Errorf("a second download: %v", err)
	}
	var b bytes.Buffer
	if err := s.Send(&b); err != nil || int64(b.Len()) != s.Size() {
		t.Errorf("send %v %d/%d", err, b.Len(), s.Size())
	}
	s.Close()
	if _, err := archivesSourceFromEnv(env, 10).ArchivedDownload(a.ID); !errors.Is(err, dashboard.ErrArchivedTooBig) {
		t.Errorf("a bound under the size: %v", err)
	}
	if _, err := src.ArchivedDownload("ffffffffffff"); !errors.Is(err, dashboard.ErrArchivedUnverified) {
		t.Errorf("an unknown id: %v", err)
	}
}
