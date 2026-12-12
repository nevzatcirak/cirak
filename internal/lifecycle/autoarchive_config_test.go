package lifecycle

import "testing"

// ADR-036 S3 (section 7, D65 Q4): auto_archive_idle_days. Off unless configured; when set, a whole number of days in
// 1..MaxAutoArchiveIdleDays, and only with a root that grants the archive mode (auto-archive is the archive path).

func TestAutoArchiveIdleDaysIsOffByDefault(t *testing.T) {
	cfg, err := realValidator().parse(rootsJSON(t, root(canonicalTemp(t), ModeArchive)))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AutoArchiveIdleDays != 0 || cfg.AutoArchiveEnabled() {
		t.Fatalf("auto-archive is on by default: %d", cfg.AutoArchiveIdleDays)
	}
}

func TestAutoArchiveIdleDaysRange(t *testing.T) {
	dir := canonicalTemp(t)
	parse := func(days any, modes ...string) (*Config, error) {
		return realValidator().parse(mustJSON(t, map[string]any{"roots": []map[string]any{root(dir, modes...)}, "auto_archive_idle_days": days}))
	}
	for _, ok := range []int{1, 14, MaxAutoArchiveIdleDays} {
		cfg, err := parse(ok, ModeArchive)
		if err != nil {
			t.Errorf("%d: %v", ok, err)
			continue
		}
		if cfg.AutoArchiveIdleDays != ok || !cfg.AutoArchiveEnabled() {
			t.Errorf("%d read as %d", ok, cfg.AutoArchiveIdleDays)
		}
	}
	for _, bad := range []any{0, -1, MaxAutoArchiveIdleDays + 1, 1.5, "14", true} {
		if _, err := parse(bad, ModeArchive); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	// without an archive-mode root there is nothing the timer may archive: a configuration error, never a silent no-op
	_, err := parse(14, ModeCreate)
	if err == nil {
		t.Fatal("auto_archive_idle_days accepted with no archive-mode root")
	}
	wantReason(t, err, ReasonLimit)
}

func TestAutoArchiveIdleDaysKeyIsStrict(t *testing.T) {
	dir := canonicalTemp(t)
	if _, err := realValidator().parse([]byte(`{"roots":[{"path":"` + dir + `","modes":["archive"]}],"Auto_Archive_Idle_Days":14}`)); err == nil {
		t.Fatal("a case-mismatched key was accepted")
	}
	if _, err := realValidator().parse([]byte(`{"roots":[{"path":"` + dir + `","modes":["archive"]}],"auto_archive_idle_days":14,"auto_archive_idle_days":15}`)); err == nil {
		t.Fatal("a duplicate key was accepted")
	}
	// there is no auto-delete key, under any spelling the timer could read (D65 Q4: never auto-delete)
	for _, k := range []string{"auto_delete_idle_days", "auto_delete_days", "auto_delete"} {
		if _, err := realValidator().parse([]byte(`{"roots":[{"path":"` + dir + `","modes":["archive"]}],"` + k + `":14}`)); err == nil {
			t.Errorf("%s accepted", k)
		}
	}
}
