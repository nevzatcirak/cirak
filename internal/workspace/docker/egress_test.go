package docker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// EGRESS-CLAUDE (task #1700, D106): the proxy follows the harness that calls a model, Claude or OpenCode, not OpenCode alone.

func tplJSON(harnesses, egress string) string {
	e := ""
	if egress != "" {
		e = `,"egress":[` + egress + `]`
	}
	return `"image":"` + image + `","harnesses":[` + harnesses + `],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20` + e
}

func egressTemplates(t *testing.T) *workspace.Templates {
	t.Helper()
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{` +
		`"claude-only":{` + tplJSON(`"claudecode"`, "") + `},` +
		`"claude-go":{` + tplJSON(`"claudecode"`, `"proxy.golang.org","api.anthropic.com"`) + `},` +
		`"both":{` + tplJSON(`"claudecode","opencode"`, `"github.com"`) + `},` +
		`"oc-only":{` + tplJSON(`"opencode"`, `"example.org"`) + `}}}`))
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

// newEgressRig is a rig with only the neutral key: Config.Egress, no OpenCode at all (a Claude-only operator).
func newEgressRig(t *testing.T, mod func(*Config)) (*rig, *ocFS) {
	t.Helper()
	var o *ocFS
	r := newRig(t, func(c *Config) {
		o = &ocFS{f: c.FS.(*fakeFS), data: map[string][]byte{}}
		c.Templates = egressTemplates(t)
		c.Egress = &EgressConfig{ProxyImage: proxyImage}
		if mod != nil {
			mod(c)
		}
	})
	return r, o
}

func ordered(r *rig, method, suffix string) []string {
	var out []string
	for _, q := range r.d.Requests() {
		if q.Method == method && strings.HasSuffix(q.Path, suffix) {
			out = append(out, strings.TrimPrefix(strings.TrimSuffix(q.Path, suffix), "/"+APIVersion+"/containers/"))
		}
	}
	return out
}

func specOf(tpl string) workspace.Spec {
	return workspace.Spec{ID: wsA, Root: "/srv/work/proj", Template: tpl}
}

func TestAClaudeOnlyTemplateGetsTheProxyItsTwoNetworksAndTheFixedHosts(t *testing.T) {
	r, o := newEgressRig(t, nil)
	if _, err := r.p.Create(context.Background(), specOf("claude-only")); err != nil {
		t.Fatal(err)
	}
	px, ws := "cirak-px-"+string(wsA), "cirak-ws-"+string(wsA)
	if r.d.Containers[px] == nil || r.d.Containers[ws] == nil {
		t.Fatalf("containers %v", r.d.Containers)
	}
	if r.d.Containers[px].Image != proxyImage || r.d.Containers[px].Labels["cirak.role"] != "egress-proxy" {
		t.Fatalf("proxy %+v", r.d.Containers[px])
	}
	if in, ok := r.d.Networks["cirak-ws-"+string(wsA)]["Internal"].(bool); !ok || !in {
		t.Fatalf("the workspace network is internal: %v", r.d.Networks)
	}
	if in, ok := r.d.Networks["cirak-eg-"+string(wsA)]["Internal"].(bool); !ok || in {
		t.Fatalf("the egress network is not internal: %v", r.d.Networks)
	}
	if got := strings.Join(r.d.Connected["cirak-eg-"+string(wsA)], ","); got != px {
		t.Fatalf("the egress network holds %q, want only the proxy", got)
	}
	conf := proxyAllowOf(t, r.d.Containers[px].Body)
	// a template that states no egress has ADR-035 Q8's default list; the fixed hosts come first
	if conf != ProxyAllow([]string{"api.anthropic.com", "platform.claude.com", "github.com", "api.github.com", "codeload.github.com", "proxy.golang.org", "sum.golang.org"}) {
		t.Fatalf("the proxy allow list %q", conf)
	}
	// the harness container's environment names the proxy, in both spellings; it holds nothing else
	env := strings.Join(bodyEnv(t, r.d.Containers[ws].Body), " ")
	p := "http://" + px + ":3128"
	if !strings.Contains(env, "HTTPS_PROXY="+p) || !strings.Contains(env, "https_proxy="+p) {
		t.Fatalf("env %q", env)
	}
	// no OpenCode part: no password file, no forwarder, no secret mount, no `serve` command
	if _, ok := o.data[state+"/"+string(wsA)+"/opencode.password"]; ok {
		t.Fatal("an OpenCode password for a Claude-only template")
	}
	raw, _ := json.Marshal(r.d.Containers[ws].Body)
	if strings.Contains(string(raw), "opencode") {
		t.Fatalf("OpenCode in a Claude-only container: %s", raw)
	}
}

// proxyAllowOf is the allow list a proxy container was made with: its environment entry, and the only place it is (review P1-1: no file the proxy must read).
func proxyAllowOf(t *testing.T, body map[string]any) string {
	t.Helper()
	n, v := 0, ""
	for _, e := range bodyEnv(t, body) {
		if strings.HasPrefix(e, ProxyAllowEnv+"=") {
			n, v = n+1, e
		}
	}
	if n != 1 {
		t.Fatalf("%d allow-list entries in the proxy environment", n)
	}
	return v
}

func bodyEnv(t *testing.T, body map[string]any) []string {
	t.Helper()
	var out []string
	if e, ok := body["Env"].([]any); ok {
		for _, v := range e {
			out = append(out, v.(string))
		}
	}
	return out
}

func TestTheFixedHostsComeFirstThenTheTemplatesOwnEachNameOnce(t *testing.T) {
	r, o := newEgressRig(t, nil)
	if _, err := r.p.Create(context.Background(), specOf("claude-go")); err != nil {
		t.Fatal(err)
	}
	want := ProxyAllow([]string{"api.anthropic.com", "platform.claude.com", "proxy.golang.org"}) // api.anthropic.com is in the template too: once
	if got := proxyAllowOf(t, r.d.Containers["cirak-px-"+string(wsA)].Body); got != want {
		t.Fatalf("allow list %q, want %q", got, want)
	}
	_ = o
	// a template without the Claude harness gets its own list and none of the fixed hosts
	r2, o2 := newEgressRig(t, nil)
	if _, err := r2.p.Create(context.Background(), specOf("oc-only")); err != nil {
		t.Fatal(err)
	}
	_ = o2
	if got := proxyAllowOf(t, r2.d.Containers["cirak-px-"+string(wsA)].Body); got != ProxyAllow([]string{"example.org"}) {
		t.Fatalf("an OpenCode-only template: %q", got)
	}
}

func TestWithoutAProxyConfiguredNothingIsBuiltForAClaudeTemplateExactlyAsBefore(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Templates = egressTemplates(t) })
	if _, err := r.p.Create(context.Background(), specOf("claude-only")); err != nil {
		t.Fatal(err)
	}
	if r.d.Containers["cirak-px-"+string(wsA)] != nil {
		t.Fatal("a proxy without a proxy image")
	}
}

func TestATemplateWithBothHarnessesHasOneProxyAndOpenCodeKeepsItsOwnParts(t *testing.T) {
	var or *ocRig
	or = newOCRig(t, func(c *Config, oc *OpenCodeConfig) { c.Templates = egressTemplates(t) })
	if _, err := or.p.Create(context.Background(), specOf("both")); err != nil {
		t.Fatal(err)
	}
	n := 0
	for name := range or.d.Containers {
		if strings.HasPrefix(name, "cirak-px-") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d proxies", n)
	}
	if conf := proxyAllowOf(t, or.d.Containers["cirak-px-"+string(wsA)].Body); conf != ProxyAllow([]string{"api.anthropic.com", "platform.claude.com", "github.com"}) {
		t.Fatalf("allow list %q", conf)
	}
	if _, ok := or.o.data[or.wsDir(wsA)+"/opencode.password"]; !ok {
		t.Fatal("no OpenCode password for a template that has OpenCode")
	}
	env := strings.Join(bodyEnv(t, or.d.Containers["cirak-ws-"+string(wsA)].Body), " ")
	nProxy := 0
	for _, kv := range strings.Fields(env) {
		if strings.HasPrefix(kv, "HTTPS_PROXY=") {
			nProxy++
		}
	}
	if nProxy != 1 {
		t.Fatalf("env %q", env)
	}
	raw, _ := json.Marshal(or.d.Containers["cirak-ws-"+string(wsA)].Body)
	if !strings.Contains(string(raw), "serve") {
		t.Fatalf("OpenCode's command is gone: %s", raw)
	}
}

func TestTheOlderPlaceOfTheImageIsStillReadAndTwoDifferentImagesAreRefused(t *testing.T) {
	// OpenCode.ProxyImage alone: a Claude-only template gets the proxy from it
	or := newOCRig(t, func(c *Config, _ *OpenCodeConfig) { c.Templates = egressTemplates(t) })
	if _, err := or.p.Create(context.Background(), specOf("claude-only")); err != nil {
		t.Fatal(err)
	}
	if c := or.d.Containers["cirak-px-"+string(wsA)]; c == nil || c.Image != proxyImage {
		t.Fatalf("proxy %+v", c)
	}
	// Egress alone, with an OpenCode that names no image: the neutral image serves both
	r, _ := newEgressRig(t, nil)
	if _, err := New(Config{Socket: r.p.cfg.Socket, BridgeID: bridg, StateDir: state, BridgeUID: 1000, Templates: r.p.cfg.Templates, Registry: r.p.cfg.Registry, FS: r.p.cfg.FS, Peer: r.p.cfg.Peer, MaxWorkspaces: 8,
		Egress: &EgressConfig{ProxyImage: proxyImage}, OpenCode: &OpenCodeConfig{Rand: &seqReader{}, ExecRelay: true}}); err != nil {
		t.Fatalf("one neutral image for both: %v", err)
	}
	other := "registry.example/other@sha256:" + strings.Repeat("a", 64)
	_, err := New(Config{Socket: r.p.cfg.Socket, BridgeID: bridg, StateDir: state, BridgeUID: 1000, Templates: r.p.cfg.Templates, Registry: r.p.cfg.Registry, FS: r.p.cfg.FS, Peer: r.p.cfg.Peer, MaxWorkspaces: 8,
		Egress: &EgressConfig{ProxyImage: proxyImage}, OpenCode: &OpenCodeConfig{Rand: &seqReader{}, ProxyImage: other}})
	if err == nil {
		t.Fatal("two proxy images were accepted")
	}
	for _, bad := range []string{"", "registry.example/p:latest", "registry.example/p@sha256:abc", "P@sha256:" + strings.Repeat("a", 64)} {
		if _, err := New(Config{Socket: r.p.cfg.Socket, BridgeID: bridg, StateDir: state, BridgeUID: 1000, Templates: r.p.cfg.Templates, Registry: r.p.cfg.Registry, FS: r.p.cfg.FS, Peer: r.p.cfg.Peer, MaxWorkspaces: 8,
			Egress: &EgressConfig{ProxyImage: bad}}); err == nil {
			t.Errorf("proxy image %q accepted (it must be pinned by digest)", bad)
		}
	}
}

func TestAnInvalidHostInTheTemplateEgressRefusesTheCreateBeforeAnyContainer(t *testing.T) {
	// a template is validated when it is loaded, so the provider's own check is the second line: a Templates value built behind the parser
	ts := egressTemplates(t)
	tpl, _ := ts.Lookup("claude-go")
	for _, bad := range []string{"*.golang.org", "10.0.0.1", "a.example/x", "UPPER.example", "evil.example:443", ""} {
		tpl.Egress = []string{bad}
		r, o := newEgressRig(t, nil)
		_, err := r.p.proxyHosts(tpl, nil)
		if err == nil {
			t.Fatalf("%q was accepted", bad)
		}
		wantErr(t, err, workspace.CodeInvalid, workspace.ReasonInvalidSpec)
		if len(o.writes) != 0 {
			t.Fatalf("%q: a file was written", bad)
		}
	}
}

func TestStartStartsTheProxyFirstForAClaudeOnlyTemplateAndStopEndsItLast(t *testing.T) {
	r, _ := newEgressRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, specOf("claude-only")); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if got := ordered(r, "POST", "/start"); len(got) != 2 || got[0] != "cirak-px-"+string(wsA) || got[1] != "cirak-ws-"+string(wsA) {
		t.Fatalf("start order %v", got)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if got := ordered(r, "POST", "/stop"); len(got) != 2 || got[0] != "cirak-ws-"+string(wsA) || got[1] != "cirak-px-"+string(wsA) {
		t.Fatalf("stop order %v", got)
	}
}

func TestTheOrphanReportListsAClaudeWorkspacesProxyToo(t *testing.T) {
	r, _ := newEgressRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, specOf("claude-only")); err != nil {
		t.Fatal(err)
	}
	r.d.PlantProxy("cirak-px-"+string(wsB), string(wsB), bridg, "running")
	got, err := r.p.List(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	var orphans int
	for _, w := range got {
		if w.Orphaned && string(w.ID) == "cirak-px-"+string(wsB) {
			orphans++
		}
	}
	if orphans != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestDeleteRemovesAClaudeWorkspacesProxyAndItsEgressNetwork(t *testing.T) {
	// the rig creates its `go-worker`; here that template is Claude-only
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{"go-worker":{` + tplJSON(`"claudecode"`, "") + `}}}`))
	if err != nil {
		t.Fatal(err)
	}
	d := newDelRigWith(t, true, 0, func(c *Config) { c.Templates = ts })
	if d.d.Containers["cirak-px-"+string(wsA)] == nil {
		t.Fatal("the Claude-only workspace has no proxy")
	}
	before := len(d.d.Requests())
	if err := d.p.Delete(context.Background(), wsA, d.rcpt); err != nil {
		t.Fatal(err)
	}
	var dels []string
	for _, q := range d.d.Requests()[before:] {
		if q.Method == "DELETE" {
			dels = append(dels, strings.TrimPrefix(q.Path, "/"+APIVersion))
		}
	}
	want := "/containers/cirak-px-" + string(wsA) + " /containers/cirak-ws-" + string(wsA) + " /networks/cirak-eg-" + string(wsA) + " /networks/cirak-ws-" + string(wsA)
	if strings.Join(dels, " ") != want {
		t.Fatalf("deletes %v", dels)
	}
	if d.d.Containers["cirak-px-"+string(wsA)] != nil || d.d.Networks["cirak-eg-"+string(wsA)] != nil {
		t.Fatal("the proxy or its network is left")
	}
}

// ---- the run: the environment of an exec names the proxy, only the provider sets it, and a proxy that is gone refuses the run ----

func newEgressExecRig(t *testing.T, egress bool) *execRig {
	t.Helper()
	return newExecRig(t, func(c *Config) {
		if egress {
			c.Egress = &EgressConfig{ProxyImage: proxyImage}
		}
	})
}

func execEnv(b map[string]any) []string {
	var out []string
	if e, ok := b["Env"].([]any); ok {
		for _, v := range e {
			out = append(out, v.(string))
		}
	}
	return out
}

func TestARunInAProxiedWorkspaceCarriesTheProxyInItsEnvironmentAndNeverInItsArguments(t *testing.T) {
	r := newEgressExecRig(t, true)
	b, err := r.runOnce(t, r.hostSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	env := strings.Join(execEnv(b), "\n")
	p := "http://cirak-px-" + string(wsA) + ":3128"
	if !strings.Contains(env, "HTTPS_PROXY="+p+"\n") && !strings.HasSuffix(env, "HTTPS_PROXY="+p) || !strings.Contains(env, "https_proxy="+p) {
		t.Fatalf("env %q", env)
	}
	if strings.Contains(strings.Join(strs(b["Cmd"]), " "), "3128") || strings.Contains(strings.Join(strs(b["Cmd"]), " "), "cirak-px") {
		t.Fatalf("the proxy is in the arguments: %v", b["Cmd"])
	}
	// the traffic switches stay off: the run's closed environment is unchanged by the proxy
	for _, want := range []string{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1"} {
		if !strings.Contains(env, want) {
			t.Errorf("%s is gone from %q", want, env)
		}
	}
}

func TestAWorkspaceWithoutAProxyHasNoProxyVariableInItsRun(t *testing.T) {
	r := newEgressExecRig(t, false)
	b, err := r.runOnce(t, r.hostSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	if env := strings.ToLower(strings.Join(execEnv(b), "\n")); strings.Contains(env, "proxy") {
		t.Fatalf("env %q", env)
	}
}

// A variable named like the proxy's, set by the caller (the Bridge's own environment, a Spec), is the caller's and is refused or dropped like any unknown name, never passed on:
// the only proxy in a run is the one the provider names.
func TestAProxyVariableFromTheSpecIsNeverPassedOn(t *testing.T) {
	r := newEgressExecRig(t, true)
	for _, kv := range []string{"HTTPS_PROXY=http://evil.example:8080", "https_proxy=http://evil.example:8080", "HTTP_PROXY=http://evil.example:8080", "ALL_PROXY=socks5://evil.example:1080", "NO_PROXY=api.anthropic.com"} {
		c, err := r.spawner(t).Start(r.spec(kv))
		if err == nil {
			_ = c.CloseStdin()
			waitExit(t, c, 20*time.Second)
		}
		for _, b := range r.execBodies() {
			if strings.Contains(strings.Join(execEnv(b), "\n"), "evil.example") {
				t.Fatalf("%s reached an exec: %v", kv, execEnv(b))
			}
		}
	}
}

func TestAProxyThatIsGoneOrStoppedRefusesTheRunBeforeAnyExecExists(t *testing.T) {
	for _, how := range []string{"gone", "stopped"} {
		r := newEgressExecRig(t, true)
		before := len(r.execBodies())
		if how == "gone" {
			_ = r.d.SrvDelete("cirak-px-" + string(wsA))
		} else {
			r.d.SetState("cirak-px-"+string(wsA), "exited")
		}
		_, err := r.p.ClaudeSpawner(wsA)
		if err == nil {
			sp := r.spawner(t)
			_, err = sp.Start(r.spec())
		}
		if err == nil {
			t.Fatalf("%s: a run was started with no proxy", how)
		}
		wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
		if n := len(r.execBodies()); n != before {
			t.Fatalf("%s: %d execs were created", how, n-before)
		}
	}
}

func TestARestartOfTheBridgeFindsTheProxyAndRunsAgain(t *testing.T) {
	r := newEgressExecRig(t, true)
	p2, err := New(r.p.cfg) // a new provider over the same daemon and records: the Bridge restarted
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p2.ClaudeSpawner(wsA); err != nil {
		t.Fatalf("after a restart: %v", err)
	}
	if err := p2.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if err := p2.Start(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, n := range ordered(r.rig, "POST", "/start") {
		if strings.HasPrefix(n, "cirak-") {
			got = append(got, n)
		}
	}
	if len(got) < 4 || got[len(got)-2] != "cirak-px-"+string(wsA) || got[len(got)-1] != "cirak-ws-"+string(wsA) {
		t.Fatalf("start order after the restart: %v", got)
	}
}

// Canary: the proxy of a Claude workspace holds the allow list and nothing else: no environment, one read-only mount of that list, no password, no token, no host path but the list's.
func TestTheProxyOfAClaudeWorkspaceHoldsTheListAndNoSecret(t *testing.T) {
	r, o := newEgressRig(t, nil)
	if _, err := r.p.Create(context.Background(), specOf("claude-only")); err != nil {
		t.Fatal(err)
	}
	body := r.d.Containers["cirak-px-"+string(wsA)].Body
	if env := bodyEnv(t, body); len(env) != 1 || !strings.HasPrefix(env[0], ProxyAllowEnv+"=") {
		t.Fatalf("the proxy's environment is the allow list and nothing else: %v", env)
	}
	nb := map[string]any{}
	for k, v := range body {
		if k != "Env" { // the allow list names platform.claude.com on purpose; what else the body says is checked
			nb[k] = v
		}
	}
	raw, _ := json.Marshal(nb)
	for _, bad := range []string{"password", "token", "CLAUDE", "secret", "/home/", "docker.sock", "Privileged"} {
		if strings.Contains(strings.ToLower(string(raw)), strings.ToLower(bad)) {
			t.Errorf("the proxy body mentions %q: %s", bad, raw)
		}
	}
	// P1-1: no file, no mount: the proxy reads nothing from the host
	if strings.Contains(string(raw), `"Mounts"`) && strings.Contains(string(raw), `"bind"`) || strings.Contains(string(raw), "proxy.conf") {
		t.Errorf("the proxy has a mount or names a file: %s", raw)
	}
	for p, b := range o.data {
		if strings.Contains(string(b), "sk-ant") || strings.Contains(p, "token") {
			t.Errorf("%s holds a secret", p)
		}
	}
}

// ---- EGRESS-CLAUDE review (task #1721, D106): the mechanism, the log, and a proxy found by its container ----

// P1-1: the allow list is not a file. Nothing the Bridge writes is read by the proxy (a 0600 file of the Bridge's uid is not readable by the proxy's own uid), so the Create writes no
// file for it, mounts nothing into it, and the list is exactly its environment entry.
func TestTheProxyReadsNoFileOfTheBridgesAndTheCreateWritesNone(t *testing.T) {
	r, o := newEgressRig(t, nil)
	if _, err := r.p.Create(context.Background(), specOf("claude-only")); err != nil {
		t.Fatal(err)
	}
	if len(o.writes) != 0 {
		t.Fatalf("files written for a Claude-only workspace: %v", o.writes)
	}
	for path := range o.data {
		if strings.Contains(path, "proxy") {
			t.Fatalf("a proxy file: %s", path)
		}
	}
	body := r.d.Containers["cirak-px-"+string(wsA)].Body
	if ms, _ := body["HostConfig"].(map[string]any)["Mounts"].([]any); len(ms) != 0 {
		t.Fatalf("the proxy has mounts: %v", ms)
	}
	if got := proxyAllowOf(t, body); !strings.HasPrefix(got, ProxyAllowEnv+"=api.anthropic.com,platform.claude.com") {
		t.Fatalf("allow list %q", got)
	}
}

// P2-1: the log of the proxy is bounded.
func TestTheProxysLogIsBounded(t *testing.T) {
	b := BuildProxyBody(wsA, bridg, proxyImage, "65532:65532", []string{"api.anthropic.com"})
	raw, _ := json.Marshal(b)
	if !strings.Contains(string(raw), `"LogConfig":{"Type":"json-file","Config":{"max-file":"3","max-size":"1m"}}`) {
		t.Fatalf("no log limit: %s", raw)
	}
}

// P2-2: whether a workspace has a proxy is a fact about its container. Removing the key, or a template without a model harness, does not orphan a running proxy: Start starts it,
// Stop stops it, Delete removes it and its egress network.
func TestAProxyIsFoundByItsContainerWhenTheKeyOrTheTemplateChanges(t *testing.T) {
	for _, how := range []string{"key removed", "template without a model harness"} {
		r, _ := newEgressRig(t, nil)
		ctx := context.Background()
		if _, err := r.p.Create(ctx, specOf("claude-only")); err != nil {
			t.Fatal(err)
		}
		if how == "key removed" {
			r.p.cfg.Egress = nil
		} else {
			ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{"claude-only":{` + tplJSON(`"opencode"`, "") + `}}}`))
			if err != nil {
				t.Fatal(err)
			}
			r.p.cfg.Templates = ts
			r.p.cfg.OpenCode = nil
		}
		if err := r.p.Start(ctx, wsA); err != nil {
			t.Fatalf("%s: Start %v", how, err)
		}
		if got := ordered(r, "POST", "/start"); len(got) != 2 || got[0] != "cirak-px-"+string(wsA) {
			t.Fatalf("%s: the proxy was not started first: %v", how, got)
		}
		if err := r.p.Stop(ctx, wsA); err != nil {
			t.Fatalf("%s: Stop %v", how, err)
		}
		if got := ordered(r, "POST", "/stop"); len(got) != 2 || got[1] != "cirak-px-"+string(wsA) {
			t.Fatalf("%s: the proxy was not stopped: %v", how, got)
		}
	}
	// Delete: the same, with the delete rig
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{"go-worker":{` + tplJSON(`"claudecode"`, "") + `}}}`))
	if err != nil {
		t.Fatal(err)
	}
	d := newDelRigWith(t, true, 0, func(c *Config) { c.Templates = ts })
	d.p.cfg.Egress = nil // the key was removed while the workspace lives
	if err := d.p.Delete(context.Background(), wsA, d.rcpt); err != nil {
		t.Fatalf("Delete with the key removed: %v", err)
	}
	if d.d.Containers["cirak-px-"+string(wsA)] != nil || d.d.Networks["cirak-eg-"+string(wsA)] != nil || d.d.Networks["cirak-ws-"+string(wsA)] != nil {
		t.Fatal("the proxy or a network is left")
	}
}

// B P3-4 / D106: a Claude workspace made before the proxy existed has none. With the key set, Start, Stop and Delete work and never ask for a proxy that is not there.
func TestAWorkspaceMadeBeforeTheProxyStillStartsStopsAndDeletes(t *testing.T) {
	r, _ := newEgressRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, specOf("claude-only")); err != nil {
		t.Fatal(err)
	}
	_ = r.d.SrvDelete("cirak-px-" + string(wsA)) // a workspace with no proxy container
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if got := ordered(r, "POST", "/start"); len(got) != 1 || got[0] != "cirak-ws-"+string(wsA) {
		t.Fatalf("start %v", got)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	// and the run still refuses (the harness has no way out): not a wedge, an answer
	r2 := newEgressExecRig(t, true)
	_ = r2.d.SrvDelete("cirak-px-" + string(wsA))
	if _, err := r2.p.ClaudeSpawner(wsA); err == nil {
		t.Fatal("a run with no proxy was allowed")
	}
}

// A container of the proxy's name that is not this Bridge's proxy for this workspace is refused, never started, stopped or deleted.
func TestAContainerOfTheProxysNameThatIsNotOursIsRefused(t *testing.T) {
	r, _ := newEgressRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, specOf("claude-only")); err != nil {
		t.Fatal(err)
	}
	r.d.Containers["cirak-px-"+string(wsA)].Labels["cirak.bridge"] = "someone-else"
	before := len(ordered(r, "POST", "/start"))
	wantErr(t, r.p.Start(ctx, wsA), workspace.CodeForbidden, workspace.ReasonOwnership)
	if len(ordered(r, "POST", "/start")) != before {
		t.Fatal("a container that is not ours was started")
	}
}

// ADR-038 A6 TF1a: a proxy that cannot be started is a reason of its own (workspace_proxy), not the general workspace_unavailable, and the workspace's own container is not started
// without it: the harness has no other way out.
func TestAProxyThatCannotBeStartedIsWorkspaceProxyAndTheWorkspaceIsNotStarted(t *testing.T) {
	r, _ := newEgressRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, specOf("claude-only")); err != nil {
		t.Fatal(err)
	}
	r.d.FailOn = "POST /containers/cirak-px-" + string(wsA) + "/start"
	err := r.p.Start(ctx, wsA)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonProxy)
	if got := ordered(r, "POST", "/start"); len(got) != 0 && got[len(got)-1] == "cirak-"+string(wsA) {
		t.Fatalf("the workspace was started without its proxy: %v", got)
	}
}

// TRIAL-FIX-10 (P3-1 of #3152): the egress proxy's image that would run as root is its own refusal, the same word as the worker's (workspace_image_root), and is never started.
func TestAnEgressProxyImageThatWouldRunAsRootIsRefusedAsARootImage(t *testing.T) {
	r, _ := newEgressRig(t, nil)
	r.d.Mu.Lock()
	r.d.ImageUserOf = map[string]string{proxyImage: "0"}
	r.d.Mu.Unlock()
	_, err := r.p.Create(context.Background(), specOf("claude-only"))
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonImageRoot)
	if r.d.Containers["cirak-px-"+string(wsA)] != nil || r.d.Containers["cirak-ws-"+string(wsA)] != nil {
		t.Errorf("a container was made for a proxy image that runs as root: %v", r.d.Containers)
	}
	// and a missing one is the other word
	r2, _ := newEgressRig(t, nil)
	r2.d.ImageUserOf = map[string]string{}
	r2.d.NoImage = true
	_, err = r2.p.Create(context.Background(), specOf("claude-only"))
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonImage)
}
