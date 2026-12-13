package docker

// DeleteConfig is what turns delete on (ADR-038 6.2, D67 Q2). ArtifactDir is where the exports are: it is only read, and it must not be, or lie inside or contain, the state
// directory (an export is never deleted). STUB: no behaviour yet.
type DeleteConfig struct {
	ArtifactDir string
}
