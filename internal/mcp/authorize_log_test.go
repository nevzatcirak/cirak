package mcp

import (
	"io"
	"log/slog"
)

// slogDefault sends the default logger to w and returns the function that puts the old one back.
func slogDefault(w io.Writer) func() {
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(w, nil)))
	return func() { slog.SetDefault(old) }
}
