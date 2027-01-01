package archives

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// ARCHIVE-POLICY (task #2723, D214 "Delete by itself"; PR 3): the owner may let the Bridge delete an archived export by itself after 90 days or a year; the default is never. The choice is one
// small private file beside the exports; the Bridge sweeps hourly; a week before an export is due the Home status says so (see cmd/cirak).

// PolicyFile is the choice's file in the artifact directory.
const PolicyFile = "archives-policy.json"

// KeepChoices are the closed values of the choice, in days: 0 is never.
var KeepChoices = []int{0, 90, 365}

// NoticeDays is how long before an export is due the owner is told.
const NoticeDays = 7

var errPolicyFile = errors.New("archives: the policy file cannot be read")

type policyDoc struct {
	V        int `json:"v"`
	KeepDays int `json:"keep_days"`
	Also     int `json:"also,omitempty"` // the kinds besides agents (AlsoWorkspaces, AlsoProjects) the person chose
}

// ValidKeep says a number of days is one of the three choices.
func ValidKeep(d int) bool {
	for _, c := range KeepChoices {
		if c == d {
			return true
		}
	}
	return false
}

// ReadPolicy is the days an archive is kept: 0 (never delete by itself) when the file is not there. A file that is not the Bridge's, wider than 0600, a link, over 256 bytes or not exactly
// the shape is an error, and a caller that gets one deletes nothing.
func ReadPolicy(artifactDir string) (int, error) {
	d, _, err := ReadPolicyFull(artifactDir)
	return d, err
}

// ReadPolicyFull is ReadPolicy with the kinds besides agents that the choice covers (0: agents only, as before this choice existed).
func ReadPolicyFull(artifactDir string) (days, also int, err error) {
	f, err := os.OpenFile(filepath.Join(artifactDir, PolicyFile), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, nil
		}
		return 0, 0, errPolicyFile
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o077 != 0 || !wslife.OwnedByBridge(st) || st.Size() > 256 {
		return 0, 0, errPolicyFile
	}
	b, err := io.ReadAll(io.LimitReader(f, 257))
	if err != nil {
		return 0, 0, errPolicyFile
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var d policyDoc
	if err := dec.Decode(&d); err != nil || d.V != 1 || dec.More() || !ValidKeep(d.KeepDays) || !ValidAlso(d.Also) {
		return 0, 0, errPolicyFile
	}
	return d.KeepDays, d.Also, nil
}

// WritePolicy sets the choice (one of KeepChoices) for agents alone: a call that does not name the kinds never widens what is deleted.
func WritePolicy(artifactDir string, days int) error { return WritePolicyAlso(artifactDir, days, 0) }

// WritePolicyAlso sets the choice and the kinds besides agents it covers: a temporary file, fsync, rename.
func WritePolicyAlso(artifactDir string, days, also int) error {
	if !ValidKeep(days) || !ValidAlso(also) {
		return errPolicyFile
	}
	if err := wslife.CheckArtifactDir(artifactDir); err != nil {
		return err
	}
	b, _ := json.Marshal(policyDoc{V: 1, KeepDays: days, Also: also})
	tmp := filepath.Join(artifactDir, PolicyFile+".tmp")
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	serr := f.Sync()
	cerr := f.Close()
	if werr != nil || serr != nil || cerr != nil {
		_ = os.Remove(tmp)
		return errors.Join(werr, serr, cerr)
	}
	if err := os.Rename(tmp, filepath.Join(artifactDir, PolicyFile)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Due splits the archives by the choice: expired are those archived keepDays or more before now, soon those that become so within NoticeDays. keepDays 0 gives none of either.
func Due(all []Archive, keepDays int, now time.Time) (expired, soon []Archive) {
	if keepDays <= 0 {
		return nil, nil
	}
	keep := time.Duration(keepDays) * 24 * time.Hour
	for _, a := range all {
		switch left := a.At.Add(keep).Sub(now); {
		case left <= 0:
			expired = append(expired, a)
		case left <= NoticeDays*24*time.Hour:
			soon = append(soon, a)
		}
	}
	return expired, soon
}

// Covered is the archives of the kinds the choice covers: agents always, the others once the person chose them.
func Covered(all []Archive, also int) []Archive {
	var out []Archive
	for _, a := range all {
		if covers(also, a.Kind) {
			out = append(out, a)
		}
	}
	return out
}

// Sweep deletes every archive that is due by the choice and writes one line for each. A policy or a record that cannot be read deletes nothing. It returns how many went.
func Sweep(artifactDir string, now time.Time) int {
	days, also, err := ReadPolicyFull(artifactDir)
	if err != nil || days == 0 {
		return 0
	}
	all, _, err := ListArchives(artifactDir)
	if err != nil {
		return 0
	}
	expired, _ := Due(Covered(all, also), days, now)
	n := 0
	for _, a := range expired {
		err := Delete(artifactDir, a.ID)
		out := "deleted"
		if err != nil {
			out = "refused:" + err.Error()
		} else {
			n++
		}
		slog.Info("archive delete by itself", "event", "workspace_action", "source", "archive_sweep", "action", "archive_delete", "archive", a.ID, "agent", a.Agent, "days", days, "outcome", out)
	}
	return n
}
