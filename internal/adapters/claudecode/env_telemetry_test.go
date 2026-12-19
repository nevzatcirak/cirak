package claudecode

import (
	"slices"
	"testing"
)

// D88 (live probe u): DISABLE_TELEMETRY=1 alone stopped the claude.ai plugin sync, so a worker run with harness.claude.worker_account_extensions on does not
// carry it; the other three individual switches and every common switch stay. Every other run kind keeps exactly its environment.
// The table asserts the exact set of the five telemetry-related switches per run kind (the order and the rest of the list are pinned by the closed-list
// tests of worker_test.go).
func TestEnvTelemetrySwitchesPerRunKind(t *testing.T) {
	const (
		umbrella = "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1"
		tele     = "DISABLE_TELEMETRY=1"
		errRep   = "DISABLE_ERROR_REPORTING=1"
		fbCmd    = "DISABLE_FEEDBACK_COMMAND=1"
		survey   = "CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY=1"
	)
	watched := []string{umbrella, tele, errRep, fbCmd, survey}
	common := []string{"DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1"}
	on := WorkerEnvOf(wkRun(t))
	on.AccountExtensions = true
	off := WorkerEnvOf(wkRun(t))
	cfgDir := wkBase + "/b"
	base := EnvConfig{Home: wkHome, Lang: "C.UTF-8"}
	cases := []struct {
		name string
		c    EnvConfig
		want []string // the watched switches present, in watched order
	}{
		{"plain run", base, []string{umbrella}},
		{"single_user", EnvConfig{Home: wkHome, Lang: "C.UTF-8", SingleUser: true}, []string{umbrella}},
		{"worker without account extensions", EnvConfig{Home: wkHome, Lang: "C.UTF-8", Worker: off}, []string{umbrella}},
		{"worker with account extensions", EnvConfig{Home: wkHome, Lang: "C.UTF-8", Worker: on}, []string{errRep, fbCmd, survey}},
		{"create, opt-in off", EnvConfig{Home: wkHome, Lang: "C.UTF-8", SingleUser: true, CreateConfigDir: cfgDir}, []string{umbrella}},
		{"create, opt-in on", EnvConfig{Home: wkHome, Lang: "C.UTF-8", SingleUser: true, CreateConfigDir: cfgDir, CreateAccountExtensions: true}, []string{errRep, fbCmd, survey}},
	}
	for _, tc := range cases {
		env, err := ScrubEnv([]string{"DISABLE_TELEMETRY=1"}, tc.c)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		var got []string
		for _, w := range watched {
			if slices.Contains(env, w) {
				got = append(got, w)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: switches %q, want %q (env %q)", tc.name, got, tc.want, env)
		}
		for _, k := range common {
			if !slices.Contains(env, k) {
				t.Errorf("%s: common switch %s missing in %q", tc.name, k, env)
			}
		}
	}
}
