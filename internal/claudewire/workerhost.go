package claudewire

// ADR-035 slice S2: the production host of the worker profile (claudecode.WorkerHost). It creates the per-worker temp
// directory, pins the settings.json of a worker's CLAUDE_CONFIG_DIR, writes the creation record of Q9 and measures free space.
// The pure core and the runner only call it through the interface (they never touch a directory themselves).

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sort"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// maxWorkerUserSettings bounds the settings.json read back for the pin comparison.
const maxWorkerUserSettings = 256 << 10

// workerSettingsName is the user-scope settings file of a CLAUDE_CONFIG_DIR.
const workerSettingsName = "settings.json"

// OSWorkerHost is the production claudecode.WorkerHost.
type OSWorkerHost struct{}

var _ claudecode.WorkerHost = OSWorkerHost{}

// ListNames lists the names under dir, sorted (names only, nothing is opened below dir). A missing dir is an empty list.
func (OSWorkerHost) ListNames(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ents))
	for _, e := range ents {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out, nil
}

// EnsureTmp creates the directory mode 0700 when absent (it never follows or replaces an existing entry) and then applies
// claudecode.CheckWorkerTmp: a symlink, a foreign owner or another mode refuses the run.
func (OSWorkerHost) EnsureTmp(p string, uid uint32) error {
	if err := os.Mkdir(p, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("claudewire: worker temp directory: %w", err)
	}
	return claudecode.CheckWorkerTmp(claudecode.OSFS{}, p, uid)
}

// PinConfig makes <dir>/settings.json exactly content: unchanged when it already is, otherwise replaced atomically by a new
// private file in the same directory. dir itself is the maintainer's (it holds the worker's login) and must be a real 0700
// directory of uid. Every access goes through an os.Root of dir, so no component outside it is followed.
func (OSWorkerHost) PinConfig(dir string, uid uint32, content string) error {
	if err := claudecode.CheckPrivateDir(claudecode.OSFS{}, dir, "worker config directory", uid); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("claudewire: worker config directory: %w", err)
	}
	defer root.Close()
	if info, err := root.Lstat(workerSettingsName); err == nil {
		if !info.Mode().IsRegular() || info.Size() > maxWorkerUserSettings {
			return fmt.Errorf("claudewire: %s/%s is not a regular file of bounded size", dir, workerSettingsName)
		}
		if f, err := root.Open(workerSettingsName); err == nil {
			got, rerr := io.ReadAll(io.LimitReader(f, maxWorkerUserSettings+1))
			_ = f.Close()
			if rerr == nil && bytes.Equal(got, []byte(content)) {
				return nil
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("claudewire: worker settings.json: %w", err)
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return err
	}
	tmp := workerSettingsName + ".cirak-" + hex.EncodeToString(b[:])
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("claudewire: worker settings.json: %w", err)
	}
	_, werr := f.Write([]byte(content))
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		_ = root.Remove(tmp)
		return fmt.Errorf("claudewire: worker settings.json: %w", err)
	}
	if err := root.Rename(tmp, workerSettingsName); err != nil {
		_ = root.Remove(tmp)
		return fmt.Errorf("claudewire: worker settings.json: %w", err)
	}
	return nil
}

// FreeBytes is statfs of dir.
func (OSWorkerHost) FreeBytes(dir string) (uint64, error) { return freeBytes(dir) }

// Record writes the creation record of uuid: an empty private file named by the uuid in r.Dir, created 0700 when absent (an
// existing directory must pass the private directory check). The record is confirmed through r.Has before it counts.
func (OSWorkerHost) Record(r claudecode.WorkerRecord, uuid string) error {
	if !claudecode.ValidUUID(uuid) || !claudecode.ValidSettingsPath(r.Dir) {
		return errors.New("claudewire: invalid worker record")
	}
	if err := os.Mkdir(r.Dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("claudewire: worker record directory: %w", err)
	}
	if err := claudecode.CheckPrivateDir(claudecode.OSFS{}, r.Dir, "worker record directory", r.UID); err != nil {
		return err
	}
	root, err := os.OpenRoot(r.Dir)
	if err != nil {
		return fmt.Errorf("claudewire: worker record directory: %w", err)
	}
	defer root.Close()
	f, err := root.OpenFile(uuid, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("claudewire: worker record: %w", err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	if !r.Has(uuid) {
		return errors.New("claudewire: the worker record could not be confirmed")
	}
	return nil
}
