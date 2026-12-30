package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/audit"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/overlay"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/kubernetes"
)

// K8S-6 (task #2660, ADR-038 A16 sections 4 and 7): the runtime of workspace.provider kubernetes. Cirak runs in the cluster: the API server is its pod's (KUBERNETES_SERVICE_HOST and
// _PORT), the CA and the token are its service account's files. The state directory holds the registry, the Bridge's ID and nothing of a workspace's files, which are on its claim.

// defaultServiceAccount is where the kubelet mounts a pod's service account.
const defaultServiceAccount = "/var/run/secrets/kubernetes.io/serviceaccount"

func openKubernetesRuntime(env func(string) string, uid int, s workspace.Settings, ts *workspace.Templates, d workspaceDeps) (*workspaceRuntime, error) {
	configured := s.StateDir
	real, err := filepath.EvalSymlinks(s.StateDir)
	if err != nil {
		return nil, fmt.Errorf("workspace.state_dir: %w", err)
	}
	s.StateDir = real
	id, err := ensureBridgeID(s.StateDir)
	if err != nil {
		return nil, fmt.Errorf("workspace.state_dir: %w", err)
	}
	cenv := os.Getenv
	if d.clusterEnv != nil {
		cenv = func(k string) string { return d.clusterEnv[k] }
	}
	host, port := cenv("KUBERNETES_SERVICE_HOST"), cenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return nil, errors.New("workspace.provider kubernetes: Cirak does not run in a cluster (KUBERNETES_SERVICE_HOST and KUBERNETES_SERVICE_PORT are not set)")
	}
	sa := d.serviceAccount
	if sa == "" {
		sa = defaultServiceAccount
	}
	client, err := kubernetes.NewClient("https://"+net.JoinHostPort(host, port), filepath.Join(sa, "ca.crt"), filepath.Join(sa, "token"))
	if err != nil {
		return nil, fmt.Errorf("workspace.provider kubernetes: %v", err)
	}
	store, err := overlay.Open(s.StateDir, overlay.Options{Writer: true})
	if err != nil {
		return nil, fmt.Errorf("workspace.state_dir: %v", err)
	}
	reg := workspace.NewRegistry(wsStateStore{store})
	maxWS, roots := lifecycle.DefaultMaxWorkspaces, map[string]string{}
	var lcfg *lifecycle.Config
	if cfg, _, lerr := lifecycleConfig(env, uid); lerr == nil && cfg != nil {
		lcfg = cfg
		maxWS = cfg.MaxWorkspaces
		for _, r := range cfg.Roots {
			if r.Template != "" {
				roots[r.Path] = r.Template
			}
		}
	}
	_ = maxWS // the kubernetes provider bounds its workspaces by the namespace's quota (A16 section 4)
	_, runMax, lerr := claudeLimits(env)
	if lerr != nil {
		store.Close()
		return nil, lerr
	}
	if runMax <= 0 {
		runMax = defaultClaudeRunMax
	}
	p, err := kubernetes.New(client, kubernetes.Config{BridgeID: id, Templates: ts, ProxyImage: s.EgressProxyImage, StorageClass: s.KubernetesStorageClass,
		RuntimeClass: s.KubernetesRuntimeClass, ClaudeRunMax: runMax, PartsImage: s.KubernetesPartsImage, PartsCopy: s.KubernetesPartsCopy})
	if err != nil {
		store.Close()
		return nil, fmt.Errorf("workspace.provider kubernetes: %v", err)
	}
	kp := &kubeProvider{Provider: p, state: s.StateDir}
	ens := newWorkspaceEnsurer(kp, id, s.StateDir, roots)
	life := newWorkspaceLife(lifeDeps{cfg: lcfg, provider: kp, records: reg, audit: workspaceAudit{audit.Default()}, startGuard: kubeSeedStartGuard(store, ens.boundIDs),
		templateIdle: templateIdleMinutes(ts)})
	ens.useStart(life.autostart)
	return &workspaceRuntime{provider: kp, registry: reg, store: store, bridgeID: id, state: s.StateDir, configured: configured, runMax: runMax, artifactDir: validArtifactDir(s),
		ensurer: ens, defaultTemplate: s.DefaultTemplate, templates: ts, life: life}, nil
}

// kubeProvider is the kubernetes provider as the Bridge's runtime holds it: its Claude spawner is given the pod's paths.
type kubeProvider struct {
	*kubernetes.Provider
	state string
}

func (k *kubeProvider) ClaudeSpawner(id workspace.ID) (runner.Spawner, error) {
	s, err := k.Provider.ClaudeSpawner(id)
	if err != nil {
		return nil, err
	}
	return kubeDirSpawner{inner: s, work: filepath.Join(k.state, string(id), "work")}, nil
}

// Attached is the people attached to the workspace (wslife.Humans). Cirak has no way for a person into a pod and cannot count one who came in by kubectl exec, so it never knows:
// "unsure", which holds the idle stop (HeldAttachedUnsure). The closed answer: a workspace is never stopped under a person.
func (k *kubeProvider) Attached(context.Context, workspace.ID) (int, bool, error) {
	return 0, false, nil
}

// kubeDirSpawner turns the run's host directory (<state>/<id>/work or below, exactly as the router admitted it) into the pod's (/work or below). Any other directory is refused before
// the spawner is asked.
type kubeDirSpawner struct {
	inner runner.Spawner
	work  string
}

// kubeDirRefused is the refusal of a directory that is not the workspace's own: before any exec, with the closed word of the router's own refusal (path).
type kubeDirRefused struct{}

func (kubeDirRefused) Error() string            { return "workspace: FORBIDDEN " + workspace.ReasonPath }
func (kubeDirRefused) StartRefusedWord() string { return workspace.ReasonPath }

func (k kubeDirSpawner) Start(sp runner.Spec) (runner.Child, error) {
	switch {
	case sp.Dir == k.work:
		sp.Dir = kubernetes.WorkDir
	case strings.HasPrefix(sp.Dir, k.work+"/") && filepath.Clean(sp.Dir) == sp.Dir:
		sp.Dir = kubernetes.WorkDir + strings.TrimPrefix(sp.Dir, k.work)
	default:
		return nil, kubeDirRefused{}
	}
	return k.inner.Start(sp)
}

// kubeSeedStartGuard is seedStartGuard with the registry as the marker (DQ-2633-2 (a)): a bound workspace starts by the lifecycle only when its seed is `done`; an unbound one is held
// only while it copies. An invalid ID, an unreadable registry or bound set refuse.
func kubeSeedStartGuard(store *overlay.Store, bound func(context.Context) (map[workspace.ID]bool, error)) func(context.Context, workspace.ID) error {
	return func(ctx context.Context, id workspace.ID) error {
		if !workspace.ValidID(string(id)) {
			return errNotSeeded
		}
		var set map[workspace.ID]bool
		if bound != nil {
			var err error
			if set, err = bound(ctx); err != nil {
				return errNotSeeded
			}
		}
		recs, err := store.WorkspaceRecords()
		if err != nil {
			return errNotSeeded
		}
		seedState := ""
		for _, r := range recs {
			if r.ID == string(id) {
				seedState = r.Seed
			}
		}
		if seedState == "copying" || set[id] && seedState != "done" {
			return errNotSeeded
		}
		return nil
	}
}
