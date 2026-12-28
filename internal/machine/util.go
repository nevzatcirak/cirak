package machine

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"strings"
)

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

func splitComma(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

func equalFold(a, b string) bool { return strings.EqualFold(a, b) }

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

// exactKeys says whether the JSON object b has only the keys of the struct type of v, written exactly as the tags say, none twice; a struct-typed field is checked the same way, down.
// encoding/json alone matches a key without regard to case and keeps the last of two equal keys, which is not "a closed protocol".
func exactKeys(b []byte, v any) bool {
	t := reflect.TypeOf(v)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return exactKeysOf(b, t)
}

func exactKeysOf(b []byte, t reflect.Type) bool {
	if t.Kind() != reflect.Struct {
		return true
	}
	fields := map[string]reflect.Type{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name := strings.Split(f.Tag.Get("json"), ",")[0]
		if name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		ft := f.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		fields[name] = ft
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for dec.More() {
		kt, err := dec.Token()
		key, ok := kt.(string)
		if err != nil || !ok {
			return false
		}
		ft, known := fields[key]
		if !known || seen[key] {
			return false
		}
		seen[key] = true
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			return false
		}
		if ft.Kind() == reflect.Struct && !exactKeysOf(raw, ft) {
			return false
		}
	}
	return true
}
