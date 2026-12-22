package profiles

import (
	"bytes"
	"strings"
	"testing"
)

const ocGoodBody = `{"model":"acme/big-1","provider":{"acme":{"options":{"apiKey":{"secret":"acme_key"},"baseURL":"https://api.acme.example/v1"},"models":{"big-1":{}}}}}`

func TestTheOpenCodeRequestIsDecodedStrictlyAndReEncodedCanonically(t *testing.T) {
	a, ok1 := DecodeOpenCode([]byte(`{"version":3,"body":` + ocGoodBody + `}`))
	b, ok2 := DecodeOpenCode([]byte(` {"body": {"provider":{"acme":{"models":{"big-1":{}},"options":{"baseURL":"https://api.acme.example/v1","apiKey":{"secret":"acme_key"}}}},"model":"acme/big-1"},"version":3} `))
	if !ok1 || !ok2 || a.Version != 3 || !bytes.Equal(a.Body, b.Body) || len(a.Body) == 0 {
		t.Fatalf("%v %v %+v %+v", ok1, ok2, a, b)
	}
	e1, err1 := EncodeOpenCode(a)
	e2, err2 := EncodeOpenCode(b)
	if err1 != nil || err2 != nil || !bytes.Equal(e1, e2) || bytes.ContainsAny(e1, "\n") || !strings.HasPrefix(string(e1), `{"version":3,"body":{`) {
		t.Fatalf("%v %v\n%s\n%s", err1, err2, e1, e2)
	}
	// what the gate forwards decodes again to the same request
	if c, ok := DecodeOpenCode(e1); !ok || c.Version != 3 || !bytes.Equal(c.Body, a.Body) {
		t.Errorf("not a fixed point: %v %+v", ok, c)
	}
	// null clears the body
	cl, ok := DecodeOpenCode([]byte(`{"version":4,"body":null}`))
	if !ok || cl.Body != nil || cl.Version != 4 {
		t.Fatalf("%v %+v", ok, cl)
	}
	if e, err := EncodeOpenCode(cl); err != nil || string(e) != `{"version":4,"body":null}` {
		t.Errorf("%q %v", e, err)
	}
}

func TestTheOpenCodeRequestRefusesWhatIsNotExactlyThatShape(t *testing.T) {
	for name, raw := range map[string]string{
		"empty":               ``,
		"not an object":       `[]`,
		"no version":          `{"body":null}`,
		"no body":             `{"version":2}`,
		"version 0":           `{"version":0,"body":null}`,
		"version string":      `{"version":"2","body":null}`,
		"version float":       `{"version":2.0,"body":null}`,
		"unknown key":         `{"version":2,"body":null,"x":1}`,
		"upper-case key":      `{"version":2,"Body":null}`,
		"duplicate version":   `{"version":2,"version":3,"body":null}`,
		"duplicate body":      `{"version":2,"body":null,"body":{}}`,
		"duplicate in body":   `{"version":2,"body":{"model":"a/b","model":"a/c"}}`,
		"trailing data":       `{"version":2,"body":null} {}`,
		"body is a string":    `{"version":2,"body":"{}"}`,
		"body is an array":    `{"version":2,"body":[]}`,
		"widening key":        `{"version":2,"body":{"permission":{"bash":"allow"}}}`,
		"agent tools":         `{"version":2,"body":{"agent":{"a":{"description":"d","tools":{"bash":true}}}}}`,
		"literal key":         `{"version":2,"body":{"provider":{"acme":{"options":{"apiKey":"sk-x"},"models":{"m":{}}}}}}`,
		"body over the bound": `{"version":2,"body":{"agent":{"a":{"description":"d","prompt":"` + strings.Repeat("a", 17<<10) + `"}}}}`,
	} {
		if _, ok := DecodeOpenCode([]byte(raw)); ok {
			t.Errorf("%s was accepted", name)
		}
	}
	// a body of the largest accepted size is accepted (the envelope is not the 8 KiB of the other bodies)
	big := `{"version":2,"body":{"agent":{"a":{"description":"d","prompt":"` + strings.Repeat("a", 4000) + `"},"b":{"description":"d","prompt":"` + strings.Repeat("b", 4000) + `"}}}}`
	if _, ok := DecodeOpenCode([]byte(big)); !ok {
		t.Error("a body of about 8 KiB was refused")
	}
}
