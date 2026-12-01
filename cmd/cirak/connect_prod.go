package main

import "os/exec"

func lookPathProduction(name string) (string, error) { return exec.LookPath(name) }
