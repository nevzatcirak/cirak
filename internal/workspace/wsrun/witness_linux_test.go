package wsrun

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func fakeProc(t *testing.T, procs map[int][2]string) string {
	t.Helper()
	root := t.TempDir()
	for pid, f := range procs {
		d := filepath.Join(root, strconv.Itoa(pid))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "stat"), []byte(f[0]), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "status"), []byte(f[1]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "self"), 0o755); err != nil { // not a pid: skipped
		t.Fatal(err)
	}
	return root
}

// stat lays out /proc/<pid>/stat: pid (comm) state ppid ... with num_threads as field 20 and starttime as field 22.
func stat(pid int, comm string, state string, ppid, threads int, start int64) string {
	f := []string{strconv.Itoa(pid), "(" + comm + ")", state, strconv.Itoa(ppid)}
	for i := 5; i <= 19; i++ {
		f = append(f, "0")
	}
	f = append(f, strconv.Itoa(threads), "0", strconv.FormatInt(start, 10), "0", "0")
	return strings.Join(f, " ") + "\n"
}

func status(uid int) string {
	return "Name:\tx\nUid:\t" + strconv.Itoa(uid) + "\t" + strconv.Itoa(uid) + "\t" + strconv.Itoa(uid) + "\t" + strconv.Itoa(uid) + "\n"
}

// K8S-6b (task #2640/#2660, D201 DQ-2640-1 (a)): the witness container lists the pod's processes, which it sees through the pod's shared process namespace. One line per process: pid,
// parent, uid, state, threads and start (clock ticks since boot: with the pid it names a process for as long as the pod lives), sorted by pid. A comm with spaces and parentheses does not
// move the fields; an entry that is not a process is skipped; a process that went away between the listing and its read is skipped.
func TestTheWitnessListsThePodsProcesses(t *testing.T) {
	root := fakeProc(t, map[int][2]string{
		1:  {stat(1, "pause", "S", 0, 1, 100), status(65535)},
		7:  {stat(7, "a b) (c", "S", 1, 3, 200), status(1000)},
		12: {stat(12, "sh", "Z", 7, 1, 300), status(1000)},
	})
	if err := os.MkdirAll(filepath.Join(root, "99"), 0o755); err != nil { // a process that ended after the listing: its files are gone
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := Run([]string{WitnessCommand}, Options{ProcRoot: root, Stdout: &out, Stderr: &errb}); code != 0 {
		t.Fatalf("exit %d %q", code, errb.String())
	}
	want := "1 0 65535 S 1 100\n7 1 1000 S 3 200\n12 7 1000 Z 1 300\n"
	if out.String() != want {
		t.Errorf("got\n%s\nwant\n%s", out.String(), want)
	}
	// a broken entry fails the whole list: the witness never answers with a part
	if err := os.WriteFile(filepath.Join(root, "7", "stat"), []byte("7 (x S\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := Run([]string{WitnessCommand}, Options{ProcRoot: root, Stdout: &out, Stderr: &errb}); code == 0 || out.Len() != 0 {
		t.Errorf("a broken stat: exit %d, %q", code, out.String())
	}
	if code := Run([]string{WitnessCommand, "extra"}, Options{ProcRoot: root, Stdout: &out, Stderr: &errb}); code != 125 {
		t.Errorf("an argument: exit %d", code)
	}
}

func TestTheWitnessReadsTheRealProcOfThisProcess(t *testing.T) {
	var out bytes.Buffer
	if code := Run([]string{WitnessCommand}, Options{Stdout: &out, Stderr: &bytes.Buffer{}}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	me := strconv.Itoa(os.Getpid()) + " " + strconv.Itoa(os.Getppid()) + " " + strconv.Itoa(os.Getuid()) + " "
	if !strings.Contains("\n"+out.String(), "\n"+me) {
		t.Errorf("this process is not listed as %q", me)
	}
}
