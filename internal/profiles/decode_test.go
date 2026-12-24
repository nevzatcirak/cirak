package profiles

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestDecodeFieldsIsStrict(t *testing.T) {
	ok := `{"version":3,"description":"d","model":"claude-opus-5-5","git_name":"A B","git_email":"a@b.example"}`
	r, good := DecodeFields([]byte(ok))
	if !good || r.Version != 3 || r.Fields.Model != "claude-opus-5-5" || r.Fields.GitName != "A B" {
		t.Fatalf("%+v %v", r, good)
	}
	b, _ := EncodeFields(r)
	if string(b) != ok {
		t.Errorf("canonical body %s", b)
	}
	for name, body := range map[string]string{
		"empty": ``, "not an object": `[]`, "null": `null`, "missing key": `{"version":3,"description":"","model":"","git_name":""}`,
		"unknown key": `{"version":3,"description":"","model":"","git_name":"","git_email":"","x":1}`,
		"upper key":   `{"Version":3,"description":"","model":"","git_name":"","git_email":""}`,
		"duplicate":   `{"version":3,"version":4,"description":"","model":"","git_name":"","git_email":""}`,
		"escaped dup": `{"version":3,"vers\u0069on":4,"description":"","model":"","git_name":"","git_email":""}`,
		"trailing":    ok + `{}`, "two objects": ok + ok,
		"version -1": strings.Replace(ok, `"version":3`, `"version":-1`, 1), "version str": strings.Replace(ok, `"version":3`, `"version":"3"`, 1),
		"version frac": strings.Replace(ok, `"version":3`, `"version":3.0`, 1), "version huge": strings.Replace(ok, `"version":3`, `"version":99999999999`, 1),
		"field number": strings.Replace(ok, `"description":"d"`, `"description":5`, 1), "bad model": strings.Replace(ok, "claude-opus-5-5", "a b", 1),
		"control": strings.Replace(ok, `"d"`, `"a\nb"`, 1), "huge": `{"version":1,"description":"` + strings.Repeat("a", 9<<10) + `"}`,
	} {
		if _, good := DecodeFields([]byte(body)); good {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDecodeSecretIsStrictAndNeverPrintsTheValue(t *testing.T) {
	r, ok := DecodeSecret([]byte(`{"action":"set","value":"` + canary + `","expires":"2027-03-04"}`))
	if !ok || r.Action != ActionSet || r.Value != canary || r.Expires.Format(time.RFC3339) != "2027-03-04T23:59:59Z" {
		t.Fatalf("%+v %v", r, ok)
	}
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		if out := fmt.Sprintf(f, r); strings.Contains(out, "CANARY") {
			t.Errorf("%s prints the value: %s", f, out)
		}
	}
	b, _ := EncodeSecret(r)
	if string(b) != `{"action":"set","value":"`+canary+`","expires":"2027-03-04"}` {
		t.Errorf("canonical body %s", b)
	}
	if r, ok := DecodeSecret([]byte(`{"action":"replace","value":"v"}`)); !ok || r.Action != ActionReplace || !r.Expires.IsZero() {
		t.Errorf("%+v %v", r, ok)
	}
	if r, ok := DecodeSecret([]byte(`{"action":"delete"}`)); !ok || r.Action != ActionDelete || r.Value != "" {
		t.Errorf("%+v %v", r, ok)
	}
	if b, _ := EncodeSecret(SecretRequest{Action: ActionDelete, Value: "leak"}); string(b) != `{"action":"delete"}` {
		t.Errorf("a delete body carries a value: %s", b)
	}
	for name, body := range map[string]string{
		"empty": ``, "no action": `{"value":"v"}`, "bad action": `{"action":"get"}`, "upper action": `{"action":"Set","value":"v"}`,
		"set no value": `{"action":"set"}`, "empty value": `{"action":"set","value":""}`, "space value": `{"action":"set","value":"a b"}`,
		"newline value": `{"action":"set","value":"a\nb"}`, "long value": `{"action":"set","value":"` + strings.Repeat("a", MaxSecretLen+1) + `"}`,
		"delete with value": `{"action":"delete","value":"v"}`, "delete with expires": `{"action":"delete","expires":"2027-01-01"}`,
		"unknown key": `{"action":"set","value":"v","note":"x"}`, "upper key": `{"action":"set","Value":"v"}`, "duplicate": `{"action":"set","value":"a","value":"b"}`,
		"escaped dup": `{"action":"set","value":"a","val\u0075e":"b"}`, "trailing": `{"action":"set","value":"v"}x`,
		"bad date": `{"action":"set","value":"v","expires":"2027-13-01"}`, "date with time": `{"action":"set","value":"v","expires":"2027-01-01T00:00:00Z"}`,
		"short date": `{"action":"set","value":"v","expires":"2027-1-1"}`, "number expires": `{"action":"set","value":"v","expires":5}`, "null value": `{"action":"set","value":null}`,
	} {
		if r, ok := DecodeSecret([]byte(body)); ok {
			t.Errorf("%s: accepted %v", name, r)
		}
	}
	// an empty expires means none
	if r, ok := DecodeSecret([]byte(`{"action":"set","value":"v","expires":""}`)); !ok || !r.Expires.IsZero() {
		t.Errorf("%+v %v", r, ok)
	}
}

// Task #1529: version 0 is a create (the store refuses it for a profile that exists).
func TestDecodeFieldsAcceptsVersionZeroForACreate(t *testing.T) {
	r, ok := DecodeFields([]byte(`{"version":0,"description":"","model":"","git_name":"","git_email":""}`))
	if !ok || r.Version != 0 {
		t.Errorf("%+v %v", r, ok)
	}
	b, _ := EncodeFields(r)
	if string(b) != `{"version":0,"description":"","model":"","git_name":"","git_email":""}` {
		t.Errorf("canonical %s", b)
	}
}

// ADR-038 A4 CN5: the body of a connect is exactly `{}`; any key, duplicate, trailing data or non-object is refused, and the encoding is the same for every client.
func TestDecodeConnectIsTheEmptyObjectAlone(t *testing.T) {
	for _, ok := range []string{`{}`, ` {} `, "{\n}"} {
		if !DecodeConnect([]byte(ok)) {
			t.Errorf("refused %q", ok)
		}
	}
	for _, bad := range []string{``, `null`, `[]`, `{"x":1}`, `{"client_id":"a"}`, `{"verification_uri":"https://evil.example"}`, `{} {}`, `{}x`, `"{}"`, `{"a":1,"a":2}`} {
		if DecodeConnect([]byte(bad)) {
			t.Errorf("accepted %q", bad)
		}
	}
	if string(EncodeConnect()) != "{}" {
		t.Errorf("encoded %q", EncodeConnect())
	}
}
