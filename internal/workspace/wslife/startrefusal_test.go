package wslife

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// FIX-G1 (task #2170): a closed refusal of the provider's Start (workspace_host_full with its numbers, workspace_quota, workspace_disk_full, workspace_work_old, ...) reaches the person through every
// way a start is asked (a prompt's autostart, the console's Start, a wake) as itself and with its numbers; an open error stays workspace_unavailable; the audit line keeps a closed word and never the text of an error.

func hostFull() *workspace.Error {
	return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonHostFull, Detail: &reasontext.Detail{Used: 512, Own: 512, Bound: 768, Names: []string{"first"}}}
}

func TestAClosedRefusalOfTheProvidersStartReachesThePersonThroughEveryWayToAsk(t *testing.T) {
	ways := map[string]func(w *world) error{
		"a prompt (autostart)": func(w *world) error {
			return w.m.Prompt(context.Background(), wsA, func(context.Context) error { t.Fatal("the prompt was sent"); return nil })
		},
		"the console's Start": func(w *world) error { return w.m.StartNow(context.Background(), wsA) },
	}
	for name, ask := range ways {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, Config{})
			w.add(wsA, workspace.StatusStopped, time.Hour)
			w.startErr = hostFull()
			err := ask(w)
			wantReason(t, err, workspace.CodeUpstream, workspace.ReasonHostFull)
			var we *workspace.Error
			if !errors.As(err, &we) || we.Detail == nil || we.Detail.Bound != 768 || we.Detail.Own != 512 || len(we.Detail.Names) != 1 {
				t.Fatalf("the numbers are lost: %#v", err)
			}
			if got := w.audit[len(w.audit)-1]; got != "result start failed start_refused_workspace_host_full" {
				t.Fatalf("audit %q", w.audit)
			}
			if w.status_(wsA) != workspace.StatusStopped {
				t.Fatalf("status %s: a refused start leaves the workspace stopped", w.status_(wsA))
			}
		})
	}
}

func TestAClosedRefusalOfTheProvidersStartIsKeptForEveryReasonButOpenErrorsStayUnavailable(t *testing.T) {
	for _, reason := range []string{workspace.ReasonQuota, workspace.ReasonWorkOld, workspace.ReasonImage} {
		w := newWorld(t, Config{})
		w.add(wsA, workspace.StatusStopped, time.Hour)
		w.startErr = &workspace.Error{Code: workspace.CodeUpstream, Reason: reason}
		wantReason(t, w.m.StartNow(context.Background(), wsA), workspace.CodeUpstream, reason)
	}
	secret := "dial unix /run/user/1000/docker.sock: permission denied for token abc123"
	for name, open := range map[string]error{
		"a plain error":                            errors.New(secret),
		"the unavailable reason":                   &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonUnavailable},
		"a workspace error with no reason":         &workspace.Error{Code: workspace.CodeUpstream},
		"a reason that is text, not a closed word": &workspace.Error{Code: workspace.CodeUpstream, Reason: "Daemon said: " + secret},
		"a wrapped plain error":                    errors.Join(errors.New(secret), errors.New("x")),
	} {
		w := newWorld(t, Config{})
		w.add(wsA, workspace.StatusStopped, time.Hour)
		w.startErr = open
		err := w.m.StartNow(context.Background(), wsA)
		wantReason(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
		for _, l := range w.audit {
			if strings.Contains(l, "abc123") || strings.Contains(l, "docker.sock") || strings.Contains(l, "Daemon") {
				t.Fatalf("%s: the audit says the text of an error: %q", name, l)
			}
		}
		if got := w.audit[len(w.audit)-1]; got != "result start failed start_failed" {
			t.Fatalf("%s: audit %q", name, w.audit)
		}
		if strings.Contains(err.Error(), "abc123") {
			t.Fatalf("%s: the error says the text of the daemon's error: %v", name, err)
		}
	}
}

func TestAWakeKeepsAClosedRefusalOfTheStartToo(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusDormant, time.Hour)
	w.startErr = hostFull()
	err := w.m.Wake(context.Background(), wsA)
	wantReason(t, err, workspace.CodeUpstream, workspace.ReasonHostFull)
}
