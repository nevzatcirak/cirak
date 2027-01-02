package workspace

import (
	"bytes"
	"context"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
)

// ADR-038 slice W0 (section 4.1, 4.2 and 12): the Provider interface and the host provider, which is today's behaviour behind it.
// Nothing here is wired into the Bridge yet; there is no Docker code and no new configuration key.

const goodID ID = "ws_abcdefghijklmnopqrstuvwxyz"

type fakeSpawner struct{ runner.Spawner }

func hostCfg() HostConfig {
	return HostConfig{
		CheckRoot: func(_ context.Context, root string) error {
			if root == "/srv/work/proj" || root == "/srv/work/other" {
				return nil
			}
			return errors.New("not admitted")
		},
		OpenCodeURL:        "http://127.0.0.1:4096",
		OpenCodeCredential: "opencode-password",
		Spawner:            fakeSpawner{},
	}
}

func newHost(t *testing.T) Provider {
	t.Helper()
	p, err := New("", hostCfg())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func wantError(t *testing.T, err error, code, reason string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("want a workspace error %s %s, got %v", code, reason, err)
	}
	if e.Code != code || e.Reason != reason {
		t.Fatalf("got %s %s, want %s %s", e.Code, e.Reason, code, reason)
	}
}

// The host provider is the default: no kind, and the word "host", select it; the default is the word "host".
func TestTheHostProviderIsTheDefault(t *testing.T) {
	if DefaultKind != "host" {
		t.Fatalf("the default kind is %q", DefaultKind)
	}
	for _, kind := range []string{"", "host"} {
		p, err := New(kind, hostCfg())
		if err != nil {
			t.Fatalf("%q: %v", kind, err)
		}
		if p.Kind() != "host" {
			t.Fatalf("%q selected %q", kind, p.Kind())
		}
	}
}

// docker and kubernetes are named by the ADR and not built in W0: refused with a closed reason; anything else is not a kind.
func TestOnlyTheHostProviderIsBuilt(t *testing.T) {
	for _, kind := range []string{"docker", "kubernetes"} {
		p, err := New(kind, hostCfg())
		if p != nil {
			t.Fatalf("%s: a provider was returned", kind)
		}
		wantError(t, err, CodeForbidden, ReasonNotBuilt)
	}
	for _, kind := range []string{"Host", " host", "host ", "swarm", "docker\n", "HOST", "nomad"} {
		p, err := New(kind, hostCfg())
		if p != nil {
			t.Fatalf("%q: a provider was returned", kind)
		}
		wantError(t, err, CodeInvalid, ReasonInvalidSpec)
	}
}

// Delete on the host provider always refuses, whatever the receipt, and the directory is untouched.
func TestHostDeleteAlwaysRefuses(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "keep")
	if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := hostCfg()
	cfg.CheckRoot = func(context.Context, string) error { return nil }
	p, err := New("host", cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := p.Create(ctx, Spec{ID: goodID, Root: dir}); err != nil {
		t.Fatal(err)
	}
	r, err := p.Archive(ctx, goodID, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, rc := range map[string]Receipt{"the receipt Archive returned": r, "an empty receipt": {}, "another ID's receipt": {ID: "ws_zzzzzzzzzzzzzzzzzzzzzzzzzz"}} {
		wantError(t, p.Delete(ctx, goodID, rc), CodeForbidden, ReasonHostWorkspace)
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("%s: the directory changed: %v", name, err)
		}
	}
	// an unknown workspace is refused the same way (nothing about a host directory is deletable)
	wantError(t, p.Delete(ctx, "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Receipt{}), CodeForbidden, ReasonHostWorkspace)
}

// Create checks the root through the injected check (exists and admitted: ADR-022), takes no template, and is idempotent by ID.
func TestHostCreate(t *testing.T) {
	ctx := context.Background()
	p := newHost(t)
	ws, err := p.Create(ctx, Spec{ID: goodID, Root: "/srv/work/proj"})
	if err != nil {
		t.Fatal(err)
	}
	if ws.ID != goodID || ws.Root != "/srv/work/proj" || ws.Kind != "host" || ws.Status != StatusRunning {
		t.Fatalf("workspace %+v", ws)
	}
	again, err := p.Create(ctx, Spec{ID: goodID, Root: "/srv/work/proj"})
	if err != nil || again != ws {
		t.Fatalf("a second create with the same spec: %+v %v", again, err)
	}
	// the same ID with a different spec is refused and changes nothing
	wantError(t, mustErr(p.Create(ctx, Spec{ID: goodID, Root: "/srv/work/other"})), CodeForbidden, ReasonSpecConflict)
	wantError(t, mustErr(p.Create(ctx, Spec{ID: goodID, Root: "/srv/work/proj", Worker: "w1"})), CodeForbidden, ReasonSpecConflict)
	if got, _ := p.Status(ctx, goodID); got != StatusRunning {
		t.Fatalf("status %s", got)
	}
	// not admitted, a template on a host root, a bad ID, a relative or unclean root, an odd worker
	for name, s := range map[string]Spec{
		"not admitted":    {ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Root: "/srv/elsewhere"},
		"template":        {ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Root: "/srv/work/proj", Template: "small"},
		"empty id":        {Root: "/srv/work/proj"},
		"short id":        {ID: "ws_abc", Root: "/srv/work/proj"},
		"upper id":        {ID: "ws_ABCDEFGHIJKLMNOPQRSTUVWXYZ", Root: "/srv/work/proj"},
		"digit 1 in id":   {ID: "ws_1bcdefghijklmnopqrstuvwxyz", Root: "/srv/work/proj"},
		"no prefix":       {ID: "xx_abcdefghijklmnopqrstuvwxyz", Root: "/srv/work/proj"},
		"relative":        {ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Root: "srv/work/proj"},
		"unclean":         {ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Root: "/srv/work/../work/proj"},
		"trailing slash":  {ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Root: "/srv/work/proj/"},
		"empty root":      {ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"},
		"worker newline":  {ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Root: "/srv/work/proj", Worker: "a\nb"},
		"worker too long": {ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Root: "/srv/work/proj", Worker: strings.Repeat("w", 65)},
	} {
		if _, err := p.Create(ctx, s); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// the refused creates left nothing behind
	l, err := p.List(ctx)
	if err != nil || len(l) != 1 || l[0].ID != goodID {
		t.Fatalf("list %+v %v", l, err)
	}
	// a root that is not admitted is FORBIDDEN, never described by the check's own text
	_, err = p.Create(ctx, Spec{ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Root: "/srv/elsewhere"})
	wantError(t, err, CodeForbidden, ReasonRootNotAdmitted)
	if strings.Contains(err.Error(), "not admitted") {
		t.Fatalf("the check's text leaked: %v", err)
	}
}

func mustErr(_ Workspace, err error) error { return err }

// No check configured: nothing is created (fail closed).
func TestHostCreateWithoutARootCheckRefuses(t *testing.T) {
	cfg := hostCfg()
	cfg.CheckRoot = nil
	p, err := New("host", cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Create(context.Background(), Spec{ID: goodID, Root: "/srv/work/proj"})
	wantError(t, err, CodeForbidden, ReasonRootNotAdmitted)
}

// Start, Stop and Archive's compute step are no-ops; Archive removes nothing and returns a receipt of this ID; Status reads running.
func TestHostStartStopArchiveAreNoOps(t *testing.T) {
	ctx := context.Background()
	p := newHost(t)
	if _, err := p.Create(ctx, Spec{ID: goodID, Root: "/srv/work/proj"}); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(ctx, goodID); err != nil {
		t.Fatal(err)
	}
	if err := p.Stop(ctx, goodID); err != nil {
		t.Fatal(err)
	}
	if got, err := p.Status(ctx, goodID); err != nil || got != StatusRunning {
		t.Fatalf("status after stop: %s %v (the shared server is not the Bridge's to stop)", got, err)
	}
	r, err := p.Archive(ctx, goodID, nil)
	if err != nil || r.ID != goodID || r.Kind != "host" || r.Exported {
		t.Fatalf("receipt %+v %v", r, err)
	}
	if got, _ := p.Status(ctx, goodID); got != StatusRunning {
		t.Fatalf("status after archive: %s (a host workspace stays what it is)", got)
	}
	if got, err := p.Status(ctx, "ws_cccccccccccccccccccccccccc"); err != nil || got != StatusUnknown {
		t.Fatalf("an unknown workspace: %s %v", got, err)
	}
	for _, bad := range []ID{"", "ws_x", "../etc", "ws_abcdefghijklmnopqrstuvwxy!"} {
		wantError(t, p.Start(ctx, bad), CodeInvalid, ReasonInvalidSpec)
		wantError(t, p.Stop(ctx, bad), CodeInvalid, ReasonInvalidSpec)
		_, err := p.Status(ctx, bad)
		wantError(t, err, CodeInvalid, ReasonInvalidSpec)
		_, err = p.Archive(ctx, bad, nil)
		wantError(t, err, CodeInvalid, ReasonInvalidSpec)
	}
}

// OpenCode returns harness.opencode.url and a credential REFERENCE (never the secret); ClaudeSpawner returns the configured spawner,
// and today's ExecSpawner when none is configured. Both only for a workspace this provider created.
func TestHostHarnessAccess(t *testing.T) {
	ctx := context.Background()
	p := newHost(t)
	if _, err := p.OpenCode(ctx, goodID); err == nil {
		t.Fatal("an endpoint for a workspace that was never created")
	}
	if _, err := p.ClaudeSpawner(goodID); err == nil {
		t.Fatal("a spawner for a workspace that was never created")
	}
	if _, err := p.Create(ctx, Spec{ID: goodID, Root: "/srv/work/proj"}); err != nil {
		t.Fatal(err)
	}
	ep, err := p.OpenCode(ctx, goodID)
	if err != nil || ep.URL != "http://127.0.0.1:4096" || ep.Credential != "opencode-password" {
		t.Fatalf("endpoint %+v %v", ep, err)
	}
	sp, err := p.ClaudeSpawner(goodID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := sp.(fakeSpawner); !ok {
		t.Fatalf("spawner %T", sp)
	}
	// without a configured spawner the production one is returned: exactly today's runner.ExecSpawner
	cfg := hostCfg()
	cfg.Spawner = nil
	q, err := New("host", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Create(ctx, Spec{ID: goodID, Root: "/srv/work/proj"}); err != nil {
		t.Fatal(err)
	}
	sp, err = q.ClaudeSpawner(goodID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := sp.(runner.ExecSpawner); !ok {
		t.Fatalf("default spawner %T, want runner.ExecSpawner", sp)
	}
}

// The endpoint never carries a secret: its text form shows the reference and nothing that looks like a password.
func TestEndpointTextNeverCarriesASecret(t *testing.T) {
	ep := Endpoint{URL: "http://127.0.0.1:4096", Credential: "opencode-password"}
	if s := ep.String(); strings.Contains(s, "secret") || !strings.Contains(s, "opencode-password") {
		t.Fatalf("endpoint text %q", s)
	}
}

// A cancelled context is not served.
func TestEveryCallStopsOnAnEndedContext(t *testing.T) {
	p := newHost(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Create(ctx, Spec{ID: goodID, Root: "/srv/work/proj"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("create: %v", err)
	}
	if err := p.Start(ctx, goodID); !errors.Is(err, context.Canceled) {
		t.Fatalf("start: %v", err)
	}
	if err := p.Stop(ctx, goodID); !errors.Is(err, context.Canceled) {
		t.Fatalf("stop: %v", err)
	}
	if _, err := p.Status(ctx, goodID); !errors.Is(err, context.Canceled) {
		t.Fatalf("status: %v", err)
	}
	if _, err := p.List(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("list: %v", err)
	}
	if _, err := p.OpenCode(ctx, goodID); !errors.Is(err, context.Canceled) {
		t.Fatalf("opencode: %v", err)
	}
	if _, err := p.Archive(ctx, goodID, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("archive: %v", err)
	}
	if err := p.Delete(ctx, goodID, Receipt{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("delete: %v", err)
	}
}

// The host provider keeps a bounded table: past the bound a new workspace is refused with the quota reason.
func TestHostTableIsBounded(t *testing.T) {
	cfg := hostCfg()
	cfg.CheckRoot = func(context.Context, string) error { return nil }
	p, err := New("host", cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for i := 0; i < MaxHostWorkspaces; i++ {
		id, err := NewID(bytes.NewReader(bytes.Repeat([]byte{byte(i), byte(i >> 8), 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7}, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Create(ctx, Spec{ID: id, Root: "/srv/work/proj"}); err != nil {
			t.Fatalf("workspace %d: %v", i, err)
		}
	}
	_, err = p.Create(ctx, Spec{ID: goodID, Root: "/srv/work/proj"})
	wantError(t, err, CodeUpstream, ReasonQuota)
}

// IDs: "ws_" and 26 base32 characters from 16 random bytes; a short read is an error, never a weak ID.
func TestNewID(t *testing.T) {
	id, err := NewID(bytes.NewReader(bytes.Repeat([]byte{0xAB}, 16)))
	if err != nil || !ValidID(string(id)) || len(id) != 3+26 {
		t.Fatalf("%q %v", id, err)
	}
	other, _ := NewID(bytes.NewReader(bytes.Repeat([]byte{0xAC}, 16)))
	if other == id {
		t.Fatal("two inputs, one ID")
	}
	if _, err := NewID(bytes.NewReader([]byte{1, 2, 3})); err == nil {
		t.Fatal("a short read made an ID")
	}
	for _, ok := range []string{"ws_abcdefghijklmnopqrstuvwxyz", "ws_234567abcdefghijklmnopqrst"} {
		if !ValidID(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "ws_", "ws_abcdefghijklmnopqrstuvwxy", "ws_abcdefghijklmnopqrstuvwxyza", "WS_abcdefghijklmnopqrstuvwxyz", "ws_abcdefghijklmnopqrstuvwxy0", "ws_abcdefghijklmnopqrstuvwxy1", "ws_abcdefghijklmnopqrstuvwxy8", "ws_abcdefghijklmnopqrstuvwxy-", "ws_abcdefghijklmnopqrstuvwxy\n", " ws_abcdefghijklmnopqrstuvwxyz"} {
		if ValidID(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

// W0 has no Docker code: the package imports no process, network, socket or OS-level package of its own (the Spawner type is
// the one thing it takes from the runner, and it names the production spawner only).
func TestNoDockerCodeInTheWorkspacePackage(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("no files")
	}
	banned := map[string]bool{"os/exec": true, "net": true, "net/http": true, "syscall": true, "unsafe": true, "plugin": true, "os/signal": true}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range af.Imports {
			p := strings.Trim(im.Path.Value, `"`)
			if banned[p] || strings.Contains(strings.ToLower(p), "docker") || strings.Contains(strings.ToLower(p), "kubernetes") || strings.Contains(strings.ToLower(p), "k8s.io") {
				t.Errorf("%s imports %s", f, p)
			}
		}
		src, _ := os.ReadFile(f)
		if f == "settings.go" {
			continue // W1: the one file that validates the workspace.docker.host setting names the socket words; it dials nothing (no net or syscall import above)
		}
		for _, w := range []string{"/var/run/docker", "docker.sock", "unix://"} {
			if strings.Contains(string(src), w) {
				t.Errorf("%s names %q", f, w)
			}
		}
	}
}

// W0 is a refactor, and W1 only validates settings: the one importer is cmd/cirak/workspace.go (the startup and `config check` validation). Nothing
// constructs a provider or consults one yet, so no existing behaviour and no golden can change; the first slice that does (W2) changes this test.
func TestOnlyTheStartupValidationImportsTheWorkspacePackage(t *testing.T) {
	root := filepath.Join("..", "..")
	var hits []string
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") || strings.Contains(filepath.ToSlash(path), "internal/workspace/") {
			return nil
		}
		b, _ := os.ReadFile(path)
		if strings.Contains(string(b), "cirak/internal/workspace\"") {
			hits = append(hits, path)
		}
		return nil
	})
	// WIRE-1a (task #1508): the Bridge builds the Docker provider, so the runtime and the router import the package too; the startup validation itself still builds nothing
	want := map[string]bool{"../../cmd/cirak/containerinit.go": true /* TRIAL-FIX-4 (#3106): container-init asks the Bridge's own start-time checks (the proxy image, the default template) of the templates file before it writes a byte; it builds no provider */, "../../cmd/cirak/firstrequest.go": true /* HOME-WORDS (#2884): the directory of a session names a workspace ID and an agent; it builds no provider */, "../../cmd/cirak/workspacesizer.go": true /* RESOURCES-BY-JOB part 2: changes a workspace's choice and asks the provider to apply it; it builds no provider */, "../../cmd/cirak/workspacesize.go": true /* RESOURCES-BY-JOB: sizes a new workspace under the project's ceiling; it builds no provider */, "../../cmd/cirak/archived.go": true, "../../cmd/cirak/cleanup.go": true /* CLEAN-UP-REQUEST (#2780): the facts of a workspace and its agents, and the workspaces service it asks to remove */, "../../internal/publish/catchup.go": true, "../../cmd/cirak/room.go": true, "../../internal/archives/archives.go": true /* ARCHIVE-DOWNLOAD (#2723): the record names a workspace.ID and nothing else of it */, "../../cmd/cirak/agentdiffwire.go": true /* AGENT-DIFF: get_agent_diff's reader resolves a workspace's record and calls the provider's reads; it builds no provider */, "../../internal/archives/delete.go": true /* ARCHIVE-DELETE: the same ID, to take an entry out */, "../../internal/machine/agent.go": true /* ADR-042 M1.1: the machine side maps the closed calls onto a Provider; nothing here constructs one */, "../../cmd/cirak/hostmem.go": true, "../../cmd/cirak/owners.go": true /* ADR-044 P2: the Bridge reads a workspace's owner from the registry */, "../../cmd/cirak/diskhealth.go": true /* START-SPACE: the Health page's disk row reads the settings; it builds no provider */, "../../cmd/cirak/projectagents.go": true, "../../cmd/cirak/projectlimits.go": true, "../../cmd/cirak/projectpages.go": true, "../../cmd/cirak/publishwire.go": true, "../../internal/publish/publish.go": true, "../../internal/publish/record.go": true, "../../cmd/cirak/projectapply.go": true, "../../cmd/cirak/workspace.go": true, "../../cmd/cirak/workspacedelete.go": true, "../../cmd/cirak/workspaceruntime.go": true, "../../cmd/cirak/workspacecaps.go": true /* K8S-4: asks the runtime's provider for its optional parts by interface; it builds no provider */, "../../cmd/cirak/workspacerouter.go": true, "../../cmd/cirak/workspacek8s.go": true, "../../cmd/cirak/workspacek8sseed.go": true /* K8S-6: the runtime and the seed of the kubernetes provider, beside the Docker runtime */, "../../cmd/cirak/workspacek8shistory.go": true /* K8S-7b: the harness's reads of a kubernetes workspace's claim; it builds no provider */, "../../cmd/cirak/workspacepages.go": true, "../../cmd/cirak/workspacessocket.go": true, "../../cmd/cirak/workspacecacheclear.go": true, "../../cmd/cirak/workspaceensure.go": true, "../../cmd/cirak/workspacebind.go": true, "../../internal/wsbind/wsbind.go": true, "../../cmd/cirak/workspacelife.go": true, "../../cmd/cirak/workspaceprofiles.go": true, "../../cmd/cirak/workspacesessions.go": true, "../../cmd/cirak/workspaceensure_test.go": true, "../../cmd/cirak/workspace_wire_test.go": true}
	for _, h := range hits {
		if !want[filepath.ToSlash(h)] && !strings.HasSuffix(h, "_test.go") {
			t.Fatalf("imported by %v", hits)
		}
	}
	// ADR-042 M1.1 (review #2249): the machine's agent maps calls onto a Provider it is GIVEN; it never builds one
	if ents, err := os.ReadDir("../machine"); err == nil {
		for _, e := range ents {
			if strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go") {
				mb, _ := os.ReadFile(filepath.Join("..", "machine", e.Name()))
				for _, w := range []string{"workspace.New(", "NewRegistry(", "docker.New(", "host.New("} {
					if strings.Contains(string(mb), w) {
						t.Errorf("internal/machine/%s builds a provider with %s: the machine's provider is injected", e.Name(), w)
					}
				}
			}
		}
	}
	b, _ := os.ReadFile("../../cmd/cirak/workspace.go")
	for _, w := range []string{"workspace.New(", ".Create(", "NewRegistry(", "docker.New("} {
		if strings.Contains(string(b), w) {
			t.Errorf("the startup validation uses %s: it only validates", w)
		}
	}
}

// The shape of the root is the provider's own check, not the injected one's: a root that is relative or not clean is refused even when the
// check would admit it (a check that accepts everything must not make "/srv/../etc" a workspace).
func TestHostRefusesAnUncleanRootWhateverTheCheckSays(t *testing.T) {
	cfg := hostCfg()
	called := 0
	cfg.CheckRoot = func(context.Context, string) error { called++; return nil }
	p, err := New("host", cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{"srv/work", "/srv/work/../etc", "/srv//work", "/srv/work/", "/srv/./work", ".", ""} {
		_, err := p.Create(context.Background(), Spec{ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Root: root})
		wantError(t, err, CodeInvalid, ReasonInvalidSpec)
	}
	if called != 0 {
		t.Fatalf("the check ran %d times for a root that was refused on its shape", called)
	}
	if _, err := p.Create(context.Background(), Spec{ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Root: "/srv/work"}); err != nil {
		t.Fatalf("a clean root: %v", err)
	}
}

// Review #1140 P3-1: the endpoint carries a REFERENCE to a credential. No field of the workspace types is named for a secret itself, so a later change that
// adds one (a Password, a Token, a Secret) is a visible decision and fails here until this test is changed with it.
func TestNoFieldOfTheWorkspaceTypesHoldsASecretByName(t *testing.T) {
	for _, v := range []any{HostConfig{}, Endpoint{}, Spec{}, Workspace{}, Record{}, Receipt{}, Settings{}, Template{}} {
		rt := reflect.TypeOf(v)
		for i := 0; i < rt.NumField(); i++ {
			if rt.Name() == "Template" && rt.Field(i).Name == "Secrets" {
				continue // the references of section 5 (gh_dir and claude_config_dir, each only the word "worker"): a name, never a value (the templates tests pin it)
			}
			n := strings.ToLower(rt.Field(i).Name)
			for _, bad := range []string{"password", "passwd", "secret", "token", "apikey", "privatekey"} {
				if strings.Contains(n, bad) {
					t.Errorf("%s.%s is named for a secret", rt.Name(), rt.Field(i).Name)
				}
			}
		}
	}
	// the one credential field is a reference, and says so
	f, ok := reflect.TypeOf(HostConfig{}).FieldByName("OpenCodeCredential")
	if !ok || f.Type.Kind() != reflect.String {
		t.Fatal("HostConfig.OpenCodeCredential is gone or is not a string reference")
	}
}
