package execution

import (
	"sort"
	"strconv"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/steps"
)

// OPENCODE-LIVE (#3089, D249, D250), part 1. The probe reads the turn's history every interval anyway; what its tool parts say is kept here as steps (a kind, a time, a failed mark, at most a
// file's base name: steps.ParseOpenCodePart) on the Manager's Board, with the model the turn's assistant named. Nothing is asked of OpenCode for it, and nothing of it is in an Execution's view.

// maxStepParts bounds the parts remembered for one run and the parts parsed in one probe; beyond it a run's later tools are not steps (its counters stop, never its monitoring).
const maxStepParts = 4096

// Steps is the Board of the steps of the runs this Manager monitors, keyed by steps.OpenCodeKey(native session id). Read-only for the caller's purposes: the probe is the only writer.
func (m *Manager) Steps() *steps.Board { return m.board }

// feedSteps turns the tool parts of the turn's own assistant messages (the same correlation the probe uses for the workspace check) into steps, each part once, oldest start first. A part
// that was a step and is now in error marks its step failed. The model is the newest named one. The caller holds x.op (the probe), so x.stepSeen needs no lock.
func (m *Manager) feedSteps(x *run, msgs []opencode.Message, userID string) {
	key := steps.OpenCodeKey(x.native)
	if key == "" || m.board == nil {
		return
	}
	type found struct {
		id string
		p  steps.Part
	}
	var add []found
	var fail []string
	var model string
	parsed := 0
	for _, msg := range msgs {
		if msg.Info.SessionID != x.native || msg.Info.ParentID != userID || msg.Info.Role != "assistant" {
			continue
		}
		if msg.Info.ModelID != "" {
			model = msg.Info.ModelID
		}
		for i, raw := range msg.Parts {
			if parsed++; parsed > maxStepParts {
				break
			}
			p, ok := steps.ParseOpenCodePart(raw)
			if !ok {
				continue
			}
			id := p.ID
			if id == "" {
				id = msg.Info.ID + "#" + strconv.Itoa(i)
			}
			seen := x.stepSeen[id]
			switch {
			case seen == 0:
				if len(x.stepSeen) >= maxStepParts {
					continue
				}
				if x.stepSeen == nil {
					x.stepSeen = map[string]uint8{}
				}
				x.stepSeen[id] = 1
				add = append(add, found{id, p})
				if p.Status == "error" {
					x.stepSeen[id] = 2
					fail = append(fail, id)
				}
			case seen == 1 && p.Status == "error":
				x.stepSeen[id] = 2
				fail = append(fail, id)
			}
		}
	}
	sort.SliceStable(add, func(i, j int) bool { return add[i].p.Start.Before(add[j].p.Start) })
	for _, a := range add {
		m.board.Add(key, a.id, a.p.Kind, a.p.Name, false, a.p.Start)
	}
	for _, id := range fail {
		m.board.Fail(key, id)
	}
	if model != "" {
		m.board.SetOpenCodeModel(key, model)
	}
}
