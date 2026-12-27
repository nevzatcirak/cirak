// Command realclaude is the stand-in for Claude Code in the real-Docker test (REAL-DOCKER, #1931): a small static program the test builds and puts in the parts volume as
// bin/claude. It holds no secret and needs no login. It does what the rehearsal's stand-in does (wsrehearsal_test.go), but in the container's own terms: it is run by the real
// wrapper in a real container, so its cwd, CLAUDE_CONFIG_DIR and files are the container's, with no mapping.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// version is the Claude Code version the real-Docker rig pins (harness.claude.versions): the init of a container run is checked against it. The desk measured the REAL init
// with the CLI 2.1.333 (HOTFIX-RC23-INIT, #2006); the plugins below are that init's, the version here must stay the rig's pin or every run ends in IDENTITY_MISMATCH "version".
const version = "2.1.325"

// builtinPlugins is what the real CLI reports in init under "plugins": four builtin plugins, as objects. The stand-in used to report "plugins": [], which is why CI could not see
// the rc.22 refusal (IDENTITY_MISMATCH plugins=4) of every container run.
var builtinPlugins = []map[string]string{
	{"name": "cc-plugin-agents-md", "path": "builtin", "source": "cc-plugin-agents-md@builtin"},
	{"name": "cc-plugin-privacy", "path": "builtin", "source": "cc-plugin-privacy@builtin"},
	{"name": "cc-plugin-plugin-authoring", "path": "builtin", "source": "cc-plugin-plugin-authoring@builtin"},
	{"name": "cc-plugin-verbs", "path": "builtin", "source": "cc-plugin-verbs@builtin"},
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println(version + " (Claude Code stand-in)")
		return
	}
	if os.Getenv("REALCLAUDE_SERVER") != "" {
		server()
		return
	}
	os.Exit(run())
}

// server is the dev server a run leaves behind: it writes its port into server.port in its cwd and answers "alive" to whoever connects.
func server() {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		os.Exit(2)
	}
	_ = os.WriteFile("server.port", []byte(fmt.Sprint(l.Addr().(*net.TCPAddr).Port)), 0o644)
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		_, _ = c.Write([]byte("alive"))
		_ = c.Close()
	}
}

func encode(p string) string {
	b := []byte(p)
	for i, c := range b {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			b[i] = '-'
		}
	}
	return string(b)
}

func has(l []string, s string) bool {
	for _, v := range l {
		if v == s {
			return true
		}
	}
	return false
}

func run() int {
	in, _ := io.ReadAll(os.Stdin)
	prompt := strings.TrimSpace(string(in))
	cfg := os.Getenv("CLAUDE_CONFIG_DIR")
	cwd, _ := os.Getwd()
	uuid, host := "", ""
	mode, tools := "dontAsk", []string{}
	creating := false
	for i, a := range os.Args {
		switch {
		case a == "--permission-mode" && i+1 < len(os.Args):
			mode = os.Args[i+1]
		case a == "--tools" && i+1 < len(os.Args) && os.Args[i+1] != "":
			tools = strings.Split(os.Args[i+1], ",")
		case a == "--session-id" && i+1 < len(os.Args):
			creating = true
			uuid = os.Args[i+1]
			host = filepath.Join(cfg, "projects", encode(cwd), uuid+".jsonl")
		case a == "--resume" && i+1 < len(os.Args) && strings.HasPrefix(os.Args[i+1], cfg+"/projects/"):
			host = os.Args[i+1]
			uuid = strings.TrimSuffix(filepath.Base(host), ".jsonl")
		}
	}
	out := func(v map[string]any) {
		b, _ := json.Marshal(v)
		_, _ = os.Stdout.Write(append(b, '\n'))
	}
	if host == "" || uuid == "" || cfg == "" {
		out(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true, "num_turns": 0})
		return 3
	}
	if err := os.MkdirAll(filepath.Dir(host), 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "realclaude: the transcript directory:", err)
		return 2
	}
	earlier := 0
	if b, err := os.ReadFile(host); err == nil {
		earlier = strings.Count(string(b), `"type":"user"`)
	}
	if creating {
		out(map[string]any{"type": "system", "subtype": "ui_invalidate"}) // a create prints this BEFORE init (the real CLI does)
	}
	out(map[string]any{"type": "system", "subtype": "init", "session_id": uuid, "cwd": cwd, "permissionMode": mode, "apiKeySource": "none",
		"claude_code_version": version, "tools": tools, "mcp_servers": []string{}, "plugins": builtinPlugins})
	out(map[string]any{"type": "rate_limit_event", "rate_limit_info": map[string]any{"status": "allowed", "resetsAt": 1770000000}}) // both a create and a resume print one
	if prompt == "hang" {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		select {
		case <-sig:
			out(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true, "terminal_reason": "aborted_tools", "num_turns": earlier + 1, "session_id": uuid})
			return 0
		case <-time.After(40 * time.Second):
		}
	}
	reply := fmt.Sprintf("seen %d earlier turn(s) in %s", earlier, cwd)
	work := mode == "bypassPermissions" && has(tools, "Bash") && has(tools, "Write") // D153: the work run's permission mode
	sh := func(script string) ([]byte, error) {
		c := exec.Command("/bin/sh", "-c", script)
		c.Dir = cwd
		c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1") // GIT_CONFIG_GLOBAL is the workspace's own (D133), as the container pins it
		return c.CombinedOutput()
	}
	switch {
	case prompt == "write a file and run a command" && work:
		wrote := os.WriteFile(filepath.Join(cwd, "made.txt"), []byte("written by the run\n"), 0o644) == nil
		_, rerr := sh("echo ran > ran.txt")
		reply = fmt.Sprintf("%s; wrote=%v ran=%v", reply, wrote, rerr == nil)
	case prompt == "start a server" && work:
		// the dev server is not a Claude: it runs from a copy of this program under another name, as a real server (node, go run) is another program than the CLI
		self, _ := os.Executable()
		bin, rerr := os.ReadFile(self)
		copyPath := filepath.Join(cwd, ".devserver")
		werr := os.WriteFile(copyPath, bin, 0o755)
		srv := exec.Command(copyPath)
		srv.Dir, srv.Env = cwd, append(os.Environ(), "REALCLAUDE_SERVER=1")
		ok := rerr == nil && werr == nil && srv.Start() == nil
		for i := 0; ok && i < 200; i++ {
			if _, err := os.Stat(filepath.Join(cwd, "server.port")); err == nil {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		reply = fmt.Sprintf("%s; server started=%v", reply, ok)
	case prompt == "reach the server":
		reply += "; no server"
		if b, err := os.ReadFile(filepath.Join(cwd, "server.port")); err == nil {
			if c, err := net.DialTimeout("tcp", "127.0.0.1:"+strings.TrimSpace(string(b)), time.Second); err == nil {
				_ = c.SetDeadline(time.Now().Add(time.Second))
				buf := make([]byte, 16)
				n, _ := c.Read(buf)
				_ = c.Close()
				reply = fmt.Sprintf("%s; server says %s", strings.TrimSuffix(reply, "; no server"), strings.TrimSpace(string(buf[:n])))
			}
		}
	case prompt == "download a module" || prompt == "use the module":
		f := filepath.Join(os.Getenv("GOMODCACHE"), "example.com", "m@v1.0.0", "go.mod")
		if prompt == "download a module" && work {
			ok := os.MkdirAll(filepath.Dir(f), 0o770) == nil && os.WriteFile(f, []byte("module example.com/m\n"), 0o660) == nil
			reply = fmt.Sprintf("%s; downloaded=%v", reply, ok)
		} else if b, err := os.ReadFile(f); err == nil && strings.Contains(string(b), "example.com/m") && os.Getenv("GOMODCACHE") != "" {
			reply += "; found=true"
		} else {
			reply += "; found=false"
		}
	case strings.HasPrefix(prompt, "git ") && work:
		// D133 (HOTFIX-GIT): plain git as the container user in the Bridge-owned tree, no -c safe.directory, no -c user.*: the workspace's own global configuration must make it work
		rc := func(script string) string {
			if _, e := sh(script); e != nil {
				return "FAIL"
			}
			return "ok"
		}
		out := func(script string) string { o, _ := sh(script); return strings.TrimSpace(string(o)) }
		change := func() {
			if f, e := os.OpenFile(filepath.Join(cwd, "README.md"), os.O_APPEND|os.O_WRONLY, 0); e == nil {
				_, _ = f.WriteString("changed by the run\n")
				_ = f.Close()
			}
		}
		switch prompt {
		case "git first":
			st := rc("git status --porcelain")
			lg := rc("git log -1 --format=%s")
			change()
			ad := rc("git add -A")
			cm := rc("git commit -q -m 'a change by the run'")
			au := out("git log -1 --format=%ae")
			sw := rc("git switch -c agent-branch")
			reply = fmt.Sprintf("%s; git status=%s log=%s add=%s commit=%s author=%s switch=%s branch=%s cfg=%s", reply, st, lg, ad, cm, au, sw, out("git rev-parse --abbrev-ref HEAD"), os.Getenv("GIT_CONFIG_GLOBAL"))
		case "git again":
			change()
			cm := rc("git commit -q -am 'a second change after the restart'")
			reply = fmt.Sprintf("%s; git commit=%s branch=%s log=%s", reply, cm, out("git rev-parse --abbrev-ref HEAD"), strings.ReplaceAll(out("git log -2 --format=%s"), "\n", " | "))
		case "git own author":
			_ = rc("git config user.name 'Repo Owner' && git config user.email owner@example.invalid")
			change()
			cm := rc("git commit -q -am 'a change under the repository author'")
			reply = fmt.Sprintf("%s; git commit=%s author=%s", reply, cm, out("git log -1 --format=%ae"))
		}
	case prompt == "run from tmp" && work:
		// D127 item 2 under the real daemon: a program copied into /tmp runs (the tmpfs is not noexec)
		src, rerr := os.ReadFile("/bin/busybox")
		ok := rerr == nil && os.WriteFile("/tmp/busybox", src, 0o755) == nil
		if ok {
			_, e := sh("/tmp/busybox true") // busybox must keep its own name to find its applet
			ok = e == nil
		}
		reply += "; tmprun=" + map[bool]string{true: "ok", false: "FAIL"}[ok]
	case prompt == "last commit":
		o, _ := sh("git log -1 --format=%s")
		reply += "; last commit: " + strings.TrimSpace(string(o))
	case prompt == "make a read-only module cache":
		d := filepath.Join(os.Getenv("GOMODCACHE"), "ro.example", "m@v1.0.0", "sub")
		ok := os.MkdirAll(d, 0o755) == nil && os.WriteFile(filepath.Join(d, "x.go"), []byte("package x\n"), 0o444) == nil
		for _, q := range []string{d, filepath.Dir(d), filepath.Dir(filepath.Dir(d))} {
			ok = os.Chmod(q, 0o555) == nil && ok // Go's own module cache shape: a 0555 directory its owner cannot even empty
		}
		reply += fmt.Sprintf("; readonly cache=%v", ok)
	case prompt == "what files are here":
		names := ""
		if es, err := os.ReadDir(cwd); err == nil {
			for _, e := range es {
				names += e.Name() + " "
			}
		}
		reply += "; files: " + names
	case prompt == "which mode":
		reply += "; mode=" + mode // WALK-24: the permission mode the run's argv asked for, as the CLI would report it in its init event
	case prompt == "orphan and kill":
		// LIVE-4 (task #2119): what a Bash tool does when a command leaves a background child and the tool kills it: the child is in a session of its own, its parent is gone, so it is adopted
		// by the nearest subreaper (the wrapper of this run, not PID 1), and it is killed while this run goes on. It must be gone, not a zombie until the run ends.
		c := exec.Command("sh", "-c", "(sleep 300 & echo $! > /tmp/orphan.pid)")
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		_ = c.Run()
		pb, _ := os.ReadFile("/tmp/orphan.pid")
		pid := strings.TrimSpace(string(pb))
		state := "unknown"
		if n, e := strconv.Atoi(pid); e == nil {
			_ = syscall.Kill(n, syscall.SIGKILL)
			time.Sleep(1500 * time.Millisecond)
			if st, e := os.ReadFile("/proc/" + pid + "/stat"); e != nil {
				state = "gone"
			} else if i := strings.LastIndexByte(string(st), ')'); i >= 0 && i+2 < len(st) {
				state = "present-" + string(st[i+2])
			} else {
				state = "present"
			}
		}
		reply += "; orphan=" + state
	case strings.HasPrefix(prompt, "read "):
		b, err := os.ReadFile(filepath.Join(cwd, filepath.Clean("/"+strings.TrimPrefix(prompt, "read "))))
		if err != nil {
			reply += "; no such file"
		} else {
			reply += "; file says: " + strings.TrimSpace(string(b))
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	f, err := os.OpenFile(host, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, "realclaude: the transcript:", err)
		return 2
	}
	rec := func(role, text string) {
		b, _ := json.Marshal(map[string]any{"type": role, "sessionId": uuid, "cwd": cwd, "timestamp": now, "message": map[string]any{"role": role, "content": text}})
		_, _ = f.Write(append(b, '\n'))
	}
	rec("user", prompt)
	rec("assistant", reply)
	_ = f.Close()
	out(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []map[string]any{{"type": "text", "text": reply}}}})
	out(map[string]any{"type": "result", "subtype": "success", "is_error": false, "num_turns": earlier + 1, "result": reply, "session_id": uuid,
		"terminal_reason": "completed", "total_cost_usd": 0.001, "permission_denials": []string{}})
	return 0
}
