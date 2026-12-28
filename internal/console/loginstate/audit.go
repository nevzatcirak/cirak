package loginstate

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"syscall"
)

// The commands D144 calls audited (ADR-031 A4 sections 4 and 8; FIX-2197): `cirak console login test|on|off|reset` each leave one line in `<state file>.audit`, a private append-only file
// of JSON lines with closed fields: when, the event, the action, the outcome, a closed reason and the uid of the person. The ticket, a token or a provider's text are never in it.

// Actions and outcomes of an audit line.
const (
	ActionTicket = "ticket" // `test`: a test ticket was made
	ActionOn     = "on"
	ActionOff    = "off"
	ActionReset  = "reset"
	ActionCode   = "code"   // `code`: a one-time shell code was made (LOGIN-L2b-2)
	ActionLink   = "link"   // the console asked for a link ticket
	ActionLinked = "linked" // a person confirmed the link of a subject (its hash is in the line)
	// ActionUnlinked is the removal of a linked subject (its hash is in the line); LOGIN-L2b-page.
	ActionUnlinked = "unlinked"
	ActionSettings = "settings" // the provider's settings were written from the console (LOGIN-L2b-3); the line has the operator and the closed outcome, never a value

	OutcomeDone    = "done"
	OutcomeRefused = "refused"
)

// maxAudit is the size past which the file is moved to `<file>.audit.1` (replacing the older one): two files of this size are all that is kept.
const maxAudit = 256 << 10

var wordRE = regexp.MustCompile(`^[a-z_]{1,48}$`)

type auditLine struct {
	T       string `json:"t"`
	Event   string `json:"event"`
	Action  string `json:"action"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	UID     int    `json:"uid"`
	// Operator is the console operator who asked, for a change made through the login socket (LOGIN-L2b-2); empty for a shell command.
	Operator string `json:"operator,omitempty"`
	// Sub is SubHash of the subject a link added or removed (never the subject).
	Sub string `json:"sub,omitempty"`
}

// Audit appends one line. reason is the closed word of the refusal (an error of this package) or empty; any other word is not written as given.
func (s *Store) Audit(action, outcome string, err error, uid int) error {
	return s.AuditAs(action, outcome, err, uid, "")
}

var operatorRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$`)

// AuditAs is Audit for a change the console asked for through the login socket: operator is the validated operator the gate named (anything else is not written).
func (s *Store) AuditAs(action, outcome string, err error, uid int, operator string) error {
	return s.AuditSub(action, outcome, err, uid, operator, "")
}

var subHashRE = regexp.MustCompile(`^[0-9a-f]{12}$`)

// AuditSub is AuditAs with the hash of the subject a link concerns (FIX-2234); anything that is not a SubHash is not written.
func (s *Store) AuditSub(action, outcome string, err error, uid int, operator, subHash string) error {
	if !subHashRE.MatchString(subHash) {
		subHash = ""
	}
	if operator != "" && !operatorRE.MatchString(operator) {
		operator = ""
	}
	if s == nil || s.Path == "" {
		return ErrNoStateFile
	}
	switch action {
	case ActionTicket, ActionOn, ActionOff, ActionReset, ActionCode, ActionLink, ActionLinked, ActionUnlinked, ActionSettings:
	default:
		return errors.New("login_audit_action")
	}
	if outcome != OutcomeDone && outcome != OutcomeRefused {
		return errors.New("login_audit_outcome")
	}
	reason := ""
	if err != nil {
		reason = "error"
		if w := err.Error(); wordRE.MatchString(w) && len(w) > 6 && w[:6] == "login_" {
			reason = w
		}
	}
	b, e := json.Marshal(auditLine{T: s.now().UTC().Format("2006-01-02T15:04:05Z"), Event: "console_login", Action: action, Outcome: outcome, Reason: reason, UID: uid, Operator: operator, Sub: subHash})
	if e != nil {
		return e
	}
	path := s.Path + ".audit"
	if fi, e := os.Lstat(path); e == nil && fi.Mode().IsRegular() && fi.Size() > maxAudit {
		_ = os.Rename(path, path+".1")
	}
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if e != nil {
		return e
	}
	defer f.Close()
	if fi, e := f.Stat(); e != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 {
		return errors.New("login_audit_file")
	}
	_, e = f.Write(append(b, '\n'))
	if e == nil {
		e = f.Sync()
	}
	return e
}
