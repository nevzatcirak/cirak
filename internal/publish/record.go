package publish

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// record is <registry_dir>/<project>/published.json (A3 section 3.3): per "<workspace>/<agent>", the last commit the Bridge pushed and when. It is the Bridge's own and outside every root a
// container sees; what it holds is what "a branch the Bridge made" means.
type record struct {
	V       int              `json:"v"`
	Entries map[string]entry `json:"entries"`
}

type entry struct {
	Commit string `json:"commit"`
	At     string `json:"at"`
	PR     int    `json:"pr,omitempty"`
}

func (r record) last(ws, agent string) string { return r.Entries[ws+"/"+agent].Commit }

const recordFile = "published.json"

const maxRecordBytes = 1 << 20

func loadRecord(registryDir, project string) (record, error) {
	rec := record{V: 1, Entries: map[string]entry{}}
	b, err := readRegular(filepath.Join(registryDir, project), recordFile)
	if errors.Is(err, fs.ErrNotExist) {
		return rec, nil
	}
	if err != nil {
		return rec, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var got record
	if err := dec.Decode(&got); err != nil || got.V != 1 || dec.More() {
		return rec, errors.New("the publication record is not the shape the Bridge writes")
	}
	for k, e := range got.Entries {
		if !oidShape.MatchString(e.Commit) || k == "" {
			return rec, errors.New("the publication record holds a value that is not a commit")
		}
	}
	if got.Entries == nil {
		got.Entries = map[string]entry{}
	}
	return got, nil
}

func readRegular(dir, name string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	li, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !li.Mode().IsRegular() || li.Size() > maxRecordBytes {
		return nil, errors.New("not a regular file within the bound")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var buf bytes.Buffer
	_, err = buf.ReadFrom(f)
	return buf.Bytes(), err
}

func saveRecord(registryDir, project, ws, agent, commit string, at time.Time) error {
	rec, err := loadRecord(registryDir, project)
	if err != nil {
		return err
	}
	e := rec.Entries[ws+"/"+agent]
	e.Commit, e.At = commit, at.UTC().Format(time.RFC3339)
	rec.Entries[ws+"/"+agent] = e
	dir := filepath.Join(registryDir, project)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, recordFile+".tmp-")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(b)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return werr
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, recordFile))
}
