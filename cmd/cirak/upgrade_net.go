package main

import (
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/nevzatcirak/cirak/internal/release"
)

// httpsFetch downloads one release file over https only, from the fixed release base. It never reads a token,
// never follows a non-https URL and bounds the response; the URL is built from the closed name set, so no
// operator value reaches the request.
func httpsFetch(ctx context.Context, base, tag, name string) ([]byte, error) {
	url := releaseURL(base, tag, name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "cirak-upgrade")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %s for %s", resp.Status, url)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, release.MaxBinaryBytes+1<<20))
	if err != nil {
		return nil, err
	}
	return data, nil
}
