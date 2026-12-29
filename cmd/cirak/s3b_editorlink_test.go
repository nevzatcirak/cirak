package main

import (
	"testing"

	"github.com/nevzatcirak/cirak/internal/console"
)

// CONSOLE-S3b: the project page's "Open in VS Code" of a running workspace: nil without a code host, the code-server route of the workspace (/w/<id>/) with one, and never for what is not a workspace ID.
func TestWorkspaceCodeLinkFuncIsNilWithoutACodeHostAndBuildsTheWorkspaceRoute(t *testing.T) {
	if workspaceCodeLinkFunc(console.CodeLink{}) != nil {
		t.Fatal("a disabled link produced a builder")
	}
	good := map[string]string{console.EnvCodeURL: "https://code.example.test/", console.EnvCodeHosts: "code.example.test"}
	c, err := console.CodeLinkFromEnv(func(k string) string { return good[k] })
	if err != nil {
		t.Fatal(err)
	}
	f := workspaceCodeLinkFunc(c)
	id := "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	if u, ok := f(id); !ok || u != "https://code.example.test/w/"+id+"/?folder=%2Fwork" {
		t.Errorf("builder: %q %v", u, ok)
	}
	for _, bad := range []string{"", "../x", "ws_short", "ws_AAAAAAAAAAAAAAAAAAAAAAAAAA"} {
		if u, ok := f(bad); ok {
			t.Errorf("a link for %q: %q", bad, u)
		}
	}
}
