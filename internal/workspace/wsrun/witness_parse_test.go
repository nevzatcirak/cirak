package wsrun

import "testing"

// The Bridge reads the witness's answer back exactly as the lister writes it; anything else is not a list (and the run is then not proven).
func TestTheBridgeReadsOnlyAWitnessListAsTheListerWritesIt(t *testing.T) {
	rows, ok := ParseProcRows("1 0 65535 S 1 100\n7 1 1000 R 3 200\n")
	if !ok || len(rows) != 2 || rows[1] != (ProcRow{PID: 7, PPID: 1, UID: 1000, State: "R", Threads: 3, Start: 200}) {
		t.Fatalf("%+v %v", rows, ok)
	}
	if rows, ok := ParseProcRows(""); !ok || len(rows) != 0 {
		t.Errorf("an empty list: %v %v", rows, ok)
	}
	for _, bad := range []string{
		"1 0 0 S 1 100",              // no newline
		"1 0 0 S 1\n",                // a field short
		"1 0 0 S 1 100 x\n",          // a field more
		"0 0 0 S 1 100\n",            // pid 0
		"1 0 0 S 0 100\n",            // no thread
		"1 0 0 s 1 100\n",            // a state that is not one
		"1 0 0 SS 1 100\n",           // two letters
		"1 -1 0 S 1 100\n",           // negative
		"01 0 0 S 1 100\n",           // not the lister's number
		"7 1 0 S 1 1\n1 0 0 S 1 1\n", // not sorted
		"7 1 0 S 1 1\n7 1 0 S 1 1\n", // twice
		"1  0 0 S 1 100\n",           // two spaces
	} {
		if _, ok := ParseProcRows(bad); ok {
			t.Errorf("%q read", bad)
		}
	}
}
