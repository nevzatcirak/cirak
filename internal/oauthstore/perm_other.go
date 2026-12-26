//go:build !unix

package oauthstore

import "os"

// ownedByMe: the grant store is built for unix users and refuses to be trusted elsewhere.
func ownedByMe(os.FileInfo) bool { return false }
