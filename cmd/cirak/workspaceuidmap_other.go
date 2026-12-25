//go:build !linux

package main

import (
	"errors"

	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

func procUIDMap(string, uint32) ([]docker.IDRange, error) {
	return nil, errors.New("the Docker provider needs Linux")
}
