package execution

// RunLimits are the limits a run of a session has (RUN-LIMITS, #2773, D224 (1)): the most turns, and the most minutes it may work. A run that reaches one ends with its own word
// and its work stays in the agent's copy.
type RunLimits struct {
	MaxTurns   int `json:"max_turns"`
	MaxMinutes int `json:"max_minutes"`
}
