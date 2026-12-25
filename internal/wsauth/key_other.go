//go:build !unix

package wsauth

import "errors"

// LoadKey is not supported off unix: the file rules (owner, mode, ancestors) cannot be checked there.
func LoadKey(string, uint32) ([]byte, error) {
	return nil, errors.New("ws key file: not supported on this platform")
}
