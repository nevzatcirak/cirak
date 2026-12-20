//go:build !unix

package console

import "errors"

// osLstatSocket is not available off Unix: the code surface is a Linux feature (a Unix socket per workspace).
func osLstatSocket(string) (SocketInfo, error) { return SocketInfo{}, errors.New("not available") }
