package main

// ADR-042 A2 N0, N1, N2 (task #2496): the node form. `server.role` is "main" (today's Cirak, byte for byte) or "node". The node refuses every key of the main form, opens exactly one
// page on this computer (internal/node) and nothing of the Bridge: no listener, no socket, no lock, no token. The machine's side (the dial, N3 and N4) is not built.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/node"
	"github.com/nevzatcirak/cirak/internal/passauth"
)

const (
	envRole           = "CIRAK_ROLE"
	envNodeListen     = "CIRAK_NODE_LISTEN"
	envNodeStateDir   = "CIRAK_NODE_STATE_DIR"
	containerStateDir = "/var/lib/cirak-node"
)

type nodePlan struct {
	listen   string
	stateDir string
}

// inContainerFn says whether the process runs in a container; a test replaces it.
var inContainerFn = func() bool {
	for _, p := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Lstat(p); err == nil {
			return true
		}
	}
	return false
}

// nodePlanOf reads the role. isNode is false for the main form (the plan is then empty and nothing else is looked at); with a bad role or a refused key, key names it and msg says why.
func nodePlanOf(env func(string) string, inContainer bool, home func() (string, error)) (p nodePlan, isNode bool, key, msg string) {
	role, err := node.ParseRole(env(envRole))
	if err != nil {
		return nodePlan{}, false, "server.role", err.Error()
	}
	if role != node.RoleNode {
		return nodePlan{}, false, "", ""
	}
	paths := make([]string, len(config.Keys))
	envOf := map[string]string{}
	for i, k := range config.Keys {
		paths[i] = k.Path
		envOf[k.Path] = k.Env
	}
	if bad := node.RefusedKeys(paths, func(path string) bool { return env(envOf[path]) != "" }); len(bad) > 0 {
		return nodePlan{}, true, bad[0], bad[0] + " belongs to the main Cirak and is refused in the node role (server.role: node); the node's own keys are node.listen and node.state_dir" +
			func() string {
				if len(bad) > 1 {
					return fmt.Sprintf(" (and %d more)", len(bad)-1)
				}
				return ""
			}()
	}
	listen := env(envNodeListen)
	if err := node.CheckListen(listen, inContainer); err != nil {
		return nodePlan{}, true, "node.listen", err.Error()
	}
	if listen == "" {
		listen = node.DefaultListen
	}
	dir := env(envNodeStateDir)
	if dir == "" {
		if inContainer {
			dir = containerStateDir
		} else if h, err := home(); err == nil && h != "" {
			dir = filepath.Join(h, ".local", "state", "cirak", "node")
		} else {
			return nodePlan{}, true, "node.state_dir", "is not set and this user's home directory is not known"
		}
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return nodePlan{}, true, "node.state_dir", "must be an absolute, clean path"
	}
	return nodePlan{listen: listen, stateDir: dir}, true, "", ""
}

// checkNode is `cirak config check` for the node role: it returns true when the process is a node (or the role is wrong), and then none of the main form's checks run.
func checkNode(rep *report, env func(string) string, home func() (string, error)) bool {
	p, isNode, key, msg := nodePlanOf(env, inContainerFn(), home)
	if msg != "" {
		rep.refuse("%s: %s", key, msg)
		return true
	}
	if !isNode {
		return false
	}
	rep.ok("server.role: node (the page on %s, the state in %s; no Bridge, no console, no /mcp, no login, no sockets are opened)", p.listen, p.stateDir)
	return true
}

// runNodeServe is the start of a node: the page's listener first (a second start of the same address refuses and changes nothing), then the state, then the setup code in the log.
func runNodeServe(p nodePlan, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveNode(ctx, p, stderr, nil)
}

// serveNode runs until ctx ends; ready, when set, gets the address the page bound (a test dials it).
func serveNode(ctx context.Context, p nodePlan, stderr io.Writer, ready func(addr string)) int {
	ln, err := node.Listen(p.listen)
	if err != nil {
		fmt.Fprintf(stderr, "cirak node: %v\n", err)
		return 1
	}
	defer ln.Close()
	au, err := node.OpenAuth(p.stateDir, passauth.Options{Command: "cirak node code", Log: func(s string) { log.Print("cirak node: " + s) }})
	if err != nil {
		fmt.Fprintf(stderr, "cirak node: %v\n", err)
		return 1
	}
	srv, err := node.New(node.Config{Auth: au, Audit: func(s string) { log.Print(s) }})
	if err != nil {
		fmt.Fprintf(stderr, "cirak node: %v\n", err)
		return 1
	}
	code, err := srv.EnsureCode()
	if err != nil {
		fmt.Fprintf(stderr, "cirak node: %v\n", err)
		return 1
	}
	log.Printf("cirak node: the page is on http://%s", ln.Addr())
	if code == "" { // with no password the password service has already printed the setup code, once
		log.Print("cirak node: a password is set; `cirak node password reset` deletes it")
	}
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	if ready != nil {
		ready(ln.Addr().String())
	}
	done := make(chan error, 1)
	go func() { done <- hs.Serve(ln) }()
	select {
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
		return 0
	case err := <-done:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(stderr, "cirak node: %v\n", err)
			return 1
		}
		return 0
	}
}

// runNode is `cirak node code` and `cirak node password reset`: files only, as the same user; they ask the running node nothing, so a locked node is reset all the same.
func runNode(args []string, envOnly func(string) string, stdout, stderr io.Writer) int {
	ld, err := loadEffective(serveFlags{}, envOnly, uint32(os.Geteuid()), processHome)
	if err != nil {
		fmt.Fprintf(stderr, "cirak node: %v\n", err)
		return 1
	}
	p, isNode, key, msg := nodePlanOf(ld.res.Get, inContainerFn(), processHome)
	if msg != "" {
		fmt.Fprintf(stderr, "cirak node: %s: %s\n", key, msg)
		return 1
	}
	if !isNode {
		fmt.Fprintln(stderr, "cirak node: this is not a node (server.role is not node)")
		return 1
	}
	au, err := node.OpenAuth(p.stateDir, passauth.Options{Log: func(string) {}}) // the local commands print the code themselves
	if err != nil {
		fmt.Fprintf(stderr, "cirak node: %v\n", err)
		return 1
	}
	switch strings.Join(args, " ") {
	case "code":
		c, err := au.Code()
		if errors.Is(err, passauth.ErrAlreadySet) {
			fmt.Fprintln(stderr, "cirak node: no setup code is waiting: a password is set (cirak node password reset deletes it and makes a new code)")
			return 1
		}
		if errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintln(stderr, "cirak node: no setup code is waiting: start the node (it makes one), or `cirak node password reset`")
			return 1
		}
		if err != nil {
			fmt.Fprintf(stderr, "cirak node: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "Setup code: "+c)
		return 0
	case "password reset":
		c, err := au.Reset()
		if err != nil {
			fmt.Fprintf(stderr, "cirak node: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "The password is deleted and every session is ended. The machine's key, name and join stay.")
		fmt.Fprintln(stdout, "Setup code: "+c)
		return 0
	}
	fmt.Fprintln(stderr, "usage: cirak node code | cirak node password reset")
	return 2
}
