package kubernetes

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

const testParts = "registry.example/parts@sha256:4444444444444444444444444444444444444444444444444444444444444444"

func containerNamed(pod map[string]any, list, name string) map[string]any {
	l, _ := dig(pod, "spec", list).([]any)
	for _, c := range l {
		if dig(c, "name") == name {
			return c.(map[string]any)
		}
	}
	return nil
}

func volumeNamed(pod map[string]any, name string) map[string]any {
	l, _ := dig(pod, "spec", "volumes").([]any)
	for _, v := range l {
		if dig(v, "name") == name {
			return v.(map[string]any)
		}
	}
	return nil
}

func mountAt(c map[string]any, path string) map[string]any {
	l, _ := dig(c, "volumeMounts").([]any)
	for _, m := range l {
		if dig(m, "mountPath") == path {
			return m.(map[string]any)
		}
	}
	return nil
}

// K8S-6b (task #2660, D201): with the parts image set, the workspace pod shares its process namespace with a witness container under another uid, read-only, with nothing of the
// workspace mounted; the wrapper and the CLI come from the parts image as an image volume, read-only at /opt/cirak (DQ-2640-2 (a)), or, without image volumes, from an init container
// that copies them from the same image (b).
func TestTheWorkspacePodHasAWitnessAndThePartsFromTheirImage(t *testing.T) {
	for _, copyMode := range []bool{false, true} {
		r := newRig(t, func(c *Config) { c.PartsImage, c.PartsCopy = testParts, copyMode })
		ctx := context.Background()
		if _, err := r.p.Create(ctx, spec(wsA, "offline")); err != nil {
			t.Fatal(err)
		}
		if err := r.p.Start(ctx, wsA); err != nil {
			t.Fatal(err)
		}
		pod := r.f.object("pods", podName(wsA))
		if dig(pod, "spec", "shareProcessNamespace") != true {
			t.Errorf("copy %v: the process namespace is not shared", copyMode)
		}
		w := containerNamed(pod, "containers", "witness")
		if w == nil || dig(w, "image") != testParts || strings.Join(toStrings(dig(w, "command")), " ") != "/bin/cirak-ws-run idle" ||
			dig(w, "securityContext", "runAsUser") != float64(WitnessUID) || dig(w, "securityContext", "runAsGroup") != float64(WitnessUID) ||
			dig(w, "securityContext", "readOnlyRootFilesystem") != true || dig(w, "securityContext", "allowPrivilegeEscalation") != false {
			t.Fatalf("copy %v: the witness %v", copyMode, w)
		}
		if l, _ := dig(w, "volumeMounts").([]any); len(l) != 1 || dig(l[0], "mountPath") != "/tmp" || dig(volumeNamed(pod, dig(l[0], "name").(string)), "emptyDir", "medium") != "Memory" {
			t.Errorf("copy %v: the witness mounts %v; only its own /tmp", copyMode, dig(w, "volumeMounts"))
		}
		ws := containerNamed(pod, "containers", "workspace")
		m := mountAt(ws, docker.AppsMount)
		if m == nil || dig(m, "readOnly") != true {
			t.Fatalf("copy %v: the parts mount %v", copyMode, m)
		}
		v := volumeNamed(pod, dig(m, "name").(string))
		init := containerNamed(pod, "initContainers", "parts")
		if !copyMode {
			if dig(v, "image", "reference") != testParts || dig(v, "image", "pullPolicy") != "IfNotPresent" || init != nil {
				t.Errorf("the image volume %v (init %v)", v, init)
			}
		} else {
			if dig(v, "emptyDir") == nil || init == nil || dig(init, "image") != testParts ||
				strings.Join(toStrings(dig(init, "command")), " ") != "/bin/cirak-ws-run copy-parts /bin /parts/bin" || dig(mountAt(init, "/parts"), "name") != dig(m, "name") {
				t.Errorf("the copy: volume %v init %v", v, init)
			}
		}
	}
	// without the parts image the pod is as before: no witness, no parts
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "offline")); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	pod := r.f.object("pods", podName(wsA))
	if dig(pod, "spec", "shareProcessNamespace") != nil || containerNamed(pod, "containers", "witness") != nil || mountAt(containerNamed(pod, "containers", "workspace"), docker.AppsMount) != nil {
		t.Error("a pod without the parts image has a witness or parts")
	}
	if _, err := New(r.f.client(func() (string, error) { return "t", nil }), Config{BridgeID: testBridge, Templates: templates(t), PartsImage: "registry.example/parts:latest"}); err == nil {
		t.Error("a parts image without a digest")
	}
	if _, err := New(r.f.client(func() (string, error) { return "t", nil }), Config{BridgeID: testBridge, Templates: templates(t), PartsImage: "registry.example/parts:latest", WitnessImage: testParts}); err == nil {
		t.Error("a parts image without a digest, beside a pinned witness image")
	}
	if _, err := New(r.f.client(func() (string, error) { return "t", nil }), Config{BridgeID: testBridge, Templates: templates(t), WitnessImage: "registry.example/w:1"}); err == nil {
		t.Error("a witness image without a digest")
	}
}

// The witness's answer is the proof (D201): the run is proven ended only when no process of the workspace's uid is left to the pod's init, which is where whatever a run leaves behind goes
// once its wrapper has ended, and the list shows the shared namespace (the init, and a workspace process whose parent is outside it). Anything else, or no answer, is "not proven".
func TestTheWitnessAnswerIsTheProofThatARunEnded(t *testing.T) {
	ok := `{"metadata":{},"status":"Success"}`
	ws, wit := strconv.Itoa(WorkspaceUID), strconv.Itoa(WitnessUID)
	cases := []struct {
		name   string
		out    string
		status string
		want   bool
	}{
		{"nothing left", "1 0 65535 S 1 10\n8 0 " + ws + " S 1 20\n9 0 " + wit + " S 1 30\n", ok, true},
		{"another run is live", "1 0 65535 S 1 10\n8 0 " + ws + " S 1 20\n40 0 " + ws + " S 1 50\n41 40 " + ws + " S 2 51\n", ok, true},
		{"a process left to the init", "1 0 65535 S 1 10\n8 0 " + ws + " S 1 20\n40 1 " + ws + " S 1 50\n", ok, false},
		{"a zombie left to the init", "1 0 65535 S 1 10\n40 1 " + ws + " Z 1 50\n", ok, false},
		{"the init has the workspace's uid", "1 0 " + ws + " S 1 10\n8 0 " + ws + " S 1 20\n", ok, true},
		{"no pod init", "8 0 " + ws + " S 1 20\n", ok, false},
		{"an init that is not the namespace's", "1 5 65535 S 1 10\n8 0 " + ws + " S 1 20\n", ok, false},
		{"the witness sees only itself", "1 0 " + wit + " S 1 10\n5 1 " + wit + " S 1 20\n", ok, false},
		{"only the init has the workspace's uid", "1 0 " + ws + " S 1 10\n9 0 " + wit + " S 1 30\n", ok, false},
		{"not a list", "1 0 65535 S 1\n", ok, false},
		{"an answer too long", strings.Repeat("1 0 65535 S 1 10\n", maxWitnessAnswer/17+1), ok, false},
		{"the lister failed", "1 0 65535 S 1 10\n", `{"metadata":{},"status":"Failure","reason":"NonZeroExitCode","details":{"causes":[{"reason":"ExitCode","message":"1"}]}}`, false},
	}
	for _, c := range cases {
		r := newRig(t, func(cfg *Config) { cfg.PartsImage = testParts })
		var argv []string
		r.f.witness = func(pod string, a []string) (string, string) {
			if pod != podName(wsA) {
				return "", `{"status":"Failure"}`
			}
			argv = a
			return c.out, c.status
		}
		got, err := r.p.cfg.ReapWitness(context.Background(), wsA)
		if got != c.want || (err == nil) != c.want {
			t.Errorf("%s: %v %v", c.name, got, err)
		}
		if strings.Join(argv, " ") != "/bin/cirak-ws-run processes" {
			t.Errorf("%s: the witness was asked %q", c.name, argv)
		}
	}
	// a ReapWitness of the operator's stays theirs; without a witness image there is none
	mine := func(context.Context, workspace.ID) (bool, error) { return true, nil }
	if r := newRig(t, func(cfg *Config) { cfg.PartsImage, cfg.ReapWitness = testParts, mine }); func() bool { ok, _ := r.p.cfg.ReapWitness(context.Background(), wsA); return !ok }() {
		t.Error("the operator's witness was replaced")
	}
	if r := newRig(t, nil); r.p.cfg.ReapWitness != nil {
		t.Error("a witness without a witness image")
	}
}

// The witness's answer is read up to its bound and no further: what is past it fails the write, so the exec fails, rather than a cut list being read as a whole one.
func TestTheWitnessAnswerIsBounded(t *testing.T) {
	var b strings.Builder
	l := &limited{w: &b, n: 5}
	if n, err := l.Write([]byte("abc")); n != 3 || err != nil {
		t.Fatal(n, err)
	}
	if _, err := l.Write([]byte("def")); err == nil || b.String() != "abc" {
		t.Errorf("past the bound: %v %q", err, b.String())
	}
	if n, err := l.Write([]byte("de")); n != 2 || err != nil || b.String() != "abcde" {
		t.Errorf("up to the bound: %d %v %q", n, err, b.String())
	}
}
