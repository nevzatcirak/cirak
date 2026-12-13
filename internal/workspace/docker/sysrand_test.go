package docker

import "crypto/rand"

func sysRandRead(p []byte) (int, error) { return rand.Read(p) }
