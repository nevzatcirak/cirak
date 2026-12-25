package ports

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/portrule"
)

const goodEntry = `{"port":3000,"opened":"2026-12-25T10:00:00Z","by":"nevzat","host_header":"original","siblings":false,"confirmed":null,"public_until":null}`

func rec(entries ...string) string { return `{"v":1,"ports":[` + strings.Join(entries, ",") + `]}` }

func entry(port string) string { return strings.Replace(goodEntry, `"port":3000`, `"port":`+port, 1) }

func TestTheStrictDecoderReadsExactlyTheClosedShape(t *testing.T) {
	r, err := Decode([]byte(rec(goodEntry, `{"port":5173,"opened":"2026-12-25T10:00:01Z","by":"mcp:claude.ai","host_header":"localhost","siblings":true,"confirmed":"2026-12-25T10:05:00Z","public_until":"2026-12-25T11:00:00Z"}`)))
	if err != nil || len(r.Ports) != 2 {
		t.Fatalf("%v %v", r, err)
	}
	p, ok := r.Find(5173)
	if !ok || p.By != "mcp:claude.ai" || !p.FromMCP() || p.HostHeader != HostLocalhost || !p.Siblings || p.Confirmed.IsZero() || p.PublicUntil.Format(time.RFC3339) != "2026-12-25T11:00:00Z" {
		t.Errorf("%+v", p)
	}
	if p, _ := r.Find(3000); p.FromMCP() || !p.Confirmed.IsZero() || !p.PublicUntil.IsZero() {
		t.Errorf("%+v", p)
	}
	if r, err := Decode([]byte(`{"v":1,"ports":[]}`)); err != nil || len(r.Ports) != 0 {
		t.Errorf("empty: %v %v", r, err)
	}
}

func TestEveryOtherShapeIsUnreadable(t *testing.T) {
	nine := make([]string, 9)
	for i := range nine {
		nine[i] = entry(strconv.Itoa(3000 + i))
	}
	big := `{"v":1,"ports":[],"x":"` + strings.Repeat("a", MaxBytes) + `"}`
	for name, raw := range map[string]string{
		"extra top key":        `{"v":1,"ports":[],"x":1}`,
		"no v":                 `{"ports":[]}`,
		"v 2":                  `{"v":2,"ports":[]}`,
		"v as text":            `{"v":"1","ports":[]}`,
		"no ports":             `{"v":1}`,
		"ports null":           `{"v":1,"ports":null}`,
		"duplicate top key":    `{"v":1,"v":1,"ports":[]}`,
		"duplicate entry key":  rec(strings.Replace(goodEntry, `"by":"nevzat"`, `"by":"nevzat","by":"other"`, 1)),
		"extra entry key":      rec(strings.Replace(goodEntry, `"siblings":false`, `"siblings":false,"x":1`, 1)),
		"missing entry key":    rec(strings.Replace(goodEntry, `,"public_until":null`, ``, 1)),
		"duplicate port":       rec(goodEntry, goodEntry),
		"nine ports":           rec(nine...),
		"4096":                 rec(entry("4096")),
		"8080":                 rec(entry("8080")),
		"1023":                 rec(entry("1023")),
		"65536":                rec(entry("65536")),
		"0":                    rec(entry("0")),
		"negative":             rec(entry("-3000")),
		"port as text":         rec(entry(`"3000"`)),
		"port with a fraction": rec(entry("3000.5")),
		"port as exponent":     rec(entry("3e3")),
		"port null":            rec(entry("null")),
		"siblings null":        rec(strings.Replace(goodEntry, `"siblings":false`, `"siblings":null`, 1)),
		"siblings as text":     rec(strings.Replace(goodEntry, `"siblings":false`, `"siblings":"false"`, 1)),
		"host_header other":    rec(strings.Replace(goodEntry, `"original"`, `"evil.example"`, 1)),
		"host_header null":     rec(strings.Replace(goodEntry, `"host_header":"original"`, `"host_header":null`, 1)),
		"by with a space":      rec(strings.Replace(goodEntry, `"nevzat"`, `"nev zat"`, 1)),
		"by with a slash":      rec(strings.Replace(goodEntry, `"nevzat"`, `"../x"`, 1)),
		"by empty":             rec(strings.Replace(goodEntry, `"nevzat"`, `""`, 1)),
		"by 65 bytes":          rec(strings.Replace(goodEntry, `"nevzat"`, `"`+strings.Repeat("a", 65)+`"`, 1)),
		"by null":              rec(strings.Replace(goodEntry, `"by":"nevzat"`, `"by":null`, 1)),
		"opened not UTC":       rec(strings.Replace(goodEntry, `10:00:00Z`, `10:00:00+01:00`, 1)),
		"opened fractional":    rec(strings.Replace(goodEntry, `10:00:00Z`, `10:00:00.5Z`, 1)),
		"opened not a time":    rec(strings.Replace(goodEntry, `2026-12-25T10:00:00Z`, `yesterday`, 1)),
		"opened null":          rec(strings.Replace(goodEntry, `"opened":"2026-12-25T10:00:00Z"`, `"opened":null`, 1)),
		"confirmed not a time": rec(strings.Replace(goodEntry, `"confirmed":null`, `"confirmed":"soon"`, 1)),
		"public not a time":    rec(strings.Replace(goodEntry, `"public_until":null`, `"public_until":1`, 1)),
		"trailing data":        rec(goodEntry) + ` {}`,
		"two documents":        rec() + rec(),
		"not an object":        `[]`,
		"empty":                ``,
		"over 4 KiB":           big,
		"entry not an object":  `{"v":1,"ports":[3000]}`,
		// FIX-1818 (#1830 P2-1, #1829 P3-1/P3-2): keys are exact in case at every level; encoding/json's struct decoder folds case and lets the last spelling win
		"top V twice in two cases":   `{"v":1,"ports":[],"V":1}`,
		"top Ports replaces ports":   `{"v":1,"ports":[],"Ports":[` + goodEntry + `]}`,
		"top Ports only":             `{"Ports":[` + goodEntry + `],"v":1}`,
		"top long s folds to ports":  `{"v":1,"ports":[` + goodEntry + `],"port\u017f":[]}`,
		"top V only":                 `{"V":1,"ports":[]}`,
		"top PORTS only":             `{"v":1,"PORTS":[]}`,
		"entry PORT replaces port":   rec(strings.Replace(goodEntry, `"public_until":null`, `"public_until":null,"PORT":9999`, 1)),
		"entry Port instead of port": rec(strings.Replace(goodEntry, `"port":3000`, `"Port":3000`, 1)),
	} {
		if _, err := Decode([]byte(raw)); err != ErrUnreadable {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The record and the wrapper read one rule (ADR-038 A5 3.2): every number of the rule's table is a readable port exactly when the rule says app.
func TestTheRecordHoldsPortsToTheOneTableOfTheRule(t *testing.T) {
	f, err := os.Open("../portrule/testdata/rule.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	rows := 0
	for sc.Scan() {
		l := sc.Text()
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		i := strings.LastIndexByte(l, ' ')
		txt, err := strconv.Unquote(l[:i])
		if err != nil {
			t.Fatal(err)
		}
		rows++
		n, ok := portrule.Parse(txt)
		if !ok {
			continue // not a number: no record can carry it as one
		}
		_, derr := Decode([]byte(rec(entry(strconv.Itoa(n)))))
		if (derr == nil) != (l[i+1:] == "app") {
			t.Errorf("port %d in the record: %v, the table says %s", n, derr, l[i+1:])
		}
		var s Store
		_, oerr := s.Open("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", n, "x", time.Now())
		if (oerr != ErrPort) != (l[i+1:] == "app") {
			t.Errorf("Open(%d): %v, the table says %s", n, oerr, l[i+1:])
		}
	}
	if rows < 30 {
		t.Fatalf("%d rows", rows)
	}
}

func TestTheEncodingIsTheDecodersShapeAndRefusesWhatItWouldRefuse(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 900, time.FixedZone("x", 3600))
	r := Record{Ports: []Port{{Port: 5173, Opened: now, By: "mcp:x", HostHeader: HostOriginal}, {Port: 3000, Opened: now, By: "nevzat", HostHeader: HostLocalhost, Siblings: true, Confirmed: now}}}
	raw, err := Encode(r)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"v":1,"ports":[{"port":3000,"opened":"2026-12-25T09:00:00Z","by":"nevzat","host_header":"localhost","siblings":true,"confirmed":"2026-12-25T09:00:00Z","public_until":null},` +
		`{"port":5173,"opened":"2026-12-25T09:00:00Z","by":"mcp:x","host_header":"original","siblings":false,"confirmed":null,"public_until":null}]}`; string(raw) != want {
		t.Errorf("encoding:\n%s\n%s", raw, want)
	}
	if back, err := Decode(raw); err != nil || len(back.Ports) != 2 || back.Ports[0].Port != 3000 {
		t.Errorf("%v %v", back, err)
	}
	if raw, err := Encode(Record{}); err != nil || string(raw) != `{"v":1,"ports":[]}` {
		t.Errorf("%s %v", raw, err)
	}
	for _, bad := range []Port{{Port: 4096, Opened: now, By: "x", HostHeader: HostOriginal}, {Port: 3000, Opened: now, By: "a b", HostHeader: HostOriginal}, {Port: 3000, Opened: now, By: "x", HostHeader: "x"}} {
		if _, err := Encode(Record{Ports: []Port{bad}}); err != ErrStore {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

func TestWhoOpenedAPortIsALoginOrMcpAndTheClientsNameIsCut(t *testing.T) {
	for in, want := range map[string]string{
		"claude.ai":              "mcp:claude.ai",
		"Claude Desktop (1.2)":   "mcp:ClaudeDesktop1.2",
		"":                       "mcp:unknown",
		"<script>/../":           "mcp:script..",
		"çırak":                  "mcp:rak",
		strings.Repeat("a", 100): "mcp:" + strings.Repeat("a", 60),
		"\x00\n\t":               "mcp:unknown",
		"a:b_c.d-e":              "mcp:a:b_c.d-e",
	} {
		got := ByMCP(in)
		if got != want || !ValidBy(got) {
			t.Errorf("ByMCP(%q) = %q, want %q", in, got, want)
		}
	}
	for _, s := range []string{"nevzat", "a", strings.Repeat("Z", 64), "mcp:x", "a.b-c_d:e"} {
		if !ValidBy(s) {
			t.Errorf("ValidBy(%q)", s)
		}
	}
	for _, s := range []string{"", strings.Repeat("a", 65), "a b", "a/b", "a\nb", "ç"} {
		if ValidBy(s) {
			t.Errorf("ValidBy(%q)", s)
		}
	}
	if (Port{By: "mcp:"}).FromMCP() || (Port{By: "nevzat"}).FromMCP() || !(Port{By: "mcp:x"}).FromMCP() {
		t.Error("FromMCP")
	}
}

func TestATokenFileIsExactlyItsShape(t *testing.T) {
	good := `{"v":1,"id":"ws_aaaaaaaaaaaaaaaaaaaaaaaaaa","port":3000,"until":"2026-12-25T11:00:00Z"}`
	p, err := DecodePublic([]byte(good))
	if err != nil || p.ID != "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa" || p.Port != 3000 {
		t.Fatalf("%+v %v", p, err)
	}
	if !p.Active(p.Until.Add(-time.Second)) || p.Active(p.Until) || p.Active(p.Until.Add(time.Second)) {
		t.Error("Active")
	}
	for name, raw := range map[string]string{
		"extra key":     strings.Replace(good, `"port":3000`, `"port":3000,"x":1`, 1),
		"duplicate key": strings.Replace(good, `"port":3000`, `"port":3000,"port":3001`, 1),
		"no until":      strings.Replace(good, `,"until":"2026-12-25T11:00:00Z"`, ``, 1),
		"until null":    strings.Replace(good, `"2026-12-25T11:00:00Z"`, `null`, 1),
		"v 2":           strings.Replace(good, `"v":1`, `"v":2`, 1),
		"bad id":        strings.Replace(good, `ws_aaaa`, `ws_AAAA`, 1),
		"id null":       strings.Replace(good, `"ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"`, `null`, 1),
		"4096":          strings.Replace(good, `3000`, `4096`, 1),
		"port null":     strings.Replace(good, `3000`, `null`, 1),
		"until local":   strings.Replace(good, `11:00:00Z`, `11:00:00+02:00`, 1),
		"trailing":      good + `1`,
	} {
		if _, err := DecodePublic([]byte(raw)); err != ErrUnreadable {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func ExampleByMCP() {
	fmt.Println(ByMCP("Claude Desktop"))
	// Output: mcp:ClaudeDesktop
}
