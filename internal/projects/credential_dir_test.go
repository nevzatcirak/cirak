package projects

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FIX-2203 (P3-6 of #2204): the directory of a token file that the console's form writes must exist and not be open to others.
func TestTheDirectoryOfATokenFileMustExistAndNotBeOpenToOthers(t *testing.T) {
	d := t.TempDir()
	if err := CheckCredentialDir(filepath.Join(d, "tok"), "publish.credential_file"); err != nil {
		t.Errorf("a good directory: %v", err)
	}
	if err := CheckCredentialDir(filepath.Join(d, "missing", "tok"), "publish.credential_file"); err == nil || !strings.Contains(err.Error(), "publish.credential_file") {
		t.Errorf("a missing directory: %v", err)
	}
	open := filepath.Join(d, "open")
	if err := os.Mkdir(open, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := CheckCredentialDir(filepath.Join(open, "tok"), "publish.credential_file"); err == nil {
		t.Error("a directory others can write")
	}
}
