package docker

import (
	"debug/elf"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// OC-C1 (ADR-038 A19 parts 2 and 3): the operator's own OpenCode program in the parts volume, the template's app, the start probe, and the hosts of a profile's accounts in the egress proxy.

func TestTheOperatorsOwnOpenCodeGoesIntoTheVolumeAsBinOpenCodeAndIsPinned(t *testing.T) {
	out := outDir(t)
	oc := fakeELF(elf.EM_AARCH64, true, 40) // OpenCode is a dynamic program
	res, err := BuildAppsDirWithOpenCode(goodArchive(t, elf.EM_AARCH64), nil, false, oc, out, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.OpenCodeSHA256) != 64 || res.ClaudeSHA256 != "" || res.Machine != "arm64" {
		t.Fatalf("result %+v", res)
	}
	if i, err := os.Lstat(filepath.Join(out, "bin", "opencode")); err != nil || !i.Mode().IsRegular() || i.Mode().Perm() != 0o755 {
		t.Errorf("bin/opencode: %v %v", i, err)
	}
	if got, err := VolumeDigest(os.DirFS(out)); err != nil || got != res.Digest {
		t.Errorf("the pin %q %v, want %q", got, err, res.Digest)
	}
	// the provider's own check takes the volume for a template with the app, and refuses a volume without the program
	if err := CheckVolume(os.DirFS(out), workspace.Apps{Agent: true, OpenCode: true}, res.Digest); err != nil {
		t.Errorf("a template with apps.opencode: %v", err)
	}
	bare := outDir(t)
	rb, err := BuildPartsOnlyFor(goodArchive(t, elf.EM_AARCH64), bare, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckVolume(os.DirFS(bare), workspace.Apps{Agent: true, OpenCode: true}, rb.Digest); err == nil {
		t.Error("a volume with no bin/opencode was taken for a template that runs it")
	}
	// another program, another pin; with Claude too both are there
	res2, _ := BuildAppsDirWithOpenCode(goodArchive(t, elf.EM_AARCH64), nil, false, fakeELF(elf.EM_AARCH64, true, 41), outDir(t), "arm64")
	if res2.Digest == res.Digest {
		t.Error("another OpenCode gave the same pin")
	}
	both := outDir(t)
	rr, err := BuildAppsDirWithOpenCode(goodArchive(t, elf.EM_AARCH64), fakeELF(elf.EM_AARCH64, true, 30), true, oc, both, "arm64")
	if err != nil || rr.ClaudeSHA256 == "" || rr.OpenCodeSHA256 == "" {
		t.Fatalf("both: %+v %v", rr, err)
	}
	// nothing asked: the same as before (no bin/opencode, the old results)
	plain, err := BuildAppsDirWithOpenCode(goodArchive(t, elf.EM_AARCH64), nil, false, nil, outDir(t), "arm64")
	if err != nil || plain.OpenCodeSHA256 != "" || plain.Digest != rb.Digest {
		t.Errorf("none: %+v %v", plain, err)
	}
}

func TestTheOpenCodeProgramIsRefusedLikeTheClaudeBinary(t *testing.T) {
	arch := goodArchive(t, elf.EM_AARCH64)
	for name, oc := range map[string][]byte{
		"empty":              {},
		"not an ELF program": []byte("#!/bin/sh\necho 1\n"),
		"another machine":    fakeELF(elf.EM_X86_64, true, 5),
	} {
		out := outDir(t)
		if _, err := BuildAppsDirWithOpenCode(arch, nil, false, oc, out, "arm64"); err == nil {
			t.Errorf("%s: taken", name)
		}
		if _, err := os.Lstat(out); err == nil {
			t.Errorf("%s: a directory was left behind", name)
		}
	}
}

func TestATemplateWithTheOpenCodeAppIsProbedAndRunsTheVolumesProgram(t *testing.T) {
	a := workspace.Apps{Agent: true, OpenCode: true, Volume: "sha256:" + strings.Repeat("a", 64)}
	found := false
	for _, cmd := range appProbes(a) {
		if len(cmd) == 2 && cmd[0] == OpenCodePath && cmd[1] == "--version" {
			found = true
		}
	}
	if !found || OpenCodePath != AppsMount+"/bin/opencode" {
		t.Errorf("probes %v", appProbes(a))
	}
	if !hasApps(workspace.Apps{OpenCode: true}) {
		t.Error("a template with only the OpenCode app has no apps")
	}
	tpl := workspace.Template{Apps: a}
	b := openCodeBody(ContainerBody{}, wsA, openCodeProgram(tpl))
	if len(b.Cmd) == 0 || b.Cmd[0] != OpenCodePath || b.Cmd[1] != "serve" {
		t.Errorf("the server's command: %v", b.Cmd)
	}
	if got := openCodeBody(ContainerBody{}, wsA, openCodeProgram(workspace.Template{})); got.Cmd[0] != "opencode" {
		t.Errorf("a template with no app keeps the image's program: %v", got.Cmd)
	}
}

// the table: exact names, as the vendor's page states them, never a wildcard or a shared domain, each with the page it was read from
func TestTheModelHostTableHoldsOnlyExactModelAPIHostsAndNamesItsPages(t *testing.T) {
	want := map[string]string{"anthropic": "api.anthropic.com", "openai": "api.openai.com", "openrouter": "openrouter.ai", "google": "generativelanguage.googleapis.com",
		"deepseek": "api.deepseek.com", "opencode": "opencode.ai", "opencode-go": "opencode.ai"}
	if got := ModelHostProviders(); strings.Join(got, ",") != "anthropic,deepseek,google,openai,opencode,opencode-go,openrouter" {
		t.Errorf("the providers: %v", got)
	}
	for id, host := range want {
		row := modelHosts[id]
		if row.Host != host || !strings.HasPrefix(row.Page, "https://") {
			t.Errorf("%s: %+v", id, row)
		}
		if !claudecode.ValidEgressHost(row.Host) || strings.ContainsAny(row.Host, "*/ ") || strings.HasPrefix(row.Host, ".") {
			t.Errorf("%s: %q is not one exact host name", id, row.Host)
		}
		if row.Host == "googleapis.com" || strings.HasSuffix(row.Host, ".amazonaws.com") || strings.HasSuffix(row.Host, ".azure.com") {
			t.Errorf("%s: %q is a shared domain", id, row.Host)
		}
	}
}

func profileWith(t *testing.T, providers map[string]string, secrets ...string) workspace.ProfileData {
	t.Helper()
	body := map[string]any{"provider": map[string]any{}}
	for id, ref := range providers {
		o := map[string]any{}
		if ref != "" {
			o["apiKey"] = map[string]string{"secret": ref}
		}
		body["provider"].(map[string]any)[id] = map[string]any{"options": o}
	}
	b, _ := json.Marshal(body)
	d := workspace.ProfileData{Name: "default", OpenCode: string(b)}
	for _, s := range secrets {
		d.Secrets = append(d.Secrets, workspace.ProfileSecret{Name: s})
	}
	return d
}

func TestAnAccountOpensItsHostOnlyForAProfileThatHoldsItsKey(t *testing.T) {
	d := profileWith(t, map[string]string{"deepseek": "deepseek_key", "openai": "openai_key", "opencode": "oc_key", "opencode-go": "oc_key", "custom": "custom_key", "google": ""}, "deepseek_key", "oc_key", "custom_key")
	got := strings.Join(AccountHosts(d), ",")
	if got != "api.deepseek.com,opencode.ai" { // openai: key not held; custom: no row; google: no key reference; opencode and opencode-go share one host, once
		t.Errorf("hosts %q", got)
	}
	for name, d := range map[string]workspace.ProfileData{
		"no body":             {Name: "default", Secrets: []workspace.ProfileSecret{{Name: "deepseek_key"}}},
		"an unreadable body":  {OpenCode: "{not json", Secrets: []workspace.ProfileSecret{{Name: "deepseek_key"}}},
		"a harness login":     profileWith(t, map[string]string{"anthropic": claudeTokenName}, claudeTokenName),
		"a credentials login": profileWith(t, map[string]string{"anthropic": claudeCredsName}, claudeCredsName),
		"a key not held":      profileWith(t, map[string]string{"deepseek": "deepseek_key"}),
	} {
		if h := AccountHosts(d); len(h) != 0 {
			t.Errorf("%s: %v", name, h)
		}
	}
}

func TestTheProxyListOfAnOpenCodeTemplateHasTheAccountsHostsAndAnEmptyListIsRefusedInPlainWords(t *testing.T) {
	r := newRig(t, nil)
	r.p.cfg.OpenCode = &OpenCodeConfig{ExecRelay: true} // the switch is on
	oc := workspace.Template{Harnesses: []string{"opencode"}}
	plan := &profilePlan{data: profileWith(t, map[string]string{"deepseek": "deepseek_key"}, "deepseek_key")}
	hosts, err := r.p.proxyHosts(oc, plan)
	if err != nil || strings.Join(hosts, ",") != "api.deepseek.com" {
		t.Fatalf("hosts %v %v", hosts, err)
	}
	// the template's own egress stays, and a host it names is not doubled
	oc.Egress = []string{"api.deepseek.com", "github.com"}
	hosts, err = r.p.proxyHosts(oc, plan)
	if err != nil || strings.Join(hosts, ",") != "api.deepseek.com,github.com" {
		t.Fatalf("with egress: %v %v", hosts, err)
	}
	// a Claude-only template does not take a provider's host from the profile
	cl := workspace.Template{Harnesses: []string{"claudecode"}}
	hosts, _ = r.p.proxyHosts(cl, plan)
	for _, h := range hosts {
		if h == "api.deepseek.com" {
			t.Errorf("a Claude template opened a model host of the profile: %v", hosts)
		}
	}
	// nothing at all: refused before anything is made, with the closed reason
	_, err = r.p.proxyHosts(workspace.Template{Harnesses: []string{"opencode"}}, &profilePlan{data: profileWith(t, nil)})
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonNoModelHost)
	_, err = r.p.proxyHosts(workspace.Template{Harnesses: []string{"opencode"}}, nil)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonNoModelHost)
}

// OC-C1b (P2-1 of #3206): with the switch off (no OpenCodeConfig) the proxy's list is the one of rc.32 for every template: no account host is added, also for a template with both harnesses, and an
// `opencode`-only template with no egress answers as it did (an empty list, no refusal of its own).
func TestWithTheSwitchOffTheProxyListIsTheOneOfRc32ForEveryTemplate(t *testing.T) {
	r := newRig(t, nil)
	if r.p.cfg.OpenCode != nil {
		t.Fatal("the rig has the switch on")
	}
	plan := &profilePlan{data: profileWith(t, map[string]string{"openai": "openai_key", "deepseek": "deepseek_key"}, "openai_key", "deepseek_key")}
	for _, h := range [][]string{{"claudecode", "opencode"}, {"opencode"}, {"claudecode"}} {
		tpl := workspace.Template{Harnesses: h, Egress: []string{"github.com"}}
		got, err := r.p.proxyHosts(tpl, plan)
		if err != nil || strings.Join(got, ",") != strings.Join(ProxyHosts(tpl), ",") {
			t.Errorf("%v: %v %v, want %v", h, got, err, ProxyHosts(tpl))
		}
	}
	got, err := r.p.proxyHosts(workspace.Template{Harnesses: []string{"opencode"}}, plan)
	if err != nil || len(got) != 0 {
		t.Errorf("an opencode-only template with no egress: %v %v (rc.32 gave an empty list and no refusal)", got, err)
	}
}
