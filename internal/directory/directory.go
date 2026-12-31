// Package directory is who a person is, who their managers are, who reports to them and who administers (ADR-044 section 3, D179): the identity provider's truth, never Cirak's own.
//
// Cirak holds one small interface (Directory) and one adapter per provider; nothing that names a provider lives outside its adapter, in a directory of its own below this one. The
// core (Resolver) puts the rules of section 3.3 and section 4 on top of any adapter: a cache of at most 60 seconds, fail closed for other people's work, the chain cut at depth 8, a
// loop that gives sight to nobody, and an administrator that is never nobody. The package that asks it, not this one, decides what a manager may do (internal/access).
//
// Nothing here is switched on: no part of the Bridge builds a Resolver yet.
package directory

import (
	"context"
	"errors"
)

// Person is who a login is. Sub is the provider's own id, never Cirak's. Active false is a person who is gone (removed or disabled at the provider).
type Person struct {
	Sub    string
	Name   string
	Active bool
}

// Directory is the whole of what Cirak asks a provider. An adapter maps the provider's words to these four calls and nothing else. Every answer holds the provider's own ids (sub).
//
// Chain is the managers of sub, nearest first, the whole chain: an adapter may return a loop (A manages B manages A) and a chain of any length, the core cuts both. Reports is everybody
// below sub, all levels. Administrators is never relied upon to be non-empty by the adapter: the core refuses an answer that names none.
type Directory interface {
	Person(ctx context.Context, iss, sub string) (Person, error)
	Chain(ctx context.Context, sub string) ([]string, error)
	Reports(ctx context.Context, sub string) ([]string, error)
	Administrators(ctx context.Context) ([]string, error)
}

var (
	// ErrUnavailable is a provider that cannot be reached (or answered with an error, or too late).
	ErrUnavailable = errors.New("directory unavailable")
	// ErrUnknown is no such person.
	ErrUnknown = errors.New("directory: no such person")
	// ErrNoAdministrator is a first read that names no administrator: Cirak does not start several-user mode with nobody who can administer (section 4).
	ErrNoAdministrator = errors.New("directory names no administrator")
)
