package claudecode

import "context"

type modelFromKey struct{}

// Where the model of a run came from (MODEL-PER-AGENT-2): named in this prompt, or the agent's kept one.
const (
	ModelFromPrompt = "prompt"
	ModelFromAgent  = "agent"
)

// WithModelFrom carries to the executor where the run's model came from: ModelFromPrompt or ModelFromAgent; any other word (and "") is not carried.
func WithModelFrom(ctx context.Context, from string) context.Context {
	if from != ModelFromPrompt && from != ModelFromAgent {
		return ctx
	}
	return context.WithValue(ctx, modelFromKey{}, from)
}

// ModelFromOf returns what WithModelFrom carried, or "".
func ModelFromOf(ctx context.Context) string {
	s, _ := ctx.Value(modelFromKey{}).(string)
	return s
}
