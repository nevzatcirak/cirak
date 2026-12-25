package workspace

import (
	"strings"
	"testing"
)

// ADR-022 A1 WP1 (task #1810, D117): workspace.default_template is a docker-only template name, unset in the product, cross-checked against the templates file, and a name other than
// `untrusted` is the operator's trust statement about build files.

func TestTheDefaultTemplateIsUnsetInTheProductAndOnlyForDocker(t *testing.T) {
	s, err := SettingsFromEnv(dockerEnvWith(nil))
	if err != nil || s.DefaultTemplate != "" {
		t.Fatalf("unset: %+v %v", s, err)
	}
	s, err = SettingsFromEnv(dockerEnvWith(map[string]string{EnvDefaultTemplate: "untrusted"}))
	if err != nil || s.DefaultTemplate != "untrusted" {
		t.Fatalf("set: %+v %v", s, err)
	}
	if _, err := SettingsFromEnv(envOf(map[string]string{EnvDefaultTemplate: "untrusted"})); err == nil || !strings.Contains(err.Error(), "workspace.default_template is only for workspace.provider docker") {
		t.Fatalf("with the host provider: %v", err)
	}
	for _, bad := range []string{"Untrusted", "1abc", "-x", "a b", "a/b", "a..b", "x\n", strings.Repeat("a", 33), "ünï"} {
		if _, err := SettingsFromEnv(dockerEnvWith(map[string]string{EnvDefaultTemplate: bad})); err == nil || !strings.Contains(err.Error(), "workspace.default_template must be a template name") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestTheDefaultTemplateMustBeInTheTemplatesFile(t *testing.T) {
	ts := tplsOf(t, `"claudecode"`) // its one template is "w"
	if err := CheckDefaultTemplate(Settings{}, ts); err != nil {
		t.Errorf("unset: %v", err)
	}
	if err := CheckDefaultTemplate(Settings{}, nil); err != nil {
		t.Errorf("unset, no file: %v", err)
	}
	if err := CheckDefaultTemplate(Settings{DefaultTemplate: "w"}, ts); err != nil {
		t.Errorf("a template of the file: %v", err)
	}
	if err := CheckDefaultTemplate(Settings{DefaultTemplate: "missing"}, ts); err == nil || !strings.Contains(err.Error(), "not in workspace.templates_file") {
		t.Errorf("a name that is not there: %v", err)
	}
	if err := CheckDefaultTemplate(Settings{DefaultTemplate: "w"}, nil); err == nil || !strings.Contains(err.Error(), "needs workspace.templates_file") {
		t.Errorf("no file: %v", err)
	}
}

func TestOnlyAnotherTemplateThanUntrustedTrustsBuildFiles(t *testing.T) {
	for name, want := range map[string]bool{"": false, "untrusted": false, "w": true, "go-worker": true, "untrusted2": true} {
		if got := DefaultTemplateTrustsBuildFiles(Settings{DefaultTemplate: name}); got != want {
			t.Errorf("%q: %v, want %v", name, got, want)
		}
	}
}
