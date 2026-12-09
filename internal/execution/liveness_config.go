package execution

// ADR-017 A2 S3: the operator thresholds (A2.6, D32 Q3/Q13). They are read from
// the effective configuration at startup (the CIRAK_* environment names or the
// ADR-027 liveness.* file keys) and are never a per-execution input. There is no
// legacy twin: only the CIRAK_* names are read.

import (
	"fmt"
	"strconv"
	"time"
)

const (
	// DefaultNoProgressS and DefaultToolLongS are A2.6's defaults (seconds).
	DefaultNoProgressS = 120
	DefaultToolLongS   = 600

	// A2.6's bounds (seconds).
	MinNoProgressS = 30
	MaxNoProgressS = 900
	MinToolLongS   = 60
	MaxToolLongS   = 3600

	// DefaultMonitorMaxS, MinMonitorMaxS and MaxMonitorMaxS bound how long the background monitor keeps following a run that is
	// still natively busy past the 5 minute window (BUG-UNKNOWN-BUSY #993): 2 hours by default, 5 minutes to 8 hours.
	DefaultMonitorMaxS = 7200
	MinMonitorMaxS     = 300
	MaxMonitorMaxS     = 28800
)

// unavailableThreshold is the fixed A2.4 item 1 native-read failure window
// (unavailable_s): it is not operator-configured in v2.
const unavailableThreshold = 2 * time.Minute

// LivenessConfig is the A2.6 operator configuration actually applied.
type LivenessConfig struct {
	NoProgressS int
	ToolLongS   int
	// MonitorMaxS is the longest the monitor follows a natively busy run (seconds). A run that is not busy at the 5 minute window
	// ends its monitor there, as before.
	MonitorMaxS int
}

// ParseLivenessEnv reads CIRAK_LIVENESS_NO_PROGRESS_S and
// CIRAK_LIVENESS_TOOL_LONG_S from the effective environment: the ADR-027
// liveness.no_progress_s/liveness.tool_long_s file keys resolve to the same two
// names, so the file value, the environment value and their every-key conflict
// rule are handled by internal/config. An absent (or empty) variable uses its
// default; a non-integer, a negative value or an out-of-range value is an error
// naming the variable, never a silent default. There is no legacy twin.
func ParseLivenessEnv(env func(string) string) (LivenessConfig, error) {
	cfg := LivenessConfig{NoProgressS: DefaultNoProgressS, ToolLongS: DefaultToolLongS, MonitorMaxS: DefaultMonitorMaxS}
	if v := env("CIRAK_LIVENESS_NO_PROGRESS_S"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < MinNoProgressS || n > MaxNoProgressS {
			return LivenessConfig{}, fmt.Errorf("CIRAK_LIVENESS_NO_PROGRESS_S must be an integer between %d and %d", MinNoProgressS, MaxNoProgressS)
		}
		cfg.NoProgressS = n
	}
	if v := env("CIRAK_LIVENESS_TOOL_LONG_S"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < MinToolLongS || n > MaxToolLongS {
			return LivenessConfig{}, fmt.Errorf("CIRAK_LIVENESS_TOOL_LONG_S must be an integer between %d and %d", MinToolLongS, MaxToolLongS)
		}
		cfg.ToolLongS = n
	}
	if v := env("CIRAK_LIVENESS_MONITOR_MAX_S"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < MinMonitorMaxS || n > MaxMonitorMaxS {
			return LivenessConfig{}, fmt.Errorf("CIRAK_LIVENESS_MONITOR_MAX_S must be an integer between %d and %d", MinMonitorMaxS, MaxMonitorMaxS)
		}
		cfg.MonitorMaxS = n
	}
	return cfg, nil
}

// NewWithLiveness is New with the A2.6 thresholds applied. cfg is expected to
// come from ParseLivenessEnv, which enforces the bounds; a zero field keeps the
// built-in default.
func NewWithLiveness(r Runner, cfg LivenessConfig) *Manager {
	m := New(r)
	if cfg.NoProgressS > 0 {
		m.stallThreshold = time.Duration(cfg.NoProgressS) * time.Second
	}
	if cfg.ToolLongS > 0 {
		m.toolLongThreshold = time.Duration(cfg.ToolLongS) * time.Second
	}
	m.monitorMax = time.Duration(cfg.MonitorMaxS) * time.Second
	if cfg.MonitorMaxS == 0 { // a zero config is the built-in default, like the other two
		m.monitorMax = DefaultMonitorMaxS * time.Second
	}
	return m
}

// thresholdsObject is the {no_progress_s, tool_long_s} object echoed in the
// liveness block (A2.3). The Manager's fields are immutable after startup.
func (m *Manager) thresholdsObject() *Thresholds {
	return &Thresholds{
		NoProgressS: int(m.stallThreshold / time.Second),
		ToolLongS:   int(m.toolLongThreshold / time.Second),
	}
}
