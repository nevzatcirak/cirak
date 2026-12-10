package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/nevzatcirak/cirak/internal/release"
)

// upgradeClient is the release client: it follows at most ten redirects and refuses any hop that is not https (#1057 P3-4),
// so the release files never travel over plain http, even under --insecure-checksum-only.
func upgradeClient() *http.Client {
	return &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" {
			return fmt.Errorf("refusing a redirect to a non-https URL (%s)", req.URL.Scheme)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}}
}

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
	resp, err := upgradeClient().Do(req)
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
