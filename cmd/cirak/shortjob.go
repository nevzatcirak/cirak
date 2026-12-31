package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/mcp"
)

// LIVE-1 (#3001, D245 item 8): the short job of an agent (create_session's short_job: one or two words under its name on the live map) is kept with the agent, in the workspace's state directory
// beside its `claude` and `work` directories, in a file only the Bridge writes. It is a closed shape: a JSON object of agent name to job, each job of the rule mcp.validShortJob says, at most
// maxJobFile bytes. Anything else in the file is not read.

const (
	shortJobsFile = "agent-jobs.json"
	maxJobFile    = 16 << 10
	maxJobAgents  = 64
)

// readShortJobs is the agents' jobs of a workspace (its state directory), none when the file is missing, too big or not of the shape. A job that is not valid is left out, not cut.
func readShortJobs(stateDir string) map[string]string {
	raw, err := readSmall(filepath.Join(stateDir, shortJobsFile), maxJobFile)
	if err != nil {
		return nil
	}
	var all map[string]string
	if json.Unmarshal(raw, &all) != nil {
		return nil
	}
	out := map[string]string{}
	for a, j := range all {
		if len(out) < maxJobAgents && agentKey(a) && jobValid(j) && j != "" {
			out[a] = j
		}
	}
	return out
}

// writeShortJob keeps the job of an agent in its workspace, replacing the one it had; an empty job leaves the file as it is. The file is written whole to a new name and renamed: it is never half written.
func writeShortJob(stateDir, agent, job string) error {
	if job == "" {
		return nil
	}
	if !agentKey(agent) || !jobValid(job) {
		return errors.New("short job: not a valid agent or job")
	}
	all := readShortJobs(stateDir)
	if all == nil {
		all = map[string]string{}
	}
	if _, has := all[agent]; !has && len(all) >= maxJobAgents {
		return errors.New("short job: too many agents")
	}
	all[agent] = job
	raw, err := json.Marshal(all)
	if err != nil || len(raw) > maxJobFile {
		return errors.New("short job: too big")
	}
	tmp, err := os.CreateTemp(stateDir, ".agent-jobs-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(stateDir, shortJobsFile))
}

// jobValid is the rule of create_session's short_job (mcp.MaxShortJob characters, one line, no control or format character).
func jobValid(j string) bool {
	if !utf8.ValidString(j) || utf8.RuneCountInString(j) > mcp.MaxShortJob || strings.TrimSpace(j) == "" {
		return false
	}
	for _, r := range j {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return false
		}
	}
	return true
}

func agentKey(a string) bool {
	if a == "" || len(a) > 16 {
		return false
	}
	for _, r := range a {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

// readSmall reads a regular file of at most max bytes, without following a link at its name.
func readSmall(path string, max int64) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > max {
		return nil, errors.New("not a small regular file")
	}
	return os.ReadFile(path)
}
