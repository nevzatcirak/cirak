package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"

	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// CONSOLE-LIVE-28 item 3: what an agent did last, read from its newest transcript on the host (the workspace's `claude` directory is the Bridge's own state), so that the page of an agent
// whose workspace is stopped is not empty and nothing is started to read it. Same root, bounds and naming rule as the other scans; only the last maxRunTail bytes are read; unreadable is none.

// lastWorkRow is dashboard.AgentLast under a shorter name for the hook of the ensurer.
type lastWorkRow = dashboard.AgentLast

// lastWorkByAgent gives, for each agent in `want`, the words of the newest prompt a person gave and the last thing the agent said after it. The page cleans and cuts both.
func lastWorkByAgent(claudeDir string, agents []string, layout int, want map[string]bool) map[string]dashboard.AgentLast {
	out := map[string]dashboard.AgentLast{}
	if len(want) == 0 {
		return out
	}
	newest := map[string]int64{}
	walkTranscripts(claudeDir, agents, layout, func(who string, pr *os.Root, dir string) {
		if !want[who] {
			return
		}
		mt, file := newestTranscriptFile(pr, dir)
		if file == "" || mt.UnixNano() <= newest[who] {
			return
		}
		newest[who] = mt.UnixNano()
		sub, err := pr.OpenRoot(dir)
		if err != nil {
			return
		}
		defer sub.Close()
		delete(out, who)
		if l := lastWorkInTail(sub, file); l.Asked != "" || l.Answer != "" {
			out[who] = l
		}
	})
	return out
}

func lastWorkInTail(sub *os.Root, file string) dashboard.AgentLast {
	f, err := sub.Open(file)
	if err != nil {
		return dashboard.AgentLast{}
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return dashboard.AgentLast{}
	}
	off := int64(0)
	if fi.Size() > maxRunTail {
		off = fi.Size() - maxRunTail
	}
	buf := make([]byte, fi.Size()-off)
	n, _ := f.ReadAt(buf, off)
	lines := bytes.Split(buf[:n], []byte("\n"))
	if off > 0 && len(lines) > 0 {
		lines = lines[1:]
	}
	var l dashboard.AgentLast
	for i := len(lines) - 1; i >= 0; i-- {
		var e struct {
			Type    string          `json:"type"`
			Message json.RawMessage `json:"message"`
		}
		if json.Unmarshal(lines[i], &e) != nil {
			continue
		}
		switch e.Type {
		case "assistant":
			if l.Answer == "" {
				l.Answer = messageText(e.Message, false)
			}
		case "user":
			if isPromptMessage(e.Message) {
				l.Asked = messageText(e.Message, true)
				return l
			}
		}
	}
	return l
}

// messageText is the text items of a message (a string content counts for a user message), joined by a newline; tool calls and results are not text.
func messageText(raw json.RawMessage, user bool) string {
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	var s string
	if user && json.Unmarshal(m.Content, &s) == nil {
		return s
	}
	var items []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(m.Content, &items) != nil {
		return ""
	}
	var parts []string
	for _, it := range items {
		if it.Type == "text" && strings.TrimSpace(it.Text) != "" {
			parts = append(parts, it.Text)
		}
	}
	return strings.Join(parts, "\n")
}
