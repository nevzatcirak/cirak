package console

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

const maxSecretFile = 4096

// ReadGateSecret reads the shared secret file once (ADR-031 section 2, gate 2). The file is opened with O_NOFOLLOW
// (which covers only the last path component), so every ancestor directory of the resolved path must also be owned
// by root or the service user and not group- or other-writable (a sticky, root-owned directory such as /tmp is
// accepted); fstat must show a regular file, mode exactly 0600, owned by the service user; the content is at least 32
// bytes after one trailing newline. A same-uid replacement of the file is the trust domain itself and is accepted.
// No error carries the secret value.
func ReadGateSecret(path string, serviceUID uint32) ([]byte, error) {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("gate secret file: the path must be absolute and clean")
	}
	return readGateSecret(path, serviceUID)
}

// parseSecret trims one trailing newline and refuses anything that is not one line of at least 32 bytes.
func parseSecret(b []byte) ([]byte, error) {
	v := strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	if strings.ContainsAny(v, "\r\n\x00") {
		return nil, errors.New("gate secret file: the secret must be a single line without NUL")
	}
	if len(v) < minSecretLen {
		return nil, fmt.Errorf("gate secret file: the secret must be at least %d bytes", minSecretLen)
	}
	return []byte(v), nil
}

// checkAncestors applies the every-ancestor rule from dir up to the root: each must be a directory owned by root or the
// service user and not group- or other-writable, unless it is sticky and root-owned.
func checkAncestors(dir string, serviceUID uint32, stat func(string) (fs.FileInfo, error)) error {
	for p := dir; ; {
		info, err := stat(p)
		if err != nil {
			return errors.New("gate secret file: an ancestor directory cannot be inspected")
		}
		if !info.IsDir() {
			return errors.New("gate secret file: an ancestor is not a directory")
		}
		owner, ok := ownerUID(info)
		if !ok {
			return errors.New("gate secret file: an ancestor's owner cannot be determined")
		}
		if owner != 0 && owner != serviceUID {
			return errors.New("gate secret file: an ancestor directory is owned by neither root nor the service user")
		}
		if info.Mode().Perm()&0o022 != 0 && !(info.Mode()&fs.ModeSticky != 0 && owner == 0) {
			return errors.New("gate secret file: an ancestor directory is group- or other-writable")
		}
		parent := filepath.Dir(p)
		if parent == p {
			return nil
		}
		p = parent
	}
}
