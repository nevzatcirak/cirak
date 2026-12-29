package publish

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ADR-044 slice P0: the record of a project's publications has an owner like every other record: stored only when it is not the fixed one, and a second owner is refused.

func TestAPublicationEntryStoresNoOwnerForTheFixedOwnerAndRefusesASecond(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	if err := saveRecord(dir, "api", "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", "main", "a1", func(e *entry) { e.Commit = strings.Repeat("a", 40) }, now); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "api", recordFile)
	b, _ := os.ReadFile(p)
	if strings.Contains(string(b), "owner") {
		t.Errorf("the file of the fixed owner names an owner: %s", b)
	}
	for _, c := range []struct {
		owner string
		ok    bool
	}{{"", true}, {"default", true}, {"elif", false}, {"Default", false}} {
		body := strings.Replace(string(b), `"name":"main"`, `"name":"main","owner":"`+c.owner+`"`, 1)
		if c.owner == "" {
			body = string(b)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := loadRecord(dir, "api")
		if (err == nil) != c.ok {
			t.Errorf("owner %q: err = %v, want ok=%v", c.owner, err, c.ok)
		}
	}
}
