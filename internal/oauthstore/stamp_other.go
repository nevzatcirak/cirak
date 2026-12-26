//go:build !unix

package oauthstore

import "os"

const noFollow = 0

func stampOf(fi os.FileInfo) fileStamp { return fileStamp{size: fi.Size(), mod: fi.ModTime()} }
