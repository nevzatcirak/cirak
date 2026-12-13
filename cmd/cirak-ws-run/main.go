// Command cirak-ws-run is the in-container wrapper of ADR-038 U4 (a): the Docker provider's Claude spawner execs it instead of `claude`. It is a static binary placed in
// the workspace image at /usr/local/bin/cirak-ws-run by the image's builder (CGO_ENABLED=0 go build ./cmd/cirak-ws-run). See internal/workspace/wsrun.
package main

import (
	"os"

	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

func main() {
	dir, err := os.Getwd()
	if err != nil {
		os.Exit(125)
	}
	os.Exit(wsrun.Run(os.Args[1:], wsrun.Options{
		Env: os.Environ(), Dir: dir, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Subreaper: true,
		Bwrap: "/usr/bin/bwrap", Socat: "/usr/bin/socat", ProbeCmd: []string{"/bin/true"},
	}))
}
