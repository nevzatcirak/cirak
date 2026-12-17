//go:build !linux

package wslife

func syscallUmask(m int) int { return m }
