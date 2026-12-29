package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
)

func nodeEnv(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func noHome() (string, error) { return "", fmt.Errorf("no home") }

func TestNodePlanOfMainIsNotANodeWhateverElseIsSet(t *testing.T) {
	for _, m := range []map[string]string{{}, {envRole: "main"}, {envRole: "main", "CIRAK_AUTH_MODE": "oauth", "CIRAK_CONSOLE_LISTEN": "10.0.0.2:9443"}, {"CIRAK_NODE_LISTEN": "0.0.0.0:80"}} {
		if p, isNode, key, msg := nodePlanOf(nodeEnv(m), false, noHome); isNode || msg != "" || key != "" || p != (nodePlan{}) {
			t.Errorf("%v: %+v %v %q %q", m, p, isNode, key, msg)
		}
	}
	if _, _, key, msg := nodePlanOf(nodeEnv(map[string]string{envRole: "worker"}), false, noHome); key != "server.role" || msg == "" {
		t.Errorf("a bad role: %q %q", key, msg)
	}
}

func TestEveryKeyOfTheMainFormIsRefusedByTheStartInTheNodeRole(t *testing.T) {
	n := 0
	for _, k := range config.Keys {
		env := map[string]string{envRole: "node", envNodeStateDir: "/var/lib/n", k.Env: "x"}
		_, isNode, key, msg := nodePlanOf(nodeEnv(env), false, noHome)
		switch k.Path {
		case "server.role", "node.listen", "node.state_dir", "workspace.provider", "workspace.docker.host", "workspace.state_dir", "doctor.acknowledge":
			if k.Path == "node.listen" || k.Path == "server.role" {
				continue // "x" is no address and no role: their own checks
			}
			if msg != "" && strings.Contains(msg, "belongs to the main Cirak") {
				t.Errorf("%s (the node's own) was refused as the main form's", k.Path)
			}
		default:
			n++
			if !isNode || key != k.Path || !strings.Contains(msg, "belongs to the main Cirak") {
				t.Errorf("%s: %v %q %q", k.Path, isNode, key, msg)
			}
		}
	}
	if n < 100 {
		t.Errorf("only %d keys were tried", n)
	}
}

func TestNodePlanDefaultsAndRefusals(t *testing.T) {
	home := func() (string, error) { return "/home/u", nil }
	p, isNode, key, msg := nodePlanOf(nodeEnv(map[string]string{envRole: "node"}), false, home)
	if !isNode || msg != "" || p.listen != "127.0.0.1:8080" || p.stateDir != "/home/u/.local/state/cirak/node" {
		t.Errorf("defaults: %+v %q %q", p, key, msg)
	}
	p, _, _, msg = nodePlanOf(nodeEnv(map[string]string{envRole: "node", envNodeListen: "0.0.0.0:8080"}), true, home)
	if msg != "" || p.listen != "0.0.0.0:8080" || p.stateDir != "/var/lib/cirak-node" {
		t.Errorf("in a container: %+v %q", p, msg)
	}
	for name, m := range map[string]map[string]string{
		"a wide address outside a container": {envRole: "node", envNodeListen: "0.0.0.0:8080"},
		"a host name":                        {envRole: "node", envNodeListen: "localhost:8080"},
		"a relative state directory":         {envRole: "node", envNodeStateDir: "state"},
		"an unclean state directory":         {envRole: "node", envNodeStateDir: "/var/lib/x/../y"},
	} {
		if _, isNode, key, msg := nodePlanOf(nodeEnv(m), false, home); !isNode || msg == "" || key == "" {
			t.Errorf("%s accepted", name)
		}
	}
	if _, _, key, msg := nodePlanOf(nodeEnv(map[string]string{envRole: "node"}), false, noHome); key != "node.state_dir" || msg == "" {
		t.Errorf("no home: %q %q", key, msg)
	}
}

func nodeCheck(t *testing.T, env map[string]string) (string, int) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	var out bytes.Buffer
	rep := &report{out: &out}
	getenv := func(k string) string { return env[k] }
	var environ []string
	for k, v := range env {
		environ = append(environ, k+"="+v)
	}
	checkConfiguration(rep, serveFlags{}, getenv, environ, os.Geteuid(), false)
	return out.String(), rep.code()
}

func TestConfigCheckSaysTheNodeRoleAndRefusesAMainKey(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "n")
	out, code := nodeCheck(t, map[string]string{envRole: "node", envNodeStateDir: dir})
	if code != 0 || !strings.Contains(out, "server.role: node") || strings.Contains(out, "token:") || strings.Contains(out, "ingress") {
		t.Errorf("node: %d\n%s", code, out)
	}
	out, code = nodeCheck(t, map[string]string{envRole: "node", envNodeStateDir: dir, "CIRAK_CONSOLE_LISTEN": "10.0.0.2:9443"})
	if code == 0 || !strings.Contains(out, "console.listen") || !strings.Contains(out, "belongs to the main Cirak") {
		t.Errorf("a main key: %d\n%s", code, out)
	}
	if _, err := os.Lstat(dir); err == nil {
		t.Error("config check made the node's state directory")
	}
	// a main configuration is today's, byte for byte: the role main (set or not) changes no line of the check
	a, ca := nodeCheck(t, map[string]string{})
	b, cb := nodeCheck(t, map[string]string{envRole: "main"})
	if a != b || ca != cb || strings.Contains(a, "server.role") {
		t.Errorf("main with and without the role differ:\n%s\n---\n%s", a, b)
	}
}

func TestTheNodeServesItsPageAndPrintsTheSetupCodeAndNothingElse(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "n")
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	ctx, cancel := context.WithCancel(context.Background())
	addr := make(chan string, 1)
	done := make(chan int, 1)
	go func() {
		done <- serveNode(ctx, nodePlan{listen: "127.0.0.1:0", stateDir: dir}, io.Discard, func(a string) { addr <- a })
	}()
	a := <-addr
	get := func(host string) (int, string) {
		req, _ := http.NewRequest("GET", "http://"+a+"/", nil)
		req.Host = host
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if c, b := get("localhost:8080"); c != 200 || !strings.Contains(b, "Choose a password") {
		t.Errorf("the page: %d %s", c, b)
	}
	if c, _ := get("example.com"); c != 421 {
		t.Errorf("a Host of another name: %d", c)
	}
	m := regexp.MustCompile(`setup code: ([A-Z2-7]{4}(?: [A-Z2-7]{4}){4})`).FindStringSubmatch(logs.String())
	if m == nil {
		t.Fatalf("no setup code in the log:\n%s", logs.String())
	}
	if n := strings.Count(logs.String(), "setup code: "); n != 1 {
		t.Errorf("the code is in the log %d times, want once", n)
	}
	want, _ := os.ReadFile(filepath.Join(dir, "setup-code"))
	// D193: the file is the code on its first line and the time it ends (RFC 3339) on its second
	lines := strings.Split(strings.TrimSpace(string(want)), "\n")
	if len(lines) != 2 {
		t.Fatalf("the code file is not a code and an ending time: %q", want)
	}
	if end, err := time.Parse(time.RFC3339, lines[1]); err != nil || !end.After(time.Now()) {
		t.Errorf("the ending time: %v %v", end, err)
	}
	if m[1] != lines[0] {
		t.Errorf("the log's code is not the file's")
	}
	// a second start on the same address refuses and changes nothing
	if c := serveNode(context.Background(), nodePlan{listen: a, stateDir: dir}, io.Discard, nil); c == 0 {
		t.Error("a second start on the same address went on")
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "setup-code")); string(after) != string(want) {
		t.Error("a refused second start changed the code")
	}
	cancel()
	select {
	case c := <-done:
		if c != 0 {
			t.Errorf("exit %d", c)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the node did not stop")
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if e.Name() != "setup-code" {
			t.Errorf("unexpected file %s in the node's directory", e.Name())
		}
	}
}

func TestNodeCodeAndPasswordResetAreLocalFileCommands(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := filepath.Join(t.TempDir(), "n")
	env := nodeEnv(map[string]string{envRole: "node", envNodeStateDir: dir})
	var out, errb bytes.Buffer
	if c := runNode([]string{"code"}, env, &out, &errb); c != 1 {
		t.Errorf("code before any start: %d %s", c, errb.String())
	}
	if c := runNode([]string{"password", "reset"}, env, &out, &errb); c != 0 || !strings.Contains(out.String(), "Setup code: ") {
		t.Fatalf("reset: %d %s %s", c, out.String(), errb.String())
	}
	first := out.String()
	out.Reset()
	if c := runNode([]string{"code"}, env, &out, &errb); c != 0 || !strings.Contains(first, strings.TrimSpace(out.String())) {
		t.Errorf("code: %d %q vs %q", c, out.String(), first)
	}
	if c := runNode([]string{"bogus"}, env, &out, &errb); c != 2 {
		t.Errorf("bogus: %d", c)
	}
	if c := runNode([]string{"code"}, nodeEnv(map[string]string{}), &out, &errb); c != 1 {
		t.Errorf("not a node: %d", c)
	}
}
