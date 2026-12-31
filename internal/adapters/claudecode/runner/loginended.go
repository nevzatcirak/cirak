package runner

import "github.com/nevzatcirak/cirak/internal/adapters/claudecode"

// LOGIN-ENDED (#2951): a run whose Claude login ended says so in its own word, and the next start for that login says it before a run is spent.

// loginKey is the login this run uses: the credentials of a container workspace, the ADR-035 worker's, or the operator's own `claude` login. One word for each login, never for each agent.
func (r *run) loginKey() string {
	switch {
	case r.ctr != nil:
		return claudecode.LoginContainer
	case r.worker != nil:
		return claudecode.LoginWorker
	}
	return claudecode.LoginHost
}

// LoginSentence tells where to sign in again for login, and that the work is kept; ran says a run was made (and stopped), else the start was refused before any run.
func LoginSentence(login string, ran bool) string {
	where := "run `claude` on the machine of the Bridge and type /login"
	switch login {
	case claudecode.LoginWorker:
		where = "sign the worker account in again (`cirak worker` prints the line for a login that is missing)"
	case claudecode.LoginContainer:
		where = "sign in again on the profile's Connections card, Claude login (Accounts for agents)"
	}
	if ran {
		return "the Claude login ended, so the run stopped; its work is kept in the agent's copy; " + where + ", then send another prompt"
	}
	return "the Claude login ended; no run was started; " + where + ", then send the prompt again (the next start tries once more)"
}

// loginRefusal is the start refusal of a login that ended.
type loginRefusal struct{}

func (loginRefusal) Error() string            { return "refused " + claudecode.LoginEndedWord }
func (loginRefusal) StartRefusedWord() string { return claudecode.LoginEndedWord }

// loginStart is asked at the start of a run: a login that ended refuses the start once, before a run is spent.
func (e *Executor) loginStart(r *run) error {
	if k := r.loginKey(); e.cfg.LoginEnds.Refuse(k) {
		return loginRefusal{}
	}
	return nil
}

// loginVerdict records what the verdict says of the login: ended, or worked.
func (r *run) loginVerdict(v claudecode.Verdict) {
	switch {
	case v.LoginEnded:
		r.e.cfg.LoginEnds.Mark(r.loginKey(), r.e.cfg.Now().UTC())
	case v.State == "completed":
		r.e.cfg.LoginEnds.Clear(r.loginKey())
	}
}
