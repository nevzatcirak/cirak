//go:build !unix

package claudewire

import "github.com/nevzatcirak/cirak/internal/adapters/claudecode"

// CheckRemoval refuses: no fd-relative removal on this platform.
func CheckRemoval(claudecode.Admitted) error { return claudecode.ErrRemovalUnsupported }

// RemoveSession refuses: no fd-relative removal on this platform.
func RemoveSession(claudecode.Admitted, func(string)) (claudecode.Removal, error) {
	return claudecode.Removal{}, claudecode.ErrRemovalUnsupported
}
