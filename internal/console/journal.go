package console

// ADR-031 S2: the gate's own console_access journal line. (Stub in the RED commit.)
type Access struct {
	Operator  string
	Route     string
	Outcome   string
	Reason    string
	SessionID string
}
