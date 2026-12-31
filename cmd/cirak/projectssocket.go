package main

import (
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-033 S5 (D55 Q1, option (c)): the Bridge's dedicated projects socket (console.projects_socket). It carries the two POST templates of
// projects.NewConsoleHandler and nothing else: never the dashboard (read-only, ADR-023 T11) and never the admin socket (release-guard). The directory is 0700
// and owned by the service user and the socket is 0600 (the same checks as the admin socket, admin.Listen). A same-UID process can still connect to it
// directly: that residual is recorded in ADR-033 section 10, and the handler's own validation (allowlist, caps, no delete, audit) is the bound.

type projectsSocket struct {
	srv *http.Server
	ln  net.Listener
}

// openProjectsSocket serves the projects socket when console.projects_socket is set. Unset: nil, nil. Set without the projects keys: a start refusal (the
// socket would serve nothing). Set in a read-only process, or one whose registry is not the writer: ignored with a log line, like the admin socket (no
// socket is created, so the gate's POST answers 502). The path must be neither the admin socket nor the dashboard socket.
func openProjectsSocket(env func(string) string, pw *projectsWiring, readOnly bool) (*projectsSocket, error) {
	return openProjectsSocketWith(env, pw, readOnly, nil, nil)
}

// openProjectsSocketWith is openProjectsSocket with the check of the limits route (LIMITS-1); nil leaves that route FORBIDDEN `limits_disabled`.
func openProjectsSocketWith(env func(string) string, pw *projectsWiring, readOnly bool, limits projects.LimitsChecker, apply projects.LimitsApplier) (*projectsSocket, error) {
	return openProjectsSocketPublish(env, pw, readOnly, limits, apply, nil)
}

// openProjectsSocketPublish is openProjectsSocketWith with the three routes of publishing (PUB-3); nil leaves them FORBIDDEN `publish_disabled`.
func openProjectsSocketPublish(env func(string) string, pw *projectsWiring, readOnly bool, limits projects.LimitsChecker, apply projects.LimitsApplier, pub projects.PublishAdmin) (*projectsSocket, error) {
	return openProjectsSocketRemove(env, pw, readOnly, limits, apply, pub, nil)
}

// openProjectsSocketRemove is openProjectsSocketPublish with the removal of a project (PROJECT-REMOVE); nil leaves that route FORBIDDEN `remove_disabled`.
func openProjectsSocketRemove(env func(string) string, pw *projectsWiring, readOnly bool, limits projects.LimitsChecker, apply projects.LimitsApplier, pub projects.PublishAdmin, rm projects.ProjectRemover) (*projectsSocket, error) {
	path := env(console.EnvProjectsSocket)
	if path == "" {
		return nil, nil
	}
	if pw == nil {
		return nil, errors.New("console.projects_socket is set but the projects keys are not: the socket would serve nothing (ADR-033)")
	}
	if other := sharedSocket(env, console.EnvProjectsSocket); other != "" { // FIX-2308: the one list of the schema
		return nil, errors.New("console.projects_socket must not be another socket of the Bridge (" + other + "): the write surface never shares another socket")
	}
	if readOnly || !pw.reg.Writable() {
		log.Printf("console.projects_socket ignored: this process cannot write the project registry, so it opens no projects socket")
		return nil, nil
	}
	ln, err := admin.Listen(path, os.Geteuid())
	if err != nil {
		return nil, err
	}
	var onb projects.Onboarder // a nil interface unless onboarding is enabled, never a typed nil
	if pw.onboard != nil {
		onb = pw.onboard
	}
	srv := &http.Server{
		Handler: projects.WithRequests(projects.WithRemover(projects.NewConsoleHandlerWithKeys(pw.reg, onb, nil, limits, apply, pub, cloneKeyAdmin(pw)), rm), pw.cleanup), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10,
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("projects socket: %v", err)
		}
	}()
	log.Printf("projects socket (ADR-033 S5, six POST templates) listening on %s", path)
	return &projectsSocket{srv: srv, ln: ln}, nil
}

// Close stops serving and removes the socket file. It is safe on a nil value.
func (p *projectsSocket) Close() {
	if p == nil {
		return
	}
	_ = p.srv.Close()
}

// cloneKeyAdmin is the store of the key for reading private projects as the handler takes it: nil, never a typed nil, when this process has none (CLONE-KEY).
func cloneKeyAdmin(pw *projectsWiring) projects.CloneKeyAdmin {
	if pw == nil || pw.cloneKey == nil {
		return nil
	}
	return pw.cloneKey
}
