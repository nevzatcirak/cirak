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
		c.Egress = &EgressConfig{ProxyImage: proxyImage, WriteNew: o.WriteNew}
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
	conf := string(o.data[state+"/"+string(wsA)+"/proxy.conf"])
	// a template that states no egress has ADR-035 Q8's default list; the fixed hosts come first
	if conf != string(ProxyConfig([]string{"api.anthropic.com", "platform.claude.com", "github.com", "api.github.com", "codeload.github.com", "proxy.golang.org", "sum.golang.org"})) {
		t.Fatalf("proxy.conf %q", conf)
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
	want := ProxyConfig([]string{"api.anthropic.com", "platform.claude.com", "proxy.golang.org"}) // api.anthropic.com is in the template too: once
	if got := o.data[state+"/"+string(wsA)+"/proxy.conf"]; string(got) != string(want) {
		t.Fatalf("proxy.conf %q, want %q", got, want)
	}
	// a template without the Claude harness gets its own list and none of the fixed hosts
	r2, o2 := newEgressRig(t, nil)
	if _, err := r2.p.Create(context.Background(), specOf("oc-only")); err != nil {
		t.Fatal(err)
	}
	if got := string(o2.data[state+"/"+string(wsA)+"/proxy.conf"]); got != "example.org\n" {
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
	if conf := string(or.o.data[or.wsDir(wsA)+"/proxy.conf"]); conf != string(ProxyConfig([]string{"api.anthropic.com", "platform.claude.com", "github.com"})) {
		t.Fatalf("proxy.conf %q", conf)
	}
	if _, ok := or.o.data[or.wsDir(wsA)+"/opencode.password"]; !ok {
		t.Fatal("no OpenCode password for a template that has OpenCode")
	}
	env := strings.Join(bodyEnv(t, or.d.Containers["cirak-ws-"+string(wsA)].Body), " ")
	if strings.Count(env, "HTTPS_PROXY=") != 1 {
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
		err := r.p.prepareProxyConf(wsA, tpl)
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
			o := &ocFS{f: c.FS.(*fakeFS), data: map[string][]byte{}}
			c.Egress = &EgressConfig{ProxyImage: proxyImage, WriteNew: o.WriteNew}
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
	if env := bodyEnv(t, body); len(env) != 0 {
		t.Fatalf("the proxy has an environment: %v", env)
	}
	raw, _ := json.Marshal(body)
	for _, bad := range []string{"password", "token", "CLAUDE", "secret", "/home/", "docker.sock", "Privileged"} {
		if strings.Contains(strings.ToLower(string(raw)), strings.ToLower(bad)) {
			t.Errorf("the proxy body mentions %q: %s", bad, raw)
		}
	}
	if !strings.Contains(string(raw), `"ReadOnly":true,"Source":"`+state+"/"+string(wsA)+`/proxy.conf","Target":"`+proxyConfTarget+`","Type":"bind"`) || strings.Count(string(raw), `"Type":"bind"`) != 1 {
		t.Errorf("the list is not mounted read-only: %s", raw)
	}
	for p, b := range o.data {
		if strings.Contains(string(b), "sk-ant") || strings.Contains(p, "token") {
			t.Errorf("%s holds a secret", p)
		}
	}
}
