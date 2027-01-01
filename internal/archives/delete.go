package archives

import (
	"errors"
	"math"
	"os"
	"path/filepath"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ARCHIVE-DELETE (task #2723, D214 G-Archived-One; PR 2): the owner deletes ONE archived export. The removal is pinned like the workspace delete's: the export is verified against the receipt of the
// record first, and only the files the manifest names, the manifest and the (then empty) directory are removed, one by one with no recursion, no glob and no name from a request. Anything that
// does not verify, or any extra file in the directory, removes nothing.

// The closed words of a refused delete.
var (
	ErrDeleteUnknown    = errors.New("archives: no such archive")
	ErrDeleteBusy       = errors.New("archives: a download is running")
	ErrDeleteUnverified = errors.New("archives: the export does not verify, so nothing was removed")
	ErrDeleteFailed     = errors.New("archives: the export could not be removed")
)

// Delete removes the export of the archive with this id and then its entry in the record. The record entry goes FIRST: a removal that stops half way leaves files without an entry (never a listed
// archive that cannot be sent), and a second Delete of the same id answers ErrDeleteUnknown. It takes the one download slot, so no download runs while the files go.
func Delete(artifactDir, id string) error {
	a, err := deleteOne(artifactDir, id)
	if err == nil && afterDelete != nil {
		afterDelete(a)
	}
	return err
}

// afterDelete is told of an archive that was deleted, after the files and the entry are gone (HOME-WORDS: the record an agent's first request is kept in goes with the archive). The Bridge sets
// it once at start; nil: nobody is told.
var afterDelete func(Archive)

// SetAfterDelete sets the function that is told of each deleted archive, by the button and by the age rule alike.
func SetAfterDelete(f func(Archive)) { afterDelete = f }

func deleteOne(artifactDir, id string) (Archive, error) {
	a, ok := FindArchive(artifactDir, id)
	if !ok {
		return Archive{}, ErrDeleteUnknown
	}
	select {
	case downloadSlot <- struct{}{}:
		defer func() { <-downloadSlot }()
	default:
		return Archive{}, ErrDeleteBusy
	}
	d, err := prepare(artifactDir, a, math.MaxInt64)
	if err != nil {
		return Archive{}, ErrDeleteUnverified
	}
	if a.Kind == KindAgent { // the other kinds have no entry: the folder is all there is
		if err := RemoveArchive(artifactDir, workspace.ID(a.Workspace), a.ID); err != nil {
			return Archive{}, ErrDeleteFailed
		}
	}
	dir := a.Dir(artifactDir)
	for _, f := range d.list {
		if err := os.Remove(filepath.Join(dir, f.Name)); err != nil && !os.IsNotExist(err) {
			return Archive{}, ErrDeleteFailed
		}
	}
	if err := os.Remove(filepath.Join(dir, "manifest.json")); err != nil && !os.IsNotExist(err) {
		return Archive{}, ErrDeleteFailed
	}
	if err := os.Remove(dir); err != nil && !os.IsNotExist(err) { // not empty: an extra file Verify did not see appeared since; it is left, the owner is told
		return Archive{}, ErrDeleteFailed
	}
	return a, nil
}
