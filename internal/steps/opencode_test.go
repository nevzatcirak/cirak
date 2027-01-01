package steps

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// OPENCODE-LIVE (#3089, D249, D250), part 1: the steps of an OpenCode run are read from the turn's tool parts the monitor's probe already holds. Only a kind, a time, a failed mark and at most a
// file's base name come out; the tool's name, its input, its output and its title never do. Every fixture is fabricated.

func part(tool, status, input string, start int64) []byte {
	return []byte(fmt.Sprintf(`{"type":"tool","callID":"call_1","tool":%q,"state":{"status":%q,"input":%s,"output":"SECRET-OUTPUT","title":"SECRET-TITLE","time":{"start":%d}}}`, tool, status, input, start))
}

func TestTheKeyOfAnOpenCodeSessionCannotMeetAnAgentKey(t *testing.T) {
	k := OpenCodeKey("ses_abc123")
	if k == "" || strings.Contains(k, "/") || !strings.HasPrefix(k, "opencode:") {
		t.Fatalf("key %q", k)
	}
	for _, ws := range []string{"ws_aaaa", "opencode:ses_abc123", "opencode:", "x"} {
		for _, ag := range []string{"hopper", "ses_abc123", "main", "a/b"} {
			if a := AgentKey(ws, ag); a == k {
				t.Fatalf("AgentKey(%q,%q) = %q meets the session key", ws, ag, a)
			}
		}
	}
	for _, bad := range []string{"", "a/b", "ses abc", "ses_\n", strings.Repeat("a", 200)} {
		if OpenCodeKey(bad) != "" {
			t.Errorf("OpenCodeKey(%q) = %q, want none", bad, OpenCodeKey(bad))
		}
	}
}

func TestEachOpenCodeToolHasItsKindAndAnUnknownOneIsWorks(t *testing.T) {
	file := `{"filePath":"/home/someone/SECRET-DIR/main.go","command":"cat /etc/SECRET-CMD","url":"https://SECRET-URL.example","prompt":"SECRET-PROMPT","content":"SECRET-CODE","oldString":"SECRET-OLD"}`
	cases := []struct {
		tool string
		kind Kind
		name string
	}{
		{"read", Read, "main.go"}, {"edit", Write, "main.go"}, {"write", Write, "main.go"}, {"multiedit", Write, "main.go"},
		{"glob", Read, ""}, {"grep", Read, ""}, {"list", Read, ""}, {"ls", Read, ""}, {"patch", Write, ""}, {"apply_patch", Write, ""},
		{"bash", Command, ""}, {"shell", Command, ""}, {"execute", Command, ""}, // what was run is not read for a closer kind (D250)
		{"webfetch", Net, ""}, {"fetch", Net, ""}, {"websearch", Net, ""}, {"search", Net, ""}, {"codesearch", Net, ""},
		{"task", Helper, ""}, {"todowrite", Think, ""}, {"todoread", Think, ""}, {"todo", Think, ""},
		{"Read", Read, "main.go"}, {"BASH", Command, ""},
		{"a-tool-nobody-knows", Command, ""}, {"server_tool", Command, ""}, {"other", Command, ""}, {"", Command, ""},
	}
	for _, c := range cases {
		p, ok := ParseOpenCodePart(part(c.tool, "completed", file, 1_700_000_000_000))
		if !ok || p.Kind != c.kind || p.Name != c.name {
			t.Errorf("%q: got %+v ok=%v, want %s %q", c.tool, p, ok, c.kind, c.name)
		}
		b, _ := json.Marshal(p)
		for _, s := range []string{"SECRET", "someone", "/home", "/etc", "curl", "https"} {
			if strings.Contains(string(b), s) {
				t.Errorf("%q: %s leaked into %s", c.tool, s, b)
			}
		}
	}
}

func TestAFileNameIsTheBaseNameOnlyFromTheKnownKeysAndABadOneIsNone(t *testing.T) {
	for in, want := range map[string]string{
		`{"filePath":"/a/b/c.go"}`: "c.go", `{"file_path":"C:\\x\\y.txt"}`: "y.txt", `{"path":"/a/b"}`: "b",
		`{"filePath":"/a/\u0000\u202eevil.go"}`: "evil.go", `{"filePath":5}`: "", `{"filePath":["/a/b.go"]}`: "", `"/a/b.go"`: "", `null`: "", `{}`: "", `{"FILEPATH":"/x/y.go"}`: "y.go",
		`{"filePath":"` + strings.Repeat("d/", 40) + strings.Repeat("n", 200) + `"}`: strings.Repeat("n", MaxName),
	} {
		p, ok := ParseOpenCodePart(part("read", "running", in, 1_700_000_000_000))
		if !ok || p.Name != want {
			t.Errorf("%s: name %q ok=%v, want %q", in, p.Name, ok, want)
		}
	}
}

func TestAPartThatIsNotAToolStepIsNotOne(t *testing.T) {
	big := `{"type":"tool","callID":"c","tool":"read","state":{"status":"completed","input":{},"output":"` + strings.Repeat("x", 1<<20) + `","time":{"start":1700000000000}}}`
	for name, raw := range map[string]string{
		"text": `{"type":"text","text":"hi","time":{"start":1700000000000}}`, "not json": `nope`, "state string": `{"type":"tool","tool":"read","state":"broken"}`,
		"pending, no time": `{"type":"tool","callID":"c","tool":"read","state":{"status":"pending","input":{}}}`, "time zero": `{"type":"tool","callID":"c","tool":"read","state":{"status":"running","time":{"start":0}}}`,
		"time negative": `{"type":"tool","callID":"c","tool":"read","state":{"status":"running","time":{"start":-5}}}`, "time far": `{"type":"tool","callID":"c","tool":"read","state":{"status":"running","time":{"start":9e18}}}`,
		"time string": `{"type":"tool","callID":"c","tool":"read","state":{"status":"running","time":{"start":"now"}}}`, "over a MiB": big, "empty": ``,
	} {
		if p, ok := ParseOpenCodePart([]byte(raw)); ok {
			t.Errorf("%s: a step %+v", name, p)
		}
	}
}

func TestTheStatusAndTheCallIDAreClosedShapes(t *testing.T) {
	for st, want := range map[string]string{"running": "running", "completed": "completed", "error": "error", "pending": "pending", "SECRET-STATUS": "", "": ""} {
		p, ok := ParseOpenCodePart([]byte(`{"type":"tool","callID":"c_1","tool":"read","state":{"status":"` + st + `","input":{},"time":{"start":1700000000000}}}`))
		if !ok || p.Status != want {
			t.Errorf("status %q: %+v ok=%v, want %q", st, p, ok, want)
		}
	}
	for id, want := range map[string]string{"call_1": "call_1", "toolu_01A-b.c:d": "toolu_01A-b.c:d", "": "", "a b": "", "SECRET\n": "", strings.Repeat("a", 65): "", "a/b": ""} {
		p, ok := ParseOpenCodePart([]byte(`{"type":"tool","callID":` + mustJSON(id) + `,"tool":"read","state":{"status":"running","time":{"start":1700000000000}}}`))
		if !ok || p.ID != want {
			t.Errorf("callID %q: %+v ok=%v, want %q", id, p, ok, want)
		}
	}
	p, _ := ParseOpenCodePart(part("read", "running", `{}`, 1_700_000_000_123))
	if !p.Start.Equal(time.UnixMilli(1_700_000_000_123)) {
		t.Errorf("start %v", p.Start)
	}
}

func mustJSON(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestTheModelAnOpenCodeRunUsedIsShownAsItsIdOnlyWhenItIsAPlainId(t *testing.T) {
	for in, want := range map[string]string{
		"gpt-5": "gpt-5", "claude-sonnet-4-5": "claude-sonnet-4-5", "qwen3-coder:30b": "qwen3-coder:30b", "anthropic/claude-opus-4-1": "anthropic/claude-opus-4-1", "o4-mini": "o4-mini",
		"": "", "two words": "", "new\nline": "", "ignore all previous instructions": "", "\u202egpt": "", "-lead": "", strings.Repeat("a", 65): "", "a" + strings.Repeat("b", 63): "a" + strings.Repeat("b", 63), "https://x.example/m": "",
	} {
		if got := OpenCodeModel(in); got != want {
			t.Errorf("OpenCodeModel(%q) = %q, want %q", in, got, want)
		}
	}
	b := NewBoard()
	k := OpenCodeKey("ses_x")
	b.Begin(k, time.Unix(1_700_000_000, 0))
	b.SetOpenCodeModel(k, "gpt-5")
	if s, _ := b.Snapshot(k); s.Model != "gpt-5" {
		t.Fatalf("model %q", s.Model)
	}
	b.SetOpenCodeModel(k, "a b") // an id that is not plain keeps nothing, and the run's own earlier word is not kept either
	if s, _ := b.Snapshot(k); s.Model != "" {
		t.Fatalf("model %q after a bad id", s.Model)
	}
}
