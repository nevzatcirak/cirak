//go:build race

package main

// realDockerRace: the real-Docker test builds programs and images; under -race it would run the same path a second time, so it is left to the plain test run.
const realDockerRace = true
