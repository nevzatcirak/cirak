// Package profilesrc is the profile store (internal/profiles) as the docker provider's workspace.ProfileSource (ADR-038 A2 HP2). It is not wired into a running Bridge yet:
// the docker provider is not (cmd/cirak/workspace.go), so nothing here runs in production; it is the typed seam HP3 and the wiring slice use.
package profilesrc

import (
	"context"
	"errors"
	"io"
	"sort"

	"github.com/nevzatcirak/cirak/internal/profiles"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

type storeProfileSource struct{ store *profiles.Store }

// New makes the source of a store.
func New(s *profiles.Store) workspace.ProfileSource { return storeProfileSource{store: s} }

// Profile carries names, fields, the version and the secrets' expiry. The store has no way to read a value, so none is here.
func (s storeProfileSource) Profile(_ context.Context, name string) (workspace.ProfileData, error) {
	p, err := s.store.Get(name)
	switch {
	case errors.Is(err, profiles.ErrNotFound):
		return workspace.ProfileData{}, workspace.ErrProfileNotFound
	case err != nil:
		return workspace.ProfileData{}, err
	}
	d := workspace.ProfileData{Name: p.Name, Version: p.Version, Model: p.Model, GitName: p.GitName, GitEmail: p.GitEmail, OpenCode: p.OpenCode}
	for _, sec := range p.Secrets {
		d.Secrets = append(d.Secrets, workspace.ProfileSecret{Name: sec.Name, Expires: sec.Expires})
	}
	sort.Slice(d.Secrets, func(i, j int) bool { return d.Secrets[i].Name < d.Secrets[j].Name })
	return d, nil
}

// OpenSecret is the store's one reader of a value.
func (s storeProfileSource) OpenSecret(_ context.Context, profile, secret string) (io.ReadCloser, error) {
	return s.store.OpenSecret(profile, secret)
}
