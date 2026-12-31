package kubernetes

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// Kind is the provider's name.
const Kind = "kubernetes"

// Config is the provider's configuration.
type Config struct {
	// BridgeID is the value of the cirak.dev/bridge label (the Bridge's identity, as the Docker provider's cirak.bridge): 32 lower-case hex.
	BridgeID  string
	Templates *workspace.Templates
	// ProxyImage is the egress proxy's image, pinned by digest; a template with egress hosts is refused without it.
	ProxyImage string
	// StorageClass names the claims' StorageClass; empty is the cluster's default.
	StorageClass string
	// RuntimeClass names the workspace pods' RuntimeClass (gVisor, F10) when the person sets it; never assumed. A pod naming one that is absent fails (F9) and Start says so.
	RuntimeClass string
	// Command and ProxyCommand replace the images' own entrypoints; nil keeps them. The kind job sets them for its stand-in images.
	Command, ProxyCommand []string
	// Wait bounds how long Start and Stop wait for a pod to run or to be gone; 0 is 2 minutes. Poll is the interval of that wait; 0 is one second.
	Wait, Poll time.Duration
	// ExecTimeout bounds one Exec (R2592-C P3-1): a stream that says nothing ends there; 0 is 10 minutes. The output is the caller's writers', bounded by the caller.
	ExecTimeout time.Duration
	// ClaudeRunMax is a Claude run's deadline, which the wrapper enforces in the pod (K8S-5); 0 refuses every Claude run.
	ClaudeRunMax time.Duration
	// ReapWitness answers, from outside the workspace container, whether no process of a Claude run that ended is left in the pod. nil: no run is ever proven ended (its guard stays
	// held); Kubernetes has no such list of its own (DQ-2640-1).
	ReapWitness func(context.Context, workspace.ID) (bool, error)
	// WrapperPath and ClaudePath are where the pod has the wrapper and the CLI; empty is the paths of the volume of Cirak's parts (/opt/cirak/bin). The kind job sets them for
	// the parts it streams into the pod (where a pod gets the parts from is DQ-2640-2).
	WrapperPath, ClaudePath string
	// PartsImage is Cirak's parts as an OCI image pinned by digest (K8S-6b, D201): its /bin holds cirak-ws-run and claude. Set, the workspace pod gets them read-only at /opt/cirak
	// from an image volume (DQ-2640-2 (a)), or with PartsCopy from an init container that copies them into an emptyDir (b), and a witness container from the same image (DQ-2640-1 (a)).
	// Empty: no parts and no witness, and no Claude run is ever proven.
	PartsImage string
	PartsCopy  bool
	// WitnessImage and WitnessCommand replace the witness's image (PartsImage) and command (`/bin/cirak-ws-run idle`); WitnessLister its list command (`/bin/cirak-ws-run
	// processes`). The kind job sets them for its stand-in image, into whose /tmp it streams the real wrapper.
	WitnessImage   string
	WitnessCommand []string
	WitnessLister  []string
}

var (
	bridgePattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
	imagePattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:-]*@sha256:[0-9a-f]{64}$`)
	classPattern  = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)
)

// Provider is the kubernetes provider.
type Provider struct {
	c   *Client
	cfg Config

	runMu sync.Mutex
	runs  map[workspace.ID]int // the Claude runs each workspace has now
}

var _ workspace.Provider = (*Provider)(nil)

// New checks the configuration; it contacts nothing.
func New(c *Client, cfg Config) (*Provider, error) {
	if cfg.WitnessImage == "" {
		cfg.WitnessImage = cfg.PartsImage
	}
	if len(cfg.WitnessCommand) == 0 {
		cfg.WitnessCommand = []string{partsBin + "/cirak-ws-run", wsrun.IdleCommand}
	}
	if len(cfg.WitnessLister) == 0 {
		cfg.WitnessLister = []string{partsBin + "/cirak-ws-run", wsrun.WitnessCommand}
	}
	if cfg.WrapperPath == "" {
		cfg.WrapperPath = docker.WrapperPath
	}
	if cfg.ClaudePath == "" {
		cfg.ClaudePath = docker.ClaudePath
	}
	switch {
	case c == nil:
		return nil, errors.New("kubernetes: no client")
	case !bridgePattern.MatchString(cfg.BridgeID):
		return nil, errors.New("kubernetes: the Bridge id must be 32 lower-case hex")
	case cfg.Templates == nil:
		return nil, errors.New("kubernetes: no templates")
	case !cleanAbs(cfg.WrapperPath) || !cleanAbs(cfg.ClaudePath):
		return nil, errors.New("kubernetes: the wrapper's and the CLI's paths must be absolute and clean")
	case cfg.PartsImage != "" && !imagePattern.MatchString(cfg.PartsImage), cfg.WitnessImage != "" && !imagePattern.MatchString(cfg.WitnessImage):
		return nil, errors.New("kubernetes: the parts image and the witness image must be pinned by digest")
	case cfg.ProxyImage != "" && !imagePattern.MatchString(cfg.ProxyImage):
		return nil, errors.New("kubernetes: the proxy image must be pinned by digest")
	case cfg.StorageClass != "" && !classPattern.MatchString(cfg.StorageClass), cfg.RuntimeClass != "" && !classPattern.MatchString(cfg.RuntimeClass):
		return nil, errors.New("kubernetes: a class name must be a DNS subdomain")
	}
	if cfg.Wait <= 0 {
		cfg.Wait = 2 * time.Minute
	}
	if cfg.Poll <= 0 {
		cfg.Poll = time.Second
	}
	if cfg.ExecTimeout <= 0 {
		cfg.ExecTimeout = 10 * time.Minute
	}
	p := &Provider{c: c, cfg: cfg}
	if p.cfg.ReapWitness == nil && p.cfg.WitnessImage != "" { // K8S-6b: the pod's own witness is the proof
		p.cfg.ReapWitness = p.podWitness
	}
	return p, nil
}

func (p *Provider) Kind() string { return Kind }

func invalid(reason string) error {
	return &workspace.Error{Code: workspace.CodeInvalid, Reason: reason}
}

func notBuilt() error {
	return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonNotBuilt}
}

// template is the spec's template, refused when it is unknown, names no pinned image, or has egress hosts and there is no proxy image.
func (p *Provider) template(name string) (workspace.Template, []string, error) {
	t, ok := p.cfg.Templates.Lookup(name)
	if !ok || !imagePattern.MatchString(t.Image) {
		return workspace.Template{}, nil, invalid(workspace.ReasonInvalidSpec)
	}
	hosts := docker.ProxyHosts(t)
	if len(hosts) > 0 && p.cfg.ProxyImage == "" {
		return workspace.Template{}, nil, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonProxy}
	}
	return t, hosts, nil
}

// Create makes the workspace's claim, and nothing else: no pod runs until Start. Idempotent by ID; the same ID with another template or root is refused.
func (p *Provider) Create(ctx context.Context, spec workspace.Spec) (workspace.Workspace, error) {
	if !workspace.ValidID(string(spec.ID)) || spec.Template == "" || len(spec.Root) > 1024 {
		return workspace.Workspace{}, invalid(workspace.ReasonInvalidSpec)
	}
	t, _, err := p.template(spec.Template)
	if err != nil {
		return workspace.Workspace{}, err
	}
	err = p.c.do(ctx, http.MethodPost, objectPath("persistentvolumeclaims", ""), nil, claimBody(spec, t, p.cfg.BridgeID, p.cfg.StorageClass), nil)
	if statusOf(err) == http.StatusConflict {
		cl, gerr := p.claim(ctx, spec.ID)
		if gerr != nil {
			return workspace.Workspace{}, gerr
		}
		a := cl.Metadata.Annotations
		if a[AnnotationTemplate] != spec.Template || a[AnnotationRoot] != spec.Root || a[AnnotationWorker] != spec.Worker {
			return workspace.Workspace{}, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonSpecConflict}
		}
		err = nil
	}
	if err != nil {
		return workspace.Workspace{}, failed(err)
	}
	st, err := p.Status(ctx, spec.ID)
	if err != nil {
		return workspace.Workspace{}, err
	}
	return workspace.Workspace{ID: spec.ID, Root: spec.Root, Template: spec.Template, Worker: spec.Worker, Kind: Kind, Status: st, Binding: spec.Binding}, nil
}

// failed keeps a closed workspace.Error as it is and turns any other into workspace_unavailable.
func failed(err error) error {
	var we *workspace.Error
	if errors.As(err, &we) {
		return err
	}
	return unavailable()
}

// claim is the workspace's claim, refused as unknown when it is absent or not this Bridge's.
func (p *Provider) claim(ctx context.Context, id workspace.ID) (object, error) {
	if !workspace.ValidID(string(id)) {
		return object{}, invalid(workspace.ReasonUnknown)
	}
	var o object
	err := p.c.do(ctx, http.MethodGet, objectPath("persistentvolumeclaims", claimName(id)), nil, nil, &o)
	switch {
	case isNotFound(err):
		return object{}, invalid(workspace.ReasonUnknown)
	case err != nil:
		return object{}, unavailable()
	case !o.ours(id, p.cfg.BridgeID, ComponentStorage):
		return object{}, invalid(workspace.ReasonUnknown)
	}
	return o, nil
}

// pod reads one pod; found is false when it is absent. A pod of the name that is not this Bridge's is an error: it is never used, never deleted.
func (p *Provider) pod(ctx context.Context, id workspace.ID, name, component string) (object, bool, error) {
	var o object
	err := p.c.do(ctx, http.MethodGet, objectPath("pods", name), nil, nil, &o)
	switch {
	case isNotFound(err):
		return object{}, false, nil
	case err != nil:
		return object{}, false, unavailable()
	case !o.ours(id, p.cfg.BridgeID, component):
		return object{}, false, unavailable()
	}
	return o, true, nil
}

// Start makes the workspace's pods: the proxy first (its address is the workspace pod's HTTPS proxy), then the workspace pod, and waits until the workspace pod runs.
func (p *Provider) Start(ctx context.Context, id workspace.ID) error {
	cl, err := p.claim(ctx, id)
	if err != nil {
		return err
	}
	t, hosts, err := p.template(cl.Metadata.Annotations[AnnotationTemplate])
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, p.cfg.Wait)
	defer cancel()
	if err := p.ensureSettings(ctx, id); err != nil {
		return err
	}
	proxyIP := ""
	if len(hosts) > 0 {
		if err := p.ensureSecret(ctx, id); err != nil {
			return err
		}
		o, err := p.ensurePod(ctx, id, proxyName(id), ComponentProxy, func() map[string]any { return proxyBody(id, p.cfg.BridgeID, p.cfg, hosts) }, "")
		if err != nil {
			return err
		}
		proxyIP = o.Status.PodIP
	}
	_, err = p.ensurePod(ctx, id, podName(id), ComponentWorkspace, func() map[string]any {
		return workspaceBody(id, p.cfg.BridgeID, p.cfg, t, limitsOf(cl.Metadata.Annotations), proxyIP)
	}, proxyIP)
	return err
}

// ensureSettings makes the workspace's pinned files when they are absent (K8S-5). One of the name that is not this Bridge's is never used; one whose content is not this version's is made
// again (the Role has no update), so a Bridge that renders another git configuration gives it to the next start.
func (p *Provider) ensureSettings(ctx context.Context, id workspace.ID) error {
	var o struct {
		object
		Data map[string]string `json:"data"`
	}
	err := p.c.do(ctx, http.MethodGet, objectPath("secrets", settingsName(id)), nil, nil, &o)
	switch {
	case err == nil && !o.ours(id, p.cfg.BridgeID, ComponentSettings), err != nil && !isNotFound(err):
		return unavailable()
	case err == nil && sameData(o.Data, settingsData()):
		return nil
	case err == nil:
		if err := p.c.do(ctx, http.MethodDelete, objectPath("secrets", settingsName(id)), nil, nil, nil); err != nil && !isNotFound(err) {
			return unavailable()
		}
	}
	if err := p.c.do(ctx, http.MethodPost, objectPath("secrets", ""), nil, settingsBody(id, p.cfg.BridgeID), nil); err != nil && statusOf(err) != http.StatusConflict {
		return failed(err)
	}
	return nil
}

// sameData compares a Secret's data as the API server gives it back (base64) with the plain values.
func sameData(got, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		b, err := base64.StdEncoding.DecodeString(got[k])
		if err != nil || string(b) != v {
			return false
		}
	}
	return true
}

// ensureSecret makes the workspace's credential at its proxy when it is absent (D195 (3)); one of the name that is not this Bridge's is never used.
func (p *Provider) ensureSecret(ctx context.Context, id workspace.ID) error {
	var o object
	err := p.c.do(ctx, http.MethodGet, objectPath("secrets", secretName(id)), nil, nil, &o)
	switch {
	case err == nil && o.ours(id, p.cfg.BridgeID, ComponentSecret):
		return nil
	case err == nil, !isNotFound(err):
		return unavailable()
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return unavailable()
	}
	err = p.c.do(ctx, http.MethodPost, objectPath("secrets", ""), nil, secretBody(id, p.cfg.BridgeID, hex.EncodeToString(b[:])), nil)
	switch {
	case err == nil:
		return nil
	case statusOf(err) != http.StatusConflict:
		return failed(err)
	}
	// a 409: another call made it between the read and the create; the winner is used only when it passes the same test (R2592-C2 P3-3)
	var won object
	if err := p.c.do(ctx, http.MethodGet, objectPath("secrets", secretName(id)), nil, nil, &won); err != nil || !won.ours(id, p.cfg.BridgeID, ComponentSecret) {
		return unavailable()
	}
	return nil
}

// ensurePod makes the pod if it is absent, makes it again if it ended or was made for another proxy address, and waits until it runs with an address.
func (p *Provider) ensurePod(ctx context.Context, id workspace.ID, name, component string, body func() map[string]any, proxyIP string) (object, error) {
	for {
		o, found, err := p.pod(ctx, id, name, component)
		if err != nil {
			return object{}, err
		}
		switch {
		case !found:
			if err := p.c.do(ctx, http.MethodPost, objectPath("pods", ""), nil, body(), nil); err != nil && statusOf(err) != http.StatusConflict {
				return object{}, failed(err)
			}
		case o.Metadata.DeletionTimestamp != nil: // a pod that is going: wait for it to be gone
		case o.Status.Phase == "Failed" || o.Status.Phase == "Succeeded" || component == ComponentWorkspace && o.Metadata.Annotations[AnnotationProxy] != proxyIP:
			if err := p.c.do(ctx, http.MethodDelete, objectPath("pods", name), nil, nil, nil); err != nil && !isNotFound(err) {
				return object{}, failed(err)
			}
		case o.Status.Phase == "Running" && o.Status.PodIP != "" && validIP(o.Status.PodIP):
			return o, nil
		}
		if err := p.sleep(ctx); err != nil {
			return object{}, err
		}
	}
}

func validIP(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && !a.IsUnspecified() && !a.IsLoopback()
}

func (p *Provider) sleep(ctx context.Context) error {
	t := time.NewTimer(p.cfg.Poll)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return unavailable()
	case <-t.C:
		return nil
	}
}

// Stop deletes the workspace pod and its proxy and waits until both are gone; the claim, its files, stays.
func (p *Provider) Stop(ctx context.Context, id workspace.ID) error {
	if _, err := p.claim(ctx, id); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, p.cfg.Wait)
	defer cancel()
	for _, x := range []struct{ name, component string }{{podName(id), ComponentWorkspace}, {proxyName(id), ComponentProxy}} {
		for {
			o, found, err := p.pod(ctx, id, x.name, x.component)
			if err != nil {
				return err
			}
			if !found {
				break
			}
			if o.Metadata.DeletionTimestamp == nil {
				if err := p.c.do(ctx, http.MethodDelete, objectPath("pods", x.name), nil, nil, nil); err != nil && !isNotFound(err) {
					return failed(err)
				}
			}
			if err := p.sleep(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

// Status is the workspace pod's: absent or going is stopped, running and ready is running, pending is creating, ended is failed.
func (p *Provider) Status(ctx context.Context, id workspace.ID) (workspace.Status, error) {
	if _, err := p.claim(ctx, id); err != nil {
		return workspace.StatusUnknown, err
	}
	o, found, err := p.pod(ctx, id, podName(id), ComponentWorkspace)
	if err != nil {
		return workspace.StatusUnknown, err
	}
	return statusOfPod(o, found), nil
}

func statusOfPod(o object, found bool) workspace.Status {
	switch {
	case !found || o.Metadata.DeletionTimestamp != nil:
		return workspace.StatusStopped
	case o.Status.Phase == "Running" && o.ready():
		return workspace.StatusRunning
	case o.Status.Phase == "Pending" || o.Status.Phase == "Running":
		return workspace.StatusCreating
	case o.Status.Phase == "Failed" || o.Status.Phase == "Succeeded":
		return workspace.StatusFailed
	}
	return workspace.StatusUnknown
}

// List is every workspace this Bridge labelled: its claims, with the status of their pods. Two calls, whatever the number of workspaces.
func (p *Provider) List(ctx context.Context) ([]workspace.Workspace, error) {
	var claims, pods objectList
	sel := url.Values{"labelSelector": {LabelBridge + "=" + p.cfg.BridgeID + "," + LabelComponent + "=" + ComponentStorage}}
	if err := p.c.do(ctx, http.MethodGet, objectPath("persistentvolumeclaims", ""), sel, nil, &claims); err != nil {
		return nil, unavailable()
	}
	sel = url.Values{"labelSelector": {LabelBridge + "=" + p.cfg.BridgeID + "," + LabelComponent + "=" + ComponentWorkspace}}
	if err := p.c.do(ctx, http.MethodGet, objectPath("pods", ""), sel, nil, &pods); err != nil {
		return nil, unavailable()
	}
	byID := map[string]object{}
	for _, o := range pods.Items {
		byID[o.Metadata.Labels[LabelWorkspace]] = o
	}
	var out []workspace.Workspace
	for _, c := range claims.Items {
		id := workspace.ID(c.Metadata.Labels[LabelWorkspace])
		if !workspace.ValidID(string(id)) || !c.ours(id, p.cfg.BridgeID, ComponentStorage) || c.Metadata.Name != claimName(id) {
			continue
		}
		o, found := byID[string(id)]
		if found && (!o.ours(id, p.cfg.BridgeID, ComponentWorkspace) || o.Metadata.Name != podName(id)) {
			found = false
		}
		a := c.Metadata.Annotations
		out = append(out, workspace.Workspace{ID: id, Root: a[AnnotationRoot], Template: a[AnnotationTemplate], Worker: a[AnnotationWorker], Kind: Kind, Status: statusOfPod(o, found),
			Binding: bindingOf(a)})
	}
	return out, nil
}

// Exec runs argv in the running workspace pod, in /work, through pods/exec; stdout and stderr go to the writers, and the command's exit code is returned. No stdin, no TTY.
func (p *Provider) Exec(ctx context.Context, id workspace.ID, argv []string, stdout, stderr io.Writer) (int, error) {
	if len(argv) == 0 || len(argv) > 256 {
		return -1, invalid(workspace.ReasonInvalidSpec)
	}
	if _, err := p.claim(ctx, id); err != nil {
		return -1, err
	}
	o, found, err := p.pod(ctx, id, podName(id), ComponentWorkspace)
	if err != nil {
		return -1, err
	}
	if !found || o.Metadata.DeletionTimestamp != nil || o.Status.Phase != "Running" {
		return -1, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonUnavailable}
	}
	ctx, cancel := context.WithTimeout(ctx, p.cfg.ExecTimeout)
	defer cancel()
	code, err := p.c.exec(ctx, podName(id), "workspace", argv, nil, stdout, stderr)
	if err != nil {
		return -1, unavailable()
	}
	return code, nil
}

// Archive, Delete and OpenCode come after K8S-6 (ADR-038 A16 section 7); Claude is claude.go (K8S-5).
func (p *Provider) Archive(context.Context, workspace.ID, workspace.ArtifactSink) (workspace.Receipt, error) {
	return workspace.Receipt{}, notBuilt()
}
func (p *Provider) Delete(context.Context, workspace.ID, workspace.Receipt) error { return notBuilt() }
func (p *Provider) OpenCode(context.Context, workspace.ID) (workspace.Endpoint, error) {
	return workspace.Endpoint{}, notBuilt()
}

func cleanAbs(p string) bool { return path.IsAbs(p) && path.Clean(p) == p }
