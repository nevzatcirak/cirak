package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// R970-FIX-1 (#972 B2): through ServeHTTP with the real service and a git that outlasts the response write window: the answer arrives inside the window with
// state cloning, the same key reports the running clone, and the final state and its audit line are recorded later.

type slowGit struct{ release chan struct{} }

func (g slowGit) Run(_ context.Context, spec projects.RunSpec) (projects.RunResult, error) {
	<-g.release
	dest, url := spec.Argv[len(spec.Argv)-1], spec.Argv[len(spec.Argv)-2]
	if err := os.MkdirAll(filepath.Join(dest, ".git"), 0o755); err != nil {
		return projects.RunResult{}, err
	}
	return projects.RunResult{}, os.WriteFile(filepath.Join(dest, ".git", "config"), []byte("[remote \"origin\"]\n\turl = "+url+"\n"), 0o644)
}

func TestOnboardRepositoryAnswersInsideTheWriteWindowWhileGitRuns(t *testing.T) {
	buf := captureLogs(t)
	regDir, root := filepath.Join(t.TempDir(), "reg"), filepath.Join(t.TempDir(), "clones")
	if err := os.Mkdir(regDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &projects.Config{RemoteAllow: []string{"shyntr"}, CloneRoot: root, RegistryDir: regDir, DefaultHarnesses: []string{"opencode"},
		MaxProjects: 3, OnboardPerHour: 3, CloneMaxBytes: 1 << 20, CloneTimeout: time.Minute}
	enabled := map[string]bool{"opencode": true}
	reg, err := projects.Open(cfg, enabled, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reg.Close)
	git := slowGit{release: make(chan struct{})}
	svc := projects.NewService(cfg, reg, projects.NewCloner(cfg, reg, git), enabled)
	t.Cleanup(svc.Close)
	released := false
	t.Cleanup(func() { // runs before svc.Close: a failed test never leaves git blocked
		if !released {
			close(git.release)
		}
	})
	c, s, ctx := onboardServer(t, false, svc)
	s.writeAfterBody = time.Second
	svc.OnFinish(s.AuditOnboardResult)
	call := func() string {
		t.Helper()
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		res, err := c.CallTool(cctx, &sdk.CallToolParams{Name: "onboard_repository", Arguments: okArgs()})
		if err != nil || res.IsError {
			t.Fatalf("no answer inside the write window: %v %+v", err, res)
		}
		return res.Content[0].(*sdk.TextContent).Text
	}
	if got := call(); !strings.Contains(got, `"state":"cloning"`) || !strings.Contains(got, `"cloned":false`) {
		t.Fatalf("first answer: %s", got)
	}
	time.Sleep(1200 * time.Millisecond) // past the write window of the first request
	if got := call(); !strings.Contains(got, `"state":"cloning"`) || !strings.Contains(got, `"replay":true`) {
		t.Fatalf("same key while git runs: %s", got)
	}
	close(git.release)
	released = true
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(buf.String(), "project_onboard_result"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no outcome line:\n%s", buf.String())
		}
	}
	if got := call(); !strings.Contains(got, `"state":"cloned"`) || !strings.Contains(got, `"replay":true`) {
		t.Fatalf("same key after the clone: %s", got)
	}
	if !strings.Contains(buf.String(), `"outcome":"cloned"`) {
		t.Errorf("outcome line:\n%s", buf.String())
	}
}
