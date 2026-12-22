package profiles

import (
	"bytes"
	"encoding/json"
	"io"
	"time"
)

// The strict decoders of the two console bodies (the gate re-encodes what these accept; the Bridge decodes it again). A body is exactly one JSON object whose keys are
// exactly the closed set (matched byte for byte: Go's own decoder would also match a key in another case), with no duplicate key and nothing after it.

// FieldsRequest is the body of POST /profiles/{name}: the version the form was rendered from (0: a create, which the store refuses for a profile that
// exists, task #1529) and the non-secret fields.
type FieldsRequest struct {
	Version int    `json:"version"`
	Fields  Fields `json:"-"`
}

// SecretAction is the closed set of the secret route's actions.
type SecretAction string

const (
	ActionSet     SecretAction = "set"
	ActionReplace SecretAction = "replace"
	ActionDelete  SecretAction = "delete"
)

// SecretRequest is the body of POST /profiles/{name}/secrets/{secret}. Value is the only place a value is held in memory; it has no String or Format method that prints it.
type SecretRequest struct {
	Action  SecretAction
	Value   string
	Expires time.Time // the end of the entered day, UTC; zero when none
}

// GoString and String keep a value out of a %v of a request.
func (r SecretRequest) String() string   { return "secret request (" + string(r.Action) + ")" }
func (r SecretRequest) GoString() string { return r.String() }

func strictObject(raw []byte, keys ...string) (map[string]json.RawMessage, bool) {
	if len(raw) == 0 || len(raw) > 8<<10 || noDuplicateKeys(raw) != nil {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	var m map[string]json.RawMessage
	if dec.Decode(&m) != nil || m == nil {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	allowed := map[string]bool{}
	for _, k := range keys {
		allowed[k] = true
	}
	for k := range m {
		if !allowed[k] { // byte for byte: "Value" is not "value"
			return nil, false
		}
	}
	return m, true
}

func strVal(m map[string]json.RawMessage, key string) (string, bool, bool) {
	r, ok := m[key]
	if !ok {
		return "", false, true
	}
	var s string
	if err := json.Unmarshal(r, &s); err != nil {
		return "", true, false
	}
	return s, true, true
}

// DecodeFields decodes {"version":N,"description":"","model":"","git_name":"","git_email":""}: every key is required.
func DecodeFields(raw []byte) (FieldsRequest, bool) {
	m, ok := strictObject(raw, "version", "description", "model", "git_name", "git_email")
	if !ok || len(m) != 5 {
		return FieldsRequest{}, false
	}
	var req FieldsRequest
	if json.Unmarshal(m["version"], &req.Version) != nil || req.Version < 0 || req.Version > 1<<30 || string(bytes.TrimSpace(m["version"])) != itoa(req.Version) {
		return FieldsRequest{}, false
	}
	for k, dst := range map[string]*string{"description": &req.Fields.Description, "model": &req.Fields.Model, "git_name": &req.Fields.GitName, "git_email": &req.Fields.GitEmail} {
		s, _, ok := strVal(m, k)
		if !ok {
			return FieldsRequest{}, false
		}
		*dst = s
	}
	if req.Fields.Validate() != nil {
		return FieldsRequest{}, false
	}
	return req, true
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// DecodeSecret decodes {"action":"set|replace|delete","value":"...","expires":"YYYY-MM-DD"}. A delete carries neither value nor expires; a set or replace carries a
// value and may carry an expiry (a day, in the future and within ten years: the store checks that against its clock).
func DecodeSecret(raw []byte) (SecretRequest, bool) {
	m, ok := strictObject(raw, "action", "value", "expires")
	if !ok {
		return SecretRequest{}, false
	}
	a, has, ok := strVal(m, "action")
	if !ok || !has {
		return SecretRequest{}, false
	}
	req := SecretRequest{Action: SecretAction(a)}
	switch req.Action {
	case ActionDelete:
		if len(m) != 1 {
			return SecretRequest{}, false
		}
		return req, true
	case ActionSet, ActionReplace:
	default:
		return SecretRequest{}, false
	}
	v, has, ok := strVal(m, "value")
	if !ok || !has || !ValidValue(v) {
		return SecretRequest{}, false
	}
	req.Value = v
	if e, has, ok := strVal(m, "expires"); !ok {
		return SecretRequest{}, false
	} else if has && e != "" {
		d, err := time.Parse("2006-01-02", e)
		if err != nil || d.Format("2006-01-02") != e {
			return SecretRequest{}, false
		}
		req.Expires = d.Add(24*time.Hour - time.Second).UTC()
	}
	return req, true
}

// EncodeFields and EncodeSecret are the canonical bodies the gate forwards: the validated fields in a fixed order and nothing the client sent beyond them.
func EncodeFields(r FieldsRequest) ([]byte, error) {
	return json.Marshal(struct {
		Version     int    `json:"version"`
		Description string `json:"description"`
		Model       string `json:"model"`
		GitName     string `json:"git_name"`
		GitEmail    string `json:"git_email"`
	}{r.Version, r.Fields.Description, r.Fields.Model, r.Fields.GitName, r.Fields.GitEmail})
}

func EncodeSecret(r SecretRequest) ([]byte, error) {
	if r.Action == ActionDelete {
		return json.Marshal(struct {
			Action string `json:"action"`
		}{string(r.Action)})
	}
	exp := ""
	if !r.Expires.IsZero() {
		exp = r.Expires.Format("2006-01-02")
	}
	return json.Marshal(struct {
		Action  string `json:"action"`
		Value   string `json:"value"`
		Expires string `json:"expires,omitempty"`
	}{string(r.Action), r.Value, exp})
}
