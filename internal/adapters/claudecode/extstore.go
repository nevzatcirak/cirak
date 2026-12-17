package claudecode

// D81: the approved-extension set of one worker, the pure shape (the file store is internal/claudewire/extstore.go).

import (
	"errors"
	"sort"
)

const (
	extStoreVersion = 1
	maxExtNames     = 256
	// MaxExtStoreBytes bounds a store file.
	MaxExtStoreBytes = 64 << 10
)

// ErrExtensionStore is the closed refusal of an unusable store (missing is not an error: it is the empty set).
var ErrExtensionStore = errors.New("claudecode: the approved-extension store is unusable")

// ExtensionSet is the stored shape: names only.
type ExtensionSet struct {
	Version int      `json:"version"`
	Plugins []string `json:"plugins"`
	MCP     []string `json:"mcp"`
}

// Valid reports whether the set is of the stored shape: version 1, at most 256 names per list, every name non-empty and within the closed character set.
func (s ExtensionSet) Valid() error {
	if s.Version != extStoreVersion || len(s.Plugins) > maxExtNames || len(s.MCP) > maxExtNames {
		return ErrExtensionStore
	}
	for _, l := range [][]string{s.Plugins, s.MCP} {
		for _, n := range l {
			if !ValidExtensionName(n) {
				return ErrExtensionStore
			}
		}
	}
	return nil
}

// Normalized returns the set with each list sorted and unique.
func (s ExtensionSet) Normalized() ExtensionSet {
	return ExtensionSet{Version: extStoreVersion, Plugins: uniqSortedCopy(s.Plugins), MCP: uniqSortedCopy(s.MCP)}
}

func uniqSortedCopy(l []string) []string {
	c := append([]string{}, l...)
	sort.Strings(c)
	out := []string{}
	for _, n := range c {
		if len(out) == 0 || out[len(out)-1] != n {
			out = append(out, n)
		}
	}
	return out
}
