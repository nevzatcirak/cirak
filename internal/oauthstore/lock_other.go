//go:build !unix

package oauthstore

import "time"

// The store is refused on a system without unix ownership (ownedByMe is false there), so it never gets as far as a lock.
func lockFile(string, time.Duration) (func(), error) { return nil, ErrNotPrivate }
