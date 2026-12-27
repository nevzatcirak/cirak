package console

import (
	"errors"
	"fmt"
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
	return readGateSecret(path, serviceUID, parseSecret)
}

// ReadClientSecret reads the OIDC client secret file (LOGIN-L1, console.login_providers client_secret_file) under exactly the rules of the gate secret file: every ancestor private, a regular
// file of mode 0600 owned by the service user, opened without following a link. The content is one line of 8 to 512 printable bytes (a provider chooses the length of its secrets). No
// error carries the secret value.
func ReadClientSecret(path string, serviceUID uint32) ([]byte, error) {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("OIDC client secret file: the path must be absolute and clean")
	}
	return readGateSecret(path, serviceUID, parseClientSecret)
}

func parseClientSecret(b []byte) ([]byte, error) {
	v := strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	if len(v) < 8 || len(v) > 512 {
		return nil, errors.New("OIDC client secret file: the secret must be 8 to 512 bytes")
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x21 || v[i] > 0x7e {
			return nil, errors.New("OIDC client secret file: the secret must be one line of printable ASCII")
		}
	}
	return []byte(v), nil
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
