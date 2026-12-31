package main

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/publish"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// K8S-4 (task #2603, D195 (4), ADR-038 A16): the runtime holds a workspace.Provider. The parts only the Docker provider has are asked of it here, one interface each; a provider
// without a part has that part off, exactly as a runtime without a provider has. Each helper gives nil, never a typed nil, so a caller's nil check stays the one check.
// workspace.provider stays docker only (config check refuses kubernetes): with the Docker provider every part is there and nothing changes.

type (
	wantedApplier interface {
		ApplyWanted(ctx context.Context, id workspace.ID) (docker.LimitsEffect, error)
	}
	projectTuner interface {
		SetWantedLimits(f func(ctx context.Context, r workspace.Record) (workspace.Limits, bool))
		SetProjectRuns(f func(project string) int)
	}
	seedProbe interface {
		NeverStarted(ctx context.Context, id workspace.ID) (bool, error)
		CheckSpaceOf(ctx context.Context, id workspace.ID) error
	}
	usageReader interface {
		Usage(ctx context.Context, id workspace.ID) (docker.Usage, bool, error)
	}
	agentRunner interface {
		AgentRunning(id workspace.ID, dir string) bool
	}
	// roomer is a workspace's memory limit and agents at once, for list_catalog (MEMORY-GATE, D224 (4))
	roomer interface {
		RoomOf(ctx context.Context, id workspace.ID) (memMiB, runs int, ok bool)
	}
	// agentLiner is the agent's own copy of a file, read in its container (CHANGED-LINES-2, merged from main in task #2618)
	agentLiner interface {
		AgentLines(ctx context.Context, id workspace.ID, dir, path string) docker.LinesOut
	}
	pageNotes interface {
		wslife.Controls
		CacheState(ctx context.Context, id workspace.ID) (docker.CacheState, error)
		StashCount(id workspace.ID) (int, bool)
		RemovalNote(id workspace.ID) string
	}
	removalSource interface {
		wslife.Deleter
		ExportSource(maxBytes int64) wslife.Source
	}
	removalRecoverer interface {
		RecoverRemovals(ctx context.Context, ids []workspace.ID) []workspace.ID
	}
)

func wantedOf(p workspace.Provider) wantedApplier {
	if c, ok := p.(wantedApplier); ok {
		return c
	}
	return nil
}

func tunerOf(p workspace.Provider) projectTuner {
	if c, ok := p.(projectTuner); ok {
		return c
	}
	return nil
}

func seedProbeOf(p workspace.Provider) seedProbe {
	if c, ok := p.(seedProbe); ok {
		return c
	}
	return nil
}

func useReaderOf(p workspace.Provider) usageReader {
	if c, ok := p.(usageReader); ok {
		return c
	}
	return nil
}

func agentRunningOf(p workspace.Provider) agentRunner {
	if c, ok := p.(agentRunner); ok {
		return c
	}
	return nil
}

func agentLinesOf(p workspace.Provider) agentLiner {
	if c, ok := p.(agentLiner); ok {
		return c
	}
	return nil
}

func pageNotesOf(p workspace.Provider) pageNotes {
	if c, ok := p.(pageNotes); ok {
		return c
	}
	return nil
}

func removalSourceOf(p workspace.Provider) removalSource {
	if c, ok := p.(removalSource); ok {
		return c
	}
	return nil
}

func recovererOf(p workspace.Provider) removalRecoverer {
	if c, ok := p.(removalRecoverer); ok {
		return c
	}
	return nil
}

func bundlerOf(p workspace.Provider) publish.Bundler {
	if c, ok := p.(publish.Bundler); ok {
		return c
	}
	return nil
}
