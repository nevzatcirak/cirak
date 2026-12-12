//go:build !linux

package claudewire

import (
	"errors"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// OSTail is not available off Linux (the Claude adapter's discovery is Linux-only too).
type OSTail struct{}

func (OSTail) OpenTail(string) (claudecode.TailFile, error) {
	return nil, errors.New("claudewire: reading a native transcript is supported on Linux only")
}
