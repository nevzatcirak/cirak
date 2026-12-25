package wsrun

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestFramesRoundTripAndRefuseWhatIsNotAFrame(t *testing.T) {
	var b []byte
	b = AppendFrame(b, FrameData, []byte("abc"))
	b = AppendFrame(b, FrameEOF, nil)
	b = AppendFrame(b, FrameInt, nil)
	b = AppendFrame(b, FrameTerm, nil)
	r := bytes.NewReader(b)
	for _, want := range []struct {
		typ byte
		p   string
	}{{FrameData, "abc"}, {FrameEOF, ""}, {FrameInt, ""}, {FrameTerm, ""}} {
		typ, p, err := ReadFrame(r)
		if err != nil || typ != want.typ || string(p) != want.p {
			t.Fatalf("frame %c %q %v", typ, p, err)
		}
	}
	for name, raw := range map[string][]byte{
		"unknown type":            AppendFrame(nil, 'K', nil),
		"over the bound":          AppendFrame(nil, FrameData, make([]byte, MaxFrame+1)),
		"a signal with a payload": AppendFrame(nil, FrameInt, []byte("9")),
		"truncated":               AppendFrame(nil, FrameData, []byte("abc"))[:6],
	} {
		if _, _, err := ReadFrame(bytes.NewReader(raw)); err == nil {
			t.Errorf("%s was read as a frame", name)
		}
	}
}

func TestOnlyAWellFormedMarkerIsAMarker(t *testing.T) {
	for _, r := range []Result{{Code: 0, GroupEmpty: true}, {Code: 130, Signal: 2, GroupEmpty: true}, {Code: 143, Signal: 15}, {Code: 3, GroupEmpty: true}, {Code: 0, Left: 3}} {
		got, ok := ParseMarker(Marker(r))
		if !ok || got != r {
			t.Fatalf("%+v -> %+v %v", r, got, ok)
		}
	}
	for _, s := range []string{
		"cirak-ws-run reaped exit=0 signal=0 group=empty",             // no separator
		"\x1ecirak-ws-run reaped exit=0 signal=0",                     // short
		"\x1ecirak-ws-run reaped exit=0 signal=0 group=maybe",         // unknown group word
		"\x1ecirak-ws-run reaped exit=300 signal=0 group=empty",       // out of range
		"\x1ecirak-ws-run reaped exit=0 signal=0 group=empty extra=1", // extra field
		"\x1ecirak-ws-run reaped exit=-1 signal=0 group=empty",
	} {
		if _, ok := ParseMarker(s); ok {
			t.Errorf("%q parsed as a marker", strings.TrimPrefix(s, "\x1e"))
		}
	}
}

// VP1: `cirak-ws-run version` is the start-time proof that the wrapper itself runs from the volume in an image: one fixed line, exit 0, nothing started.
func TestVersionPrintsItsLineAndExitsZero(t *testing.T) {
	var out, errb strings.Builder
	if code := Run([]string{"version"}, Options{Stdout: &out, Stderr: &errb}); code != 0 || out.String() != VersionLine+"\n" || errb.Len() != 0 {
		t.Errorf("version: code %d, stdout %q, stderr %q", code, out.String(), errb.String())
	}
	for _, bad := range [][]string{{"version", "x"}, {"Version"}, {"--version"}} {
		var o strings.Builder
		if code := Run(bad, Options{Stdout: &o, Stderr: io.Discard}); code != 125 || o.Len() != 0 {
			t.Errorf("%v: code %d, stdout %q: only the bare word is the version command", bad, code, o.String())
		}
	}
}
