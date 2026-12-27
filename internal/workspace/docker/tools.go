package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/toolinstall"
)

// TOOLCHAIN-3 (task #2050, ADR-038 A11 slice 2 (a) and (b)): after the seed and the start, before the first prompt is answered, the Bridge runs `cirak-ws-run prepare-tools /work` as an exec
// of the workspace's own container (its user, its egress proxy, its kept cache: nothing on the host). The answer is one JSON line from the wrapper; it is read as untrusted text: only closed
// words and a version that matches the installer's own pattern come out of it, and the sentence for the person is built here.

const (
	// ToolsExecTimeout (exported for the ensure that waits for it) is the installer's own ten minutes (toolinstall.DefaultTimeout, D125) and a minute for the exec itself.
	ToolsExecTimeout = toolinstall.DefaultTimeout + time.Minute
	toolsOutputMax   = 64 << 10
)

// ToolProblem is one toolchain that could not be made available, as closed words: the tool, the version the repository asked for and why.
type ToolProblem struct{ Tool, Want, Reason string }

// ToolsReport is what a preparation found. Skipped is "" when the installer ran, and a closed word when it could not: `no_command` (the wrapper of the volume does not have the command),
// `failed` (the exec did not give a usable answer).
type ToolsReport struct {
	Installed int
	Present   int
	Problems  []ToolProblem
	Skipped   string
}

// The closed words the Bridge accepts from the wrapper.
var (
	toolNames   = map[string]bool{"java": true, "node": true, "python": true, "go": true}
	toolReasons = map[string]bool{
		toolinstall.ReasonNoNetwork: true, toolinstall.ReasonUnknownVersion: true, toolinstall.ReasonBadHash: true, toolinstall.ReasonTooBig: true, toolinstall.ReasonBadArchive: true,
		toolinstall.ReasonTimeout: true, toolinstall.ReasonNoToolsDir: true, toolinstall.ReasonNotHTTPS: true, toolinstall.ReasonHostNotAllowed: true, toolinstall.ReasonOther: true,
	}
	toolVersion = regexp.MustCompile(`^[0-9A-Za-z._+-]{1,40}$`)
)

// ToolsSentence is the one sentence of a problem, built from closed words only (never the wrapper's own text): "Node 22.99.0 was not installed: the vendor lists no such version."
func ToolsSentence(p ToolProblem) string {
	label := map[string]string{"java": "Java", "node": "Node", "python": "Python", "go": "Go"}[p.Tool]
	why := map[string]string{
		toolinstall.ReasonNoNetwork:      "the vendor could not be reached (name its egress set in the template)",
		toolinstall.ReasonUnknownVersion: "the vendor lists no such version",
		toolinstall.ReasonBadHash:        "the download did not match the vendor's checksum",
		toolinstall.ReasonTooBig:         "the download is over the size bound",
		toolinstall.ReasonBadArchive:     "the archive was refused",
		toolinstall.ReasonTimeout:        "it took longer than the bound",
		toolinstall.ReasonNoToolsDir:     "the workspace has no place to keep toolchains",
		toolinstall.ReasonNotHTTPS:       "the vendor's address was not https",
		toolinstall.ReasonHostNotAllowed: "the vendor's address is not one of its own hosts",
		toolinstall.ReasonOther:          "the install failed",
	}[p.Reason]
	return label + " " + p.Want + " was not installed: " + why + "."
}

// parseTools reads the wrapper's one line. A line that is not the shape, or that holds a word outside the closed sets, is not used (ok false): a problem it names that does not pass is dropped.
func parseTools(b []byte) (ToolsReport, bool) {
	var raw struct {
		Present   []json.RawMessage `json:"present"`
		Installed []json.RawMessage `json:"installed"`
		Problems  []struct {
			Tool   string `json:"tool"`
			Want   string `json:"want"`
			Reason string `json:"reason"`
		} `json:"problems"`
	}
	line := bytes.TrimSpace(b)
	if len(line) == 0 || bytes.IndexByte(line, '\n') >= 0 || json.Unmarshal(line, &raw) != nil {
		return ToolsReport{}, false
	}
	r := ToolsReport{Present: len(raw.Present), Installed: len(raw.Installed)}
	for _, p := range raw.Problems {
		if !toolNames[p.Tool] || !toolReasons[p.Reason] || !toolVersion.MatchString(p.Want) {
			continue
		}
		r.Problems = append(r.Problems, ToolProblem{p.Tool, p.Want, p.Reason})
		if len(r.Problems) == 8 {
			break
		}
	}
	return r, true
}

// PrepareTools runs the first-open installer in the workspace's container and says what it found. It runs once per workspace at a time (several agents of one project ask together: the
// second waits for the first and then asks again, which finds everything present and makes no request). While it runs Preparing(id) is true. It never fails the open: a wrapper without the
// command, or an answer that is not the line, is a report with Skipped set.
func (p *Provider) PrepareTools(ctx context.Context, id workspace.ID, dir string) (ToolsReport, error) {
	if !toolsDirOK(dir) {
		return ToolsReport{}, errors.New("docker: not a repository directory of the workspace")
	}
	l := p.toolLock(id)
	select {
	case l <- struct{}{}:
		defer func() { <-l }()
	case <-ctx.Done():
		return ToolsReport{}, ctx.Err()
	}
	p.setPreparing(id, true)
	defer p.setPreparing(id, false)
	ectx, cancel := context.WithTimeout(ctx, ToolsExecTimeout)
	defer cancel()
	eid, err := p.eng.CreateExec(ectx, ContainerName(id), ExecBody{AttachStdout: true, AttachStderr: true, Env: []string{}, WorkingDir: containerWork, Cmd: []string{WrapperPath, "prepare-tools", dir}})
	if err != nil {
		return ToolsReport{}, fail(err)
	}
	p.ownAdd(eid)
	defer p.ownDrop(eid)
	conn, br, err := p.eng.StartExec(ectx, eid)
	if err != nil {
		return ToolsReport{}, fail(err)
	}
	_ = conn.SetDeadline(time.Now().Add(ToolsExecTimeout))
	var out bytes.Buffer
	over := false
	derr := demux(br, func(stream byte, b []byte) error {
		if stream != 1 {
			return nil // stderr is never read
		}
		if out.Len()+len(b) > toolsOutputMax {
			over = true
			return errors.New("docker: prepare-tools printed too much")
		}
		out.Write(b)
		return nil
	})
	_ = conn.Close()
	if ectx.Err() != nil && ctx.Err() != nil {
		return ToolsReport{}, ctx.Err()
	}
	i, ierr := p.eng.InspectExec(ctx, eid)
	switch {
	case ierr == nil && !i.Running && i.ExitCode == 125:
		return ToolsReport{Skipped: "no_command"}, nil // the wrapper refused the command line: an older wrapper
	case derr != nil || over || ierr != nil || i.Running || i.ExitCode != 0:
		return ToolsReport{Skipped: "failed"}, nil
	}
	r, ok := parseTools(out.Bytes())
	if !ok {
		return ToolsReport{Skipped: "failed"}, nil
	}
	return r, nil
}

// toolsDirPattern is the one shape of the repository directory the installer is asked about: /work itself (layout 1) or /work/<name> (layout 2: an agent's own directory).
var toolsDirPattern = regexp.MustCompile(`^/work(/[A-Za-z0-9][A-Za-z0-9._-]{0,63})?$`)

func toolsDirOK(dir string) bool {
	return toolsDirPattern.MatchString(dir) && !strings.Contains(dir, "..")
}

// Preparing says whether a preparation of this workspace is running now (the console shows `preparing`).
func (p *Provider) Preparing(id workspace.ID) bool {
	p.toolMu.Lock()
	defer p.toolMu.Unlock()
	return p.preparing[id] > 0
}

func (p *Provider) setPreparing(id workspace.ID, on bool) {
	p.toolMu.Lock()
	defer p.toolMu.Unlock()
	if p.preparing == nil {
		p.preparing = map[workspace.ID]int{}
	}
	if on {
		p.preparing[id]++
	} else if p.preparing[id]--; p.preparing[id] <= 0 {
		delete(p.preparing, id)
	}
}

func (p *Provider) toolLock(id workspace.ID) chan struct{} {
	p.toolMu.Lock()
	defer p.toolMu.Unlock()
	if p.toolLocks == nil {
		p.toolLocks = map[workspace.ID]chan struct{}{}
	}
	l, ok := p.toolLocks[id]
	if !ok {
		l = make(chan struct{}, 1)
		p.toolLocks[id] = l
	}
	return l
}
