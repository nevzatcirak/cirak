package projects

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// ADR-033 S2, sections 4 and 5: the start-up checks of the credential file, the credential helper and the clone root. Every check here uses Lstat on the
// path and nothing else: Cirak NEVER opens, reads or hashes the credential file (only the helper git runs reads it), which a test pins by scanning this
// file for open and read calls.

// ownerFn presents the owning user ID of a file; a test replaces it to show a file owned by somebody else. ok is false when the platform does not expose it,
// which every caller treats as a refusal.
var ownerFn = func(fi os.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0, false
	}
	return st.Uid, true
}

// maxLinks bounds the system symlinks one ancestor walk resolves.
const maxLinks = 8

// checkAncestors walks every component from "/" down to dir (inclusive) with Lstat: each must be a real directory owned by the service user or by root and
// not group- or other-writable (a sticky root-owned directory such as /tmp is exempt). A symbolic link is refused unless it is root-owned (a system layout
// such as /bin -> usr/bin); its text is then read once, refused if it holds a ".." element, and walked from the root with the same rules. A component that
// cannot be inspected is a refusal, never a skip.
func checkAncestors(dir string) error { return walkAncestors(dir, 0) }

func walkAncestors(dir string, links int) error {
	cur := "/"
	for _, name := range strings.Split(strings.TrimPrefix(dir, "/"), "/") {
		if name == "" {
			continue
		}
		cur = filepath.Join(cur, name)
		fi, err := os.Lstat(cur)
		if err != nil {
			return fmt.Errorf("%s cannot be inspected", cur)
		}
		owner, ok := ownerFn(fi)
		if !ok {
			return fmt.Errorf("the owner of %s cannot be determined", cur)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			if owner != 0 || links >= maxLinks {
				return fmt.Errorf("%s is a symbolic link (refused, never followed)", cur)
			}
			target, err := os.Readlink(cur)
			if err != nil || target == "" {
				return fmt.Errorf("%s cannot be inspected", cur)
			}
			for _, part := range strings.Split(target, "/") {
				if part == ".." {
					return fmt.Errorf("%s is a symbolic link whose target holds \"..\" (refused)", cur)
				}
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(cur), target)
			}
			return walkAncestors(filepath.Clean(target+strings.TrimPrefix(dir, cur)), links+1)
		}
		if !fi.IsDir() {
			return fmt.Errorf("%s is not a directory", cur)
		}
		if owner != uint32(os.Geteuid()) && owner != 0 {
			return fmt.Errorf("%s is owned by neither the service user nor root", cur)
		}
		if fi.Mode().Perm()&0o022 != 0 && !(fi.Mode()&os.ModeSticky != 0 && owner == 0) {
			return fmt.Errorf("%s is group- or other-writable", cur)
		}
	}
	return nil
}

// CheckCredential validates the credential file and the helper with Lstat only. No credential configured is not an error (an anonymous clone). A helper
// without a credential file is refused. The file must be a regular, single-link file owned by the service user, readable and writable by the owner only
// (no group or other bit), under ancestors that are not group- or other-writable; the helper a regular, executable file owned by the service user, not
// group- or other-writable, under the same kind of ancestors.
func CheckCredential(cfg *Config) error {
	if cfg == nil {
		return nil
	}
	return CheckCredentialNamed(cfg.CredentialFile, cfg.CredentialHelper, "projects.credential_file", "projects.credential_helper")
}

// CheckCredentialNamed is CheckCredential for a pair of files whose configuration keys are fileKey and helperKey: the messages name the key the person set (publishing has its own pair, FIX-W25).
func CheckCredentialNamed(file, helper, fileKey, helperKey string) error {
	if helper != "" && file == "" {
		return fmt.Errorf("a credential helper needs %s (the file it reads)", fileKey)
	}
	if file != "" {
		if err := CheckCredentialFile(file, fileKey); err != nil {
			return err
		}
	}
	if helper != "" {
		return CheckCredentialHelper(helper, helperKey)
	}
	return nil
}

// CheckCredentialFile is the credential file's half: a regular, single-link file owned by the service user with no group or other bit, under safe ancestors.
func CheckCredentialFile(file, key string) error {
	fi, err := regularOwned(file, key)
	if err != nil {
		return err
	}
	if fi.Mode().Perm()&0o077 != 0 || fi.Mode().Perm()&0o400 == 0 {
		return fmt.Errorf("%s must have no group or other permission bits (mode 0600)", key)
	}
	if nlink(fi) != 1 {
		return fmt.Errorf("%s must have a single link", key)
	}
	return nil
}

// CheckCredentialHelper is the helper's half: a regular, executable file owned by the service user, not group- or other-writable, under safe ancestors.
func CheckCredentialHelper(helper, key string) error {
	fi, err := regularOwned(helper, key)
	if err != nil {
		return err
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s must not be group- or other-writable", key)
	}
	if fi.Mode().Perm()&0o100 == 0 {
		return fmt.Errorf("%s must be executable by its owner", key)
	}
	return nil
}

// CheckCredentialDir is the check of the directory a token file is to be written in: it exists, and it and every ancestor are the service user's (or root's) and not group- or other-writable. The console's form
// writes a temporary file there and renames it, so a directory that is missing or open to others makes the first Save fail.
func CheckCredentialDir(file, key string) error {
	if err := checkAncestors(filepath.Dir(file)); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

// CredentialAbsent reports whether nothing is at path (Lstat says it does not exist): a file the console's form has yet to write.
func CredentialAbsent(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, os.ErrNotExist)
}

// regularOwned Lstats path: a real regular file owned by the service user, under checked ancestors.
func regularOwned(path, what string) (os.FileInfo, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("%s cannot be inspected", what)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a regular file (no symbolic link)", what)
	}
	if owner, ok := ownerFn(fi); !ok || owner != uint32(os.Geteuid()) {
		return nil, fmt.Errorf("%s must be owned by the service user", what)
	}
	if err := checkAncestors(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return fi, nil
}

// CheckCloneRoot Lstats projects.clone_root itself (not only the destination): an absolute, clean path to a real directory owned by the service user, not
// group- or other-writable, with no symbolic link and no group- or other-writable component above it (ADR-033 section 5).
func CheckCloneRoot(path string) error {
	if err := absClean(path); err != nil {
		return errors.New("projects.clone_root must be an absolute, clean path")
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return errors.New("projects.clone_root cannot be inspected")
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return errors.New("projects.clone_root must be a real directory (no symbolic link)")
	}
	if owner, ok := ownerFn(fi); !ok || owner != uint32(os.Geteuid()) {
		return errors.New("projects.clone_root must be owned by the service user")
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return errors.New("projects.clone_root must not be group- or other-writable")
	}
	if err := checkAncestors(filepath.Dir(path)); err != nil {
		return fmt.Errorf("projects.clone_root: %w", err)
	}
	return nil
}
