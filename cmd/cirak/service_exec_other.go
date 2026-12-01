//go:build !unix

package main

import "errors"

func serviceExec(string, []string, []string) error {
	return errors.New("a foreground start is not supported on this platform")
}
