package console

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strconv"
)

// SETTINGS-S5 (task #2941, D200, D202): the body of the one settings template. The gate checks the shape only: which key may be changed, to what and by whom is the Bridge's (its Changer
// keeps the closed list, the class, the environment's pin, the operator's locks and the direction of the change); the gate makes sure that nothing but the two fields reaches the socket.

const (
	// settingsValueMax bounds one text of a value (a text, or one entry of a list), in bytes.
	settingsValueMax = 1024
	// settingsItemsMax bounds the entries of a list.
	settingsItemsMax = 64
)

// settingsKeyShape is the Bridge's own shape of a key (cmd/cirak settingsKeyShape): up to four lower-case parts joined by dots.
var settingsKeyShape = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}(\.[a-z][a-z0-9_]{0,40}){0,3}$`)

var settingsInteger = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)

// decodeSettingsChange reads exactly {"key":"<key>","value":<value>}: the two names once each, in either order, read token by token (encoding/json would match a name without regard to case
// and keep the last of two), nothing after the object. The value is a boolean, an integer of 64 bits, a text or a list of texts, each text bounded and without a control character. The answer
// is the canonical body (the key first) and the key.
func decodeSettingsChange(raw []byte) ([]byte, string, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, "", false
	}
	var key string
	var value any
	var haveKey, haveValue bool
	for dec.More() {
		t, err := dec.Token()
		name, ok := t.(string)
		if err != nil || !ok {
			return nil, "", false
		}
		switch {
		case name == "key" && !haveKey:
			if dec.Decode(&key) != nil {
				return nil, "", false
			}
			haveKey = true
		case name == "value" && !haveValue:
			if dec.Decode(&value) != nil {
				return nil, "", false
			}
			haveValue = true
		default:
			return nil, "", false
		}
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') || !haveKey || !haveValue || !settingsKeyShape.MatchString(key) {
		return nil, "", false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, "", false
	}
	v, ok := settingsValue(value)
	if !ok {
		return nil, "", false
	}
	k, _ := json.Marshal(key)
	b, err := json.Marshal(v)
	if err != nil {
		return nil, "", false
	}
	return []byte(`{"key":` + string(k) + `,"value":` + string(b) + `}`), key, true
}

// settingsValue is the value as the gate passes it on, or false for a value of another kind.
func settingsValue(v any) (any, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case json.Number:
		if !settingsInteger.MatchString(x.String()) {
			return nil, false
		}
		n, err := strconv.ParseInt(x.String(), 10, 64)
		if err != nil {
			return nil, false
		}
		return n, true
	case string:
		return x, settingsText(x)
	case []any:
		if len(x) > settingsItemsMax {
			return nil, false
		}
		out := make([]string, 0, len(x))
		for _, e := range x {
			s, ok := e.(string)
			if !ok || !settingsText(s) {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	return nil, false // null, an object
}

func settingsText(s string) bool {
	if len(s) > settingsValueMax {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// cleanSettingsAnswer rebuilds the settings socket's answer from closed fields: a success is the restart it needs (every change of a setting takes the next start), a refusal only its closed
// code and reason. No value and no path the socket might say reaches the browser.
func cleanSettingsAnswer(status int, answer []byte) []byte {
	if status >= 200 && status < 300 {
		return []byte(`{"restart_needed":true}`)
	}
	var in struct {
		Code   string `json:"error_code"`
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(answer, &in)
	out := map[string]string{}
	if closedCode.MatchString(in.Code) {
		out["error_code"] = in.Code
	}
	if closedReason.MatchString(in.Reason) {
		out["reason"] = in.Reason
	}
	b, _ := json.Marshal(out)
	return b
}
