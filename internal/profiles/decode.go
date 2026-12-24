package profiles

import (
	"bytes"
	"encoding/json"
	"io"
	"time"

	"github.com/nevzatcirak/cirak/internal/ocrender"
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

// MaxOpenCodeRequest is the largest request of the OpenCode route: the body's own bound (ocrender.MaxBodyBytes) and a small envelope. The other two bodies stay at 8 KiB.
const MaxOpenCodeRequest = ocrender.MaxBodyBytes + 1<<10

// OpenCodeRequest is the body of POST /profiles/{name}/opencode (ADR-038 A2 HP4): the version the page was rendered from and the OpenCode body in its canonical form
// (references to secrets, never a value); a nil Body clears the profile's body.
type OpenCodeRequest struct {
	Version int
	Body    []byte
}

// DecodeOpenCode decodes {"version":N,"body":{...}} or {"version":N,"body":null}: exactly those two keys (byte for byte), each once, nothing after the object, and a
// body that passes ocrender's closed schema (a key outside the list, a literal key, a duplicate key, more than 16 KiB are refused). The body's keys are camelCase, so the
// profile record's own key rule does not apply to it; ocrender checks it.
func DecodeOpenCode(raw []byte) (OpenCodeRequest, bool) {
	if len(raw) == 0 || len(raw) > MaxOpenCodeRequest {
		return OpenCodeRequest{}, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return OpenCodeRequest{}, false
	}
	var ver, body json.RawMessage
	seen := map[string]bool{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return OpenCodeRequest{}, false
		}
		k, _ := kt.(string)
		if (k != "version" && k != "body") || seen[k] {
			return OpenCodeRequest{}, false
		}
		seen[k] = true
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return OpenCodeRequest{}, false
		}
		if k == "version" {
			ver = v
		} else {
			body = v
		}
	}
	if _, err := dec.Token(); err != nil {
		return OpenCodeRequest{}, false
	}
	if _, err := dec.Token(); err != io.EOF || len(seen) != 2 {
		return OpenCodeRequest{}, false
	}
	var req OpenCodeRequest
	if json.Unmarshal(ver, &req.Version) != nil || req.Version < 1 || req.Version > 1<<30 || string(bytes.TrimSpace(ver)) != itoa(req.Version) {
		return OpenCodeRequest{}, false
	}
	body = bytes.TrimSpace(body)
	if string(body) == "null" {
		return req, true
	}
	if len(body) == 0 || body[0] != '{' {
		return OpenCodeRequest{}, false
	}
	c, err := ocrender.Canonical(body)
	if err != nil {
		return OpenCodeRequest{}, false
	}
	req.Body = c
	return req, true
}

// EncodeOpenCode is the canonical request the gate forwards: the version, then the body in its canonical form on one line (or null).
func EncodeOpenCode(r OpenCodeRequest) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(`{"version":`)
	b.WriteString(itoa(r.Version))
	b.WriteString(`,"body":`)
	if r.Body == nil {
		b.WriteString("null")
	} else if err := json.Compact(&b, r.Body); err != nil {
		return nil, err
	}
	b.WriteString("}")
	return b.Bytes(), nil
}

// DecodeConnect decodes the body of a connect start or cancel (ADR-038 A4 CN5): exactly the empty object `{}`. The account and the profile are in the path; nothing a client
// sends in the body is read, so a body with any key, a duplicate, or anything after the object is refused.
func DecodeConnect(raw []byte) bool {
	m, ok := strictObject(raw)
	return ok && len(m) == 0
}

// EncodeConnect is the body the profiles socket receives for a connect: the same `{}` for every client.
func EncodeConnect() []byte { return []byte("{}") }
