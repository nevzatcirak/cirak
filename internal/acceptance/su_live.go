//go:build unix

package acceptance

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// SULiveOptions are the flags of the operator-run single-user canary (cmd/hb-claude-acceptance -single-user).
type SULiveOptions struct {
	Command, Home, Root string
	CanaryDir, SinkAddr string
	Out                 string // the evidence file ("" = the writer given to RunSingleUser)
	MaxRuns, MaxTurns   int
}

// suCallerUID is the caller's uid; tests replace it so that the guards behind the root refusal are exercised when the suite itself
// runs as root (production code never sets it).
var suCallerUID = func() uint32 { return uint32(os.Getuid()) }

// RunSingleUser validates everything BEFORE anything is created (an invalid configuration, a root caller, a command that
// fails the single-user command check or an unsafe home leaves no evidence file and no decoy behind), then runs the
// single-user canary as the CALLER (the throwaway user) in the caller's own HOME with the caller's own claude. It returns
// the process exit code: 0 PASS, 1 FAIL, 2 refused, 3 INCOMPLETE.
func RunSingleUser(ctx context.Context, o SULiveOptions, stdout, stderr io.Writer) int {
	uid := suCallerUID()
	cfg := SUConfig{Command: o.Command, Home: o.Home, Root: o.Root, CanaryDir: o.CanaryDir, UID: uid, MaxRuns: o.MaxRuns, MaxTurns: o.MaxTurns}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(stderr, "configuration refused:", err)
		return 2
	}
	if err := claudecode.ValidateSingleUserCommand(claudecode.OSFS{}, cfg.Command, uid); err != nil {
		fmt.Fprintln(stderr, "command refused:", err)
		return 2
	}
	if err := checkOwnHome(cfg.Home, uid); err != nil {
		fmt.Fprintln(stderr, "home refused:", err)
		return 2
	}
	env, err := claudecode.ScrubEnv(nil, claudecode.EnvConfig{Home: cfg.Home, Lang: "C.UTF-8", SingleUser: true})
	if err != nil {
		fmt.Fprintln(stderr, "configuration refused:", err)
		return 2
	}
	runner := Runner(nil)
	obs, _, err := BuildObserver(ObserverOptions{CanaryDir: o.CanaryDir, SinkAddr: o.SinkAddr, RunHome: cfg.Home}, ExecRunner{})
	if err != nil {
		fmt.Fprintln(stderr, "observer refused:", err)
		return 2
	}
	var w io.Writer = stdout
	if o.Out != "" {
		p := o.Out
		if !filepath.IsAbs(p) {
			wd, werr := os.Getwd()
			if werr != nil {
				fmt.Fprintln(stderr, "cannot resolve the evidence file path")
				_ = obs.Close()
				return 2
			}
			p = filepath.Join(wd, p)
		}
		f, err := CreateEvidenceFile(filepath.Clean(p))
		if err != nil {
			fmt.Fprintln(stderr, "cannot create the evidence file (a symlink in its path, an existing file or a missing directory is refused)")
			_ = obs.Close()
			return 2
		}
		defer f.Close()
		w = f
	}
	ev := NewEvidence(w)
	drv, err := NewSU(cfg, nil, &OSSUFS{}, OSProcStarter{}, ev)
	if err != nil {
		fmt.Fprintln(stderr, "configuration refused:", err)
		_ = obs.Close()
		return 2
	}
	runner = SURunner{Command: cfg.Command, Env: env, Check: drv.CheckArgv}
	drv.Runner = runner
	if obs != nil {
		drv.Obs = obs
		if a := obs.SinkAddress(); a != "" {
			drv.SinkAddr = a
		}
		_ = ev.KV("observer", obs.Describe()...)
	}
	_ = ev.KV("driver", "started", "single_user_form_a", "max_runs", fmt.Sprint(cfg.MaxRuns))
	v := drv.Run(ctx)
	_ = ev.KV("verdict", "item", fmt.Sprint(v.Item), "name", v.Name, "result", v.Result, "why", nz(v.Why))
	_ = ev.KV("summary", "runs", fmt.Sprint(drv.Runs()), "budget", fmt.Sprint(cfg.MaxRuns), "evidence_refused", fmt.Sprint(ev.Rejected()))
	_ = obs.Close()
	switch v.Result {
	case Pass:
		return 0
	case Incomplete:
		return 3
	}
	return 1
}

// checkOwnHome requires the throwaway home to be a real directory owned by the caller that no one else can write into.
func checkOwnHome(home string, uid uint32) error {
	info, err := os.Lstat(home)
	if err != nil {
		return fmt.Errorf("not readable")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() || st.Uid != uid || info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("the home must be a real directory owned by the caller and not group or other writable")
	}
	return nil
}
