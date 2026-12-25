// Package ports is the record of a workspace's opened ports (ADR-038 A5 section 4, task #1812, slice PT3): `<state_dir>/<id>/ports.json` and, for the one public port of the Bridge,
// `<state_dir>/public/<token>`. It has the strict decoder that every reader uses (the provider and the console's gate read the same files with the same function) and the single
// writer: every change of either file goes through Store.update, under one lock, as a temporary file in the same directory, fsync, rename and an fsync of the directory.
//
// The record is the Bridge's: the container cannot write it (nothing of `<state_dir>/<id>/` itself is mounted), and nothing but this package writes it. A file that is not exactly the
// closed shape is unreadable, and an unreadable record means every port of that workspace is closed (fail closed): the readers get ErrUnreadable and must open nothing.
package ports

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/portrule"
)

const (
	// FileName is the record's name in the workspace's own directory.
	FileName = "ports.json"
	// PublicDir is the directory of the public tokens in the state directory.
	PublicDir = "public"
	// MaxBytes bounds the record and a token file.
	MaxBytes = 4 << 10
	// MaxPorts is the most ports one workspace may have open (ADR-038 A5 3.1: at most 8 more sockets).
	MaxPorts = 8
	// MaxBy bounds who opened a port.
	MaxBy = 64

	// HostOriginal and HostLocalhost are the two values of a port's host_header: the request's own host is passed (the default), or `Host: localhost:<port>` (DQ-P5).
	HostOriginal  = "original"
	HostLocalhost = "localhost"

	version = 1
)

var (
	// ErrUnreadable is a record (or a token file) that is not exactly the closed shape, or not a private regular file of the Bridge: every port of that workspace is closed.
	ErrUnreadable = errors.New("ports: the record is unreadable")
	// ErrPort is a port outside the rule of ADR-038 A5 3.2 (internal/workspace/portrule).
	ErrPort = errors.New("ports: not an application port")
	// ErrFull is an open beyond MaxPorts.
	ErrFull = errors.New("ports: the workspace has the most ports open already")
	// ErrNotOpen is a change of a port that is not in the record.
	ErrNotOpen = errors.New("ports: the port is not open")
	// ErrBy is a `by` outside [A-Za-z0-9:_.-]{1,64}.
	ErrBy = errors.New("ports: who opened the port is not a valid name")
	// ErrSetting is a host_header that is neither original nor localhost.
	ErrSetting = errors.New("ports: not a setting of a port")
	// ErrWorkspace is an id that is not a workspace id, or a workspace with no directory.
	ErrWorkspace = errors.New("ports: no such workspace")
	// ErrToken is a public token outside its shape, or an end time that is not in the future.
	ErrToken = errors.New("ports: not a public token or end time")
	// ErrStore is a write that failed: nothing was changed.
	ErrStore = errors.New("ports: the record could not be written")
)

// Port is one opened port. A zero Confirmed or PublicUntil is the record's null.
type Port struct {
	Port        int
	Opened      time.Time
	By          string
	HostHeader  string
	Siblings    bool
	Confirmed   time.Time
	PublicUntil time.Time
}

// Record is a workspace's opened ports, in the order of the port number.
type Record struct {
	Ports []Port
}

// Find returns the entry of port.
func (r Record) Find(port int) (Port, bool) {
	for _, p := range r.Ports {
		if p.Port == port {
			return p, true
		}
	}
	return Port{}, false
}

// ValidBy reports whether s may be the `by` of an entry: a login, or `mcp:<client>`, of [A-Za-z0-9:_.-], 1 to 64 bytes.
func ValidBy(s string) bool {
	if len(s) < 1 || len(s) > MaxBy {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !byChar(s[i]) {
			return false
		}
	}
	return true
}

func byChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == ':' || c == '_' || c == '.' || c == '-'
}

// ByMCP is the `by` of a port Chat opened: `mcp:` and the client's name cut to the charset (every other byte dropped) and to the bound; a name with nothing left is `mcp:unknown`.
func ByMCP(client string) string {
	b := []byte("mcp:")
	for i := 0; i < len(client) && len(b) < MaxBy; i++ {
		if byChar(client[i]) {
			b = append(b, client[i])
		}
	}
	if len(b) == len("mcp:") {
		return "mcp:unknown"
	}
	return string(b)
}

// FromMCP reports whether the port was opened by Chat: its first visit is asked (ADR-038 A5 section 4, the interstitial) until Confirmed is set. It reads only the prefix, so every
// writer of a port Chat opened (PT4, PT10) must use ByMCP, never a login: a Chat port written without `mcp:` would skip the interstitial (#1830 P3-3). A login spelled `mcp:x` is read
// as Chat's, the stricter side.
func (p Port) FromMCP() bool { return len(p.By) > 4 && p.By[:4] == "mcp:" }

type wirePort struct {
	Port        int     `json:"port"`
	Opened      string  `json:"opened"`
	By          string  `json:"by"`
	HostHeader  string  `json:"host_header"`
	Siblings    bool    `json:"siblings"`
	Confirmed   *string `json:"confirmed"`
	PublicUntil *string `json:"public_until"`
}

var (
	topKeys  = []string{"v", "ports"}
	portKeys = []string{"port", "opened", "by", "host_header", "siblings", "confirmed", "public_until"}
)

// exactKeys is true when m has exactly the keys named, spelled exactly so: the count is part of the check (a key in another case is one more key, never the same one).
func exactKeys(m map[string]json.RawMessage, names []string) bool {
	if len(m) != len(names) {
		return false
	}
	for _, k := range names {
		if _, ok := m[k]; !ok {
			return false
		}
	}
	return true
}

// Decode is the one strict decoder of the record: exactly `{"v":1,"ports":[...]}`, each entry exactly its seven keys, no duplicate key anywhere, at most MaxBytes and MaxPorts, every port
// under the rule and none twice, every time an RFC 3339 instant in UTC to the second, `by` in its charset, host_header one of its two words. Anything else is ErrUnreadable.
func Decode(raw []byte) (Record, error) {
	if len(raw) > MaxBytes || noDuplicateKeys(raw) != nil {
		return Record{}, ErrUnreadable
	}
	// the keys are read through a map, never a struct: encoding/json matches a struct's keys without regard to case and lets the last spelling win ("Ports", "portſ"), so the
	// exact key set is checked here, as it is for an entry
	var top map[string]json.RawMessage
	if strictDecode(raw, &top) != nil || !exactKeys(top, topKeys) {
		return Record{}, ErrUnreadable
	}
	var v int
	var ports []json.RawMessage
	if strictDecode(top["v"], &v) != nil || v != version || string(top["ports"]) == "null" || strictDecode(top["ports"], &ports) != nil || len(ports) > MaxPorts {
		return Record{}, ErrUnreadable
	}
	var r Record
	seen := map[int]bool{}
	for _, pr := range ports {
		p, err := decodePort(pr)
		if err != nil || seen[p.Port] {
			return Record{}, ErrUnreadable
		}
		seen[p.Port] = true
		r.Ports = append(r.Ports, p)
	}
	sort.Slice(r.Ports, func(i, j int) bool { return r.Ports[i].Port < r.Ports[j].Port })
	return r, nil
}

func decodePort(raw json.RawMessage) (Port, error) {
	var keys map[string]json.RawMessage
	if strictDecode(raw, &keys) != nil || !exactKeys(keys, portKeys) {
		return Port{}, ErrUnreadable
	}
	// a JSON null decodes as the zero value: for port, opened, by and host_header that value fails its own check below; siblings has no failing zero, so it must be a literal boolean
	if s := string(keys["siblings"]); s != "true" && s != "false" {
		return Port{}, ErrUnreadable
	}
	// the struct decoder folds case, but exactKeys has already held that the object has exactly the seven names, spelled exactly so: there is no other spelling for it to fold
	var w wirePort
	if strictDecode(raw, &w) != nil || !portrule.App(w.Port) || !ValidBy(w.By) || (w.HostHeader != HostOriginal && w.HostHeader != HostLocalhost) {
		return Port{}, ErrUnreadable
	}
	p := Port{Port: w.Port, By: w.By, HostHeader: w.HostHeader, Siblings: w.Siblings}
	var ok bool
	if p.Opened, ok = parseTime(w.Opened); !ok {
		return Port{}, ErrUnreadable
	}
	if w.Confirmed != nil {
		if p.Confirmed, ok = parseTime(*w.Confirmed); !ok {
			return Port{}, ErrUnreadable
		}
	}
	if w.PublicUntil != nil {
		if p.PublicUntil, ok = parseTime(*w.PublicUntil); !ok {
			return Port{}, ErrUnreadable
		}
	}
	return p, nil
}

// Encode is the record's one encoding: compact, the ports in order, every time in UTC to the second. It refuses a record Decode would refuse.
func Encode(r Record) ([]byte, error) {
	ps := append([]Port(nil), r.Ports...)
	sort.Slice(ps, func(i, j int) bool { return ps[i].Port < ps[j].Port })
	w := struct {
		V     int        `json:"v"`
		Ports []wirePort `json:"ports"`
	}{V: version, Ports: []wirePort{}}
	for _, p := range ps {
		wp := wirePort{Port: p.Port, Opened: formatTime(p.Opened), By: p.By, HostHeader: p.HostHeader, Siblings: p.Siblings}
		if !p.Confirmed.IsZero() {
			s := formatTime(p.Confirmed)
			wp.Confirmed = &s
		}
		if !p.PublicUntil.IsZero() {
			s := formatTime(p.PublicUntil)
			wp.PublicUntil = &s
		}
		w.Ports = append(w.Ports, wp)
	}
	raw, err := json.Marshal(w)
	if err != nil {
		return nil, ErrStore
	}
	if _, err := Decode(raw); err != nil {
		return nil, ErrStore
	}
	return raw, nil
}

// Public is the content of `<state_dir>/public/<token>`: which port of which workspace the token names, until when.
type Public struct {
	ID    string
	Port  int
	Until time.Time
}

// Active reports whether the publication has not ended at now: the gate asks it on every new connection, so a missed timer cannot extend a public port.
func (p Public) Active(now time.Time) bool { return now.Before(p.Until) }

// DecodePublic is the strict decoder of a token file: exactly `{"v":1,"id":"ws_...","port":3000,"until":"<RFC3339>"}`.
func DecodePublic(raw []byte) (Public, error) {
	if len(raw) > MaxBytes || noDuplicateKeys(raw) != nil {
		return Public{}, ErrUnreadable
	}
	var keys map[string]json.RawMessage
	if strictDecode(raw, &keys) != nil || len(keys) != 4 {
		return Public{}, ErrUnreadable
	}
	for _, k := range []string{"v", "id", "port", "until"} {
		if v, ok := keys[k]; !ok || string(v) == "null" {
			return Public{}, ErrUnreadable
		}
	}
	var w struct {
		V     int    `json:"v"`
		ID    string `json:"id"`
		Port  int    `json:"port"`
		Until string `json:"until"`
	}
	if strictDecode(raw, &w) != nil || w.V != version || !validID(w.ID) || !portrule.App(w.Port) {
		return Public{}, ErrUnreadable
	}
	u, ok := parseTime(w.Until)
	if !ok {
		return Public{}, ErrUnreadable
	}
	return Public{ID: w.ID, Port: w.Port, Until: u}, nil
}

func encodePublic(p Public) ([]byte, error) {
	raw, err := json.Marshal(struct {
		V     int    `json:"v"`
		ID    string `json:"id"`
		Port  int    `json:"port"`
		Until string `json:"until"`
	}{version, p.ID, p.Port, formatTime(p.Until)})
	if err != nil {
		return nil, ErrStore
	}
	if _, err := DecodePublic(raw); err != nil {
		return nil, ErrStore
	}
	return raw, nil
}

func strictDecode(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return ErrUnreadable
	}
	return nil
}

// noDuplicateKeys walks the document and refuses an object that names a key twice (encoding/json keeps the last one silently).
func noDuplicateKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	type frame struct {
		obj    bool
		keys   map[string]bool
		expect bool // in an object: the next token is a key
	}
	var st []*frame
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		var top *frame
		if len(st) > 0 {
			top = st[len(st)-1]
		}
		if top != nil && top.obj && top.expect {
			if d, ok := tok.(json.Delim); ok && d == '}' {
				st = st[:len(st)-1]
				if len(st) > 0 && st[len(st)-1].obj {
					st[len(st)-1].expect = true
				}
				continue
			}
			k, ok := tok.(string)
			if !ok || top.keys[k] {
				return ErrUnreadable
			}
			top.keys[k] = true
			top.expect = false
			continue
		}
		switch d, _ := tok.(json.Delim); d {
		case '{':
			st = append(st, &frame{obj: true, keys: map[string]bool{}, expect: true})
			continue
		case '[':
			st = append(st, &frame{})
			continue
		case '}', ']':
			st = st[:len(st)-1]
		}
		if len(st) > 0 && st[len(st)-1].obj {
			st[len(st)-1].expect = true
		}
	}
}

func parseTime(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil || t.UTC().Format(time.RFC3339) != s {
		return time.Time{}, false
	}
	return t.UTC(), true
}

func formatTime(t time.Time) string { return t.UTC().Truncate(time.Second).Format(time.RFC3339) }
