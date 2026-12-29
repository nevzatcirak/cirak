package docker

import (
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// START-SPACE (task #2505, ADR-038 7.6): starting what already exists writes little, so a Start needs less free space than a Create does: 2 GiB by default (the operator may set 1 to 64),
// where a Create keeps the larger of 10 GiB and twice the workspace's disk.
func TestAStartNeedsTheStartWatermarkAndACreateKeepsTheHigherOne(t *testing.T) {
	f := newFakeFS()
	f.fstype, f.options = "ext4", []string{"rw"} // no project quota: the watermark is the bound
	for _, c := range []struct {
		freeGiB uint64
		disk    int
		min     int
		create  bool // CheckSpace says ok
		start   bool // CheckSpaceStart says ok
	}{
		{9, 1, 0, false, true},  // the live case: under 10 GiB free, a Create is refused, a Start is not
		{2, 1, 0, false, true},  // exactly the default start bound
		{1, 1, 0, false, false}, // below it
		{19, 10, 0, false, true},
		{5, 10, 4, false, true}, // a setting of 4 GiB
		{3, 10, 4, false, false},
		{1, 1, 1, false, true}, // the floor of the setting is 1
		{10, 1, 0, true, true},
	} {
		f.free = c.freeGiB << 30
		if got := CheckSpace(f, state, c.disk) == nil; got != c.create {
			t.Errorf("free %d GiB, disk %d: a Create is ok=%v, want %v", c.freeGiB, c.disk, got, c.create)
		}
		err := CheckSpaceStart(f, state, c.disk, c.min)
		if (err == nil) != c.start {
			t.Errorf("free %d GiB, min %d: a Start is ok=%v, want %v (%v)", c.freeGiB, c.min, err == nil, c.start, err)
		}
		if !c.start {
			wantErr(t, err, workspace.CodeUpstream, workspace.ReasonQuota)
			var we *workspace.Error
			need := int64(2)
			if c.min > 0 {
				need = int64(c.min)
			}
			if !asWS(err, &we) || we.Detail == nil || !we.Detail.ForStart || we.Detail.NeedGiB != need || we.Detail.FreeGiB != int64(c.freeGiB) {
				t.Errorf("free %d, min %d: the refusal's numbers %+v", c.freeGiB, c.min, we.Detail)
			}
		}
	}
	// under an xfs project quota the quota is the bound, as for a Create
	q := newFakeFS()
	q.free = 1 << 30
	if err := CheckSpaceStart(q, state, 20, 0); err != nil {
		t.Errorf("under a quota: %v", err)
	}
}

func asWS(err error, we **workspace.Error) bool {
	e, ok := err.(*workspace.Error)
	*we = e
	return ok
}

// The sentence of a refusal at a Start says it is a start's bound, with the numbers.
func TestTheStartRefusalSentenceNamesTheStartBoundWithTheNumbers(t *testing.T) {
	s := reasontext.Sentence("workspace_quota", &reasontext.Detail{Quota: reasontext.QuotaFree, FreeGiB: 1, NeedGiB: 2, ForStart: true})
	for _, want := range []string{"1 GiB free", "started only with at least 2 GiB free"} {
		if !strings.Contains(s, want) {
			t.Errorf("the sentence %q lacks %q", s, want)
		}
	}
	c := reasontext.Sentence("workspace_quota", &reasontext.Detail{Quota: reasontext.QuotaFree, FreeGiB: 9, NeedGiB: 10})
	if !strings.Contains(c, "made or started only with at least 10 GiB free") && !strings.Contains(c, "made only with at least 10 GiB free") {
		t.Errorf("the create sentence: %q", c)
	}
}
