// Package imagebuild is the BUILD step of ADR-038 A1 section 3.2 (slice T2): the image of a trusted workspace's devcontainer Dockerfile, built on the rootless daemon
// through the Docker Engine API, outside any workspace, BEFORE the workspace container exists.
//
// Built here, and tested against a FAKE daemon only (no real daemon, no network, no registry, no push):
//   - the build context is a COPY of the repository in a private directory, made by an allowlist (regular files only) and a denylist (secret names) plus a content scan,
//     with no Cirak secret in it (context.go);
//   - the Engine API shape: one `POST /build` (a tar context, closed query keys, the template's resource limits) and one `GET /images/{digest}/json`; the client has no
//     other call, no pull, no push, no registry credential (client.go);
//   - the build egress policy as DATA: the registries of the template and the hosts a feature needs, checked before any daemon call (egress.go, dockerfile.go);
//   - the recorded digest: the image ID the daemon reports, checked by an inspect before it is recorded (build.go);
//   - the cache keyed by the resolver's input hash and the digest of the copied context (cache.go).
//
// UNVERIFIED, and left so (ADR-038 A1 section 7, T2): whether the Engine API build endpoint and BuildKit features run on the rootless daemon with the egress proxy in the
// path. Nothing here claims it; the build does not ship until a W7-style live check shows it.
package imagebuild

import "errors"

// Errors a caller can test with errors.Is. No error carries text the daemon sent, a file's content, a credential or a host path outside the repository.
var (
	ErrContext          = errors.New("imagebuild: the build context cannot be made")
	ErrSecretInContext  = errors.New("imagebuild: a file of the context looks like a secret")
	ErrLimits           = errors.New("imagebuild: a limit is invalid or exceeded")
	ErrEgress           = errors.New("imagebuild: the build needs a host outside the egress policy")
	ErrNothingToBuild   = errors.New("imagebuild: this resolution has nothing to build")
	ErrFeaturesNotBuilt = errors.New("imagebuild: devcontainer features are not built by this step")
	ErrDaemon           = errors.New("imagebuild: the daemon refused or failed a call")
	ErrBuildFailed      = errors.New("imagebuild: the build failed")
	ErrDigest           = errors.New("imagebuild: the built image's digest cannot be recorded")
	ErrOutputLimit      = errors.New("imagebuild: the build output is over its limit")
	ErrImageTooLarge    = errors.New("imagebuild: the built image is over its size limit")
	ErrCache            = errors.New("imagebuild: the cache file is unusable")
)
