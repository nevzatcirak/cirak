package publish

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// FIX-2143 (task #2154): what review #2138 reproduced with real git 2.43, as tests of the code. Each of these failed before the fix.

func (r *rig) madeBy(fn func(t *testing.T, r *rig, p string)) {
	r.b.fn = func(t *testing.T, dir string) (string, docker.BundleOutcome) {
		p := filepath.Join(dir, "branch.bundle")
		fn(t, r, p)
		return p, docker.BundleMade
	}
}

func (r *rig) cloneHas(oid string) bool {
	return exec.Command("git", "--git-dir="+filepath.Join(r.clone, ".git"), "cat-file", "-e", oid+"^{commit}").Run() == nil
}

func gitOut(t *testing.T, dir string, stdin []byte, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = []string{"HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "PATH=/usr/bin:/bin", "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@a", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@a"}
	if stdin != nil {
		c.Stdin = bytes.NewReader(stdin)
	}
	b, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

// P2-2 (#2138): a bundle that is refused leaves nothing in the clone that seeds other agents.
func TestARefusedBundleLeavesNoObjectInTheClone(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, ".github/workflows/ci.yml", "on: push\n")
	tip := git(t, r.agent, "rev-parse", "HEAD")
	if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordWorkflowChange {
		t.Fatalf("%q", word(err))
	}
	if r.cloneHas(tip) {
		t.Error("the refused tip's objects are in the shared clone")
	}
	if out := git(t, r.clone, "for-each-ref", "refs/cirak/"); out != "" {
		t.Errorf("refs left in the clone: %s", out)
	}
	if left, _ := filepath.Glob(filepath.Join(r.reg, "publish-*")); len(left) != 0 {
		t.Errorf("a throwaway repository was left: %v", left)
	}
}

// ... and a good one reaches the clone only as the branch fetched back from GitHub.
func TestAPublishedTipReachesTheCloneOnlyAsTheBranchFetchedBackFromGitHub(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	tip := git(t, r.agent, "rev-parse", "HEAD")
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	if !r.cloneHas(tip) || git(t, r.clone, "rev-parse", "refs/cirak/published/main/a1") != tip {
		t.Error("the published branch is not in the clone")
	}
	var fetched bool
	for _, s := range r.g.specs {
		j := strings.Join(s.Argv, " ")
		if strings.Contains(j, "--git-dir="+filepath.Join(r.clone, ".git")) && strings.Contains(j, " fetch ") && strings.Contains(j, "https://github.com/org/repo.git") && strings.Contains(j, "refs/heads/feat/cirak-main:refs/cirak/published/main/a1") {
			fetched = true
		}
		if strings.Contains(j, "--git-dir="+filepath.Join(r.clone, ".git")) && (strings.Contains(j, " fetch ") && !strings.Contains(j, "https://github.com/org/repo.git")) {
			t.Errorf("the clone fetched from something that is not the remote: %v", s.Argv)
		}
	}
	if !fetched {
		t.Error("the clone did not fetch the pushed branch back")
	}
}

// P1-1 (#2138): git's fsck on transfer does nothing for a bundle; the objects are checked strictly here. Tree entries named .git, .. and a .gitmodules symlink are refused.
func TestATreeThatHoldsADotGitADotDotOrABadGitmodulesIsRefused(t *testing.T) {
	for name, entry := range map[string]struct{ mode, name string }{"dotgit": {"100644", ".git"}, "dotdot": {"100644", ".."}, "dotgit upper": {"100644", ".GIT"}, "gitmodules symlink": {"120000", ".gitmodules"}, "dotgit dir": {"040000", ".git"}} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			commit(t, r.agent, "f1.txt", "1\n")
			r.madeBy(func(t *testing.T, r *rig, p string) {
				blob := gitOut(t, r.agent, []byte("x\n"), "hash-object", "-w", "--stdin")
				oid, _ := hex.DecodeString(blob)
				if entry.mode == "040000" { // a directory entry needs a tree object
					sub := append([]byte("100644 a\x00"), oid...)
					tid := gitOut(t, r.agent, sub, "hash-object", "-w", "-t", "tree", "--literally", "--stdin")
					oid, _ = hex.DecodeString(tid)
				}
				if entry.mode == "120000" {
					blob = gitOut(t, r.agent, []byte("../../etc/passwd"), "hash-object", "-w", "--stdin")
					oid, _ = hex.DecodeString(blob)
				}
				tree := append([]byte(entry.mode+" "+entry.name+"\x00"), oid...)
				tid := gitOut(t, r.agent, tree, "hash-object", "-w", "-t", "tree", "--literally", "--stdin")
				head := git(t, r.agent, "rev-parse", "HEAD")
				c := gitOut(t, r.agent, nil, "commit-tree", tid, "-p", head, "-m", "hostile tree")
				git(t, r.agent, "update-ref", "refs/heads/cirak/a1", c)
				git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a1", "--not", "--remotes=origin")
			})
			_, err := r.pub.Publish(context.Background(), r.req())
			if word(err) != WordBadBundle {
				t.Fatalf("refused with %q, want %q", word(err), WordBadBundle)
			}
			if got := r.remoteRef("refs/heads/feat/cirak-main"); got != "" {
				t.Errorf("pushed: %q", got)
			}
		})
	}
}

// bombBundle makes a bundle whose one blob is `base` repeated 2^depth times, by a thin chain of ofs-deltas each copying the previous object twice (review #2138 P1-2: 4.8 kB of bundle, a 256 MiB blob).
func bombBundle(t *testing.T, r *rig, p string, depth int) { bombObject(t, r, p, depth, false) }

// bombObject is bombBundle; with asCommit the object that doubles is the COMMIT itself (a commit text repeated: header, a blank line, a long message), so only a bound on every object type stops it
// (review #2161 P3-1).
func bombObject(t *testing.T, r *rig, p string, depth int, asCommit bool) {
	t.Helper()
	head := git(t, r.agent, "rev-parse", "refs/remotes/origin/main") // a commit the Bridge's clone has
	base := bytes.Repeat([]byte("A"), 1024)
	kind := byte(3)
	if asCommit {
		kind = 1
		hd := fmt.Sprintf("tree %s\nparent %s\nauthor a <a@a> 1 +0000\ncommitter a <a@a> 1 +0000\n\n", git(t, r.agent, "rev-parse", "refs/remotes/origin/main^{tree}"), head)
		base = append([]byte(hd), bytes.Repeat([]byte("A"), 1024-len(hd)%1024)...)
	}
	type obj struct {
		kind byte
		data []byte
		off  int
		delt int // 0: plain, else offset of the base object (ofs-delta)
	}
	var pack bytes.Buffer
	pack.WriteString("PACK")
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], 2)
	pack.Write(n[:])
	count := depth + 1 + 2 // chain, tree, commit
	if asCommit {
		count = depth + 1
	}
	binary.BigEndian.PutUint32(n[:], uint32(count))
	pack.Write(n[:])
	zl := func(b []byte) []byte {
		var z bytes.Buffer
		w := zlib.NewWriter(&z)
		_, _ = w.Write(b)
		_ = w.Close()
		return z.Bytes()
	}
	hdr := func(kind byte, size int64) []byte {
		b := []byte{kind<<4 | byte(size&0xf)}
		size >>= 4
		for size > 0 {
			b[len(b)-1] |= 0x80
			b = append(b, byte(size&0x7f))
			size >>= 7
		}
		return b
	}
	varint := func(v int64) []byte {
		var b []byte
		for {
			c := byte(v & 0x7f)
			v >>= 7
			if v > 0 {
				b = append(b, c|0x80)
			} else {
				return append(b, c)
			}
		}
	}
	ofs := func(d int) []byte { // the offset encoding of an ofs-delta
		b := []byte{byte(d & 0x7f)}
		for d >>= 7; d > 0; d >>= 7 {
			d--
			b = append([]byte{byte(0x80 | d&0x7f)}, b...)
		}
		return b
	}
	prevOff := pack.Len()
	pack.Write(hdr(kind, int64(len(base))))
	pack.Write(zl(base))
	size := int64(len(base))
	for i := 0; i < depth; i++ {
		var d bytes.Buffer
		d.Write(varint(size))
		d.Write(varint(size * 2))
		for k := 0; k < 2; k++ { // copy the whole base, in chunks a copy op can express (a size is at most 3 bytes)
			for off := int64(0); off < size; off += 1 << 20 {
				n := min(int64(1<<20), size-off)
				op := byte(0x80)
				var args []byte
				for j := 0; j < 4; j++ {
					if b := byte(off >> (8 * j)); b != 0 {
						op |= 1 << j
						args = append(args, b)
					}
				}
				for j := 0; j < 3; j++ {
					if b := byte(n >> (8 * j)); b != 0 {
						op |= 0x10 << j
						args = append(args, b)
					}
				}
				d.WriteByte(op)
				d.Write(args)
			}
		}
		here := pack.Len()
		pack.Write(hdr(6, int64(d.Len())))
		pack.Write(ofs(here - prevOff))
		pack.Write(zl(d.Bytes()))
		prevOff = here
		size *= 2
	}
	if asCommit {
		h := sha1.New()
		_, _ = fmt.Fprintf(h, "commit %d\x00", size)
		for i := int64(0); i < size/int64(len(base)); i++ {
			h.Write(base)
		}
		sum := sha1.Sum(pack.Bytes())
		pack.Write(sum[:])
		var out bytes.Buffer
		fmt.Fprintf(&out, "# v2 git bundle\n-%s x\n%x refs/heads/cirak/a1\n\n", head, h.Sum(nil))
		out.Write(pack.Bytes())
		if err := os.WriteFile(p, out.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	// the blob's id is the hash of "blob <size>\0" + base repeated
	h := sha1.New()
	_, _ = fmt.Fprintf(h, "blob %d\x00", size)
	for i := int64(0); i < size/int64(len(base)); i++ {
		h.Write(base)
	}
	blob := h.Sum(nil)
	tree := append([]byte("100644 bomb\x00"), blob...)
	th := sha1.Sum(append([]byte(fmt.Sprintf("tree %d\x00", len(tree))), tree...))
	pack.Write(hdr(2, int64(len(tree))))
	pack.Write(zl(tree))
	commit := []byte(fmt.Sprintf("tree %x\nparent %s\nauthor a <a@a> 1 +0000\ncommitter a <a@a> 1 +0000\n\nbomb\n", th, head))
	ch := sha1.Sum(append([]byte(fmt.Sprintf("commit %d\x00", len(commit))), commit...))
	pack.Write(hdr(1, int64(len(commit))))
	pack.Write(zl(commit))
	sum := sha1.Sum(pack.Bytes())
	pack.Write(sum[:])
	var out bytes.Buffer
	fmt.Fprintf(&out, "# v2 git bundle\n-%s x\n%x refs/heads/cirak/a1\n\n", head, ch)
	out.Write(pack.Bytes())
	if err := os.WriteFile(p, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// P1-2 (#2138): a few kilobytes of bundle inflate to a huge object; the Bridge's git children run under a memory limit and an object-size bound, so the bundle is refused quickly and the shared clone is untouched.
func TestATinyBundleThatInflatesToAHugeObjectIsRefusedUnderTheLimits(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	r.madeBy(func(t *testing.T, r *rig, p string) { bombBundle(t, r, p, 18) }) // 1 KiB x 2^18 = 256 MiB
	start := time.Now()
	_, err := r.pub.Publish(context.Background(), r.req())
	if w := word(err); w != WordBadBundle && w != WordTooBig {
		t.Fatalf("refused with %q", w)
	}
	if took := time.Since(start); took > 60*time.Second {
		t.Errorf("took %s", took)
	}
	if got := r.remoteRef("refs/heads/feat/cirak-main"); got != "" {
		t.Errorf("pushed: %q", got)
	}
}

// the limits themselves: ExecGit starts git under a virtual-memory, CPU-time and file-size limit.
func TestExecGitRunsEveryGitUnderALimit(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "git")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho \"as=$(ulimit -v) cpu=$(ulimit -t) fsize=$(ulimit -f) args=$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	g := &ExecGit{Path: fake}
	res, err := g.Run(context.Background(), GitSpec{Argv: []string{"git", "status", "--", "a b"}, Env: []string{"PATH=/usr/bin:/bin"}, Dir: dir})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("%v %+v", err, res)
	}
	out := string(res.Stdout)
	for _, w := range []string{"as=" + fmt.Sprint(GitMemoryKiB), "cpu=" + fmt.Sprint(GitCPUSeconds), "args=status -- a b"} {
		if !strings.Contains(out, w) {
			t.Errorf("%q is not in %q", w, out)
		}
	}
	if strings.Contains(out, "fsize=unlimited") {
		t.Errorf("no file-size limit: %s", out)
	}
}

// D155 in the publisher itself: a harness as the Bridge's own user without the operator's statement is refused before anything is done.
func TestThePublisherRefusesWhenAHarnessSharesTheBridgesUserAndTheOperatorDidNotSayHeKnows(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	c := r.cfg
	c.SameUserHarness = true
	r.pub.cfg = func() Config { return c }
	if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordCredentialExposed {
		t.Fatalf("%q", word(err))
	}
	if len(r.g.specs) != 0 {
		t.Errorf("git ran: %v", r.g.specs[0].Argv)
	}
	c.AcceptSameUser = true
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatalf("with the statement: %v", err)
	}
}

// the words of the revision have sentences
func TestEveryWordHasASentenceAndTheNewOnesAreDeclared(t *testing.T) {
	for _, w := range []string{WordProjectOff, WordCredentialExposed, WordNotFound, WordTimeout, WordPRLimit, WordCloneUnsafe} {
		if s := (&Error{Word: w}).Sentence(); s == "" || s == w {
			t.Errorf("%s has no sentence", w)
		}
	}
}

// P2-4 (#2138): the record is keyed by the workspace id; a workspace made again under the same name has a new id, and what the Bridge pushed for the former one is still its own.
func TestARecreatedWorkspaceOwnsTheBranchTheFormerOneMade(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	tip := git(t, r.agent, "rev-parse", "HEAD")
	commit(t, r.agent, "f2.txt", "2\n")
	r.madeBy(func(t *testing.T, r *rig, p string) { // the helper bundles since the base the Bridge asked for
		git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a1", "--not", tip)
	})
	rq := r.req()
	rq.WorkspaceID = "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"
	res, err := r.pub.Publish(context.Background(), rq)
	if err != nil {
		t.Fatalf("a recreated workspace is refused: %v", err)
	}
	if res.Base != tip {
		t.Errorf("base %s, want the former id's last commit %s", res.Base, tip)
	}
}

// P2-4: a crash between the push and the record leaves `pending`; the next publish reads the remote ref equal to it as already pushed and heals the record.
func TestACrashBetweenThePushAndTheRecordIsHealedByThePendingIntent(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	tip := git(t, r.agent, "rev-parse", "HEAD")
	// as if the push landed and the record was never written: the remote holds the tip, the record holds only the intent
	git(t, r.agent, "push", "-q", r.remote, tip+":refs/heads/feat/cirak-main")
	if err := saveRecord(r.reg, "proj", r.req().WorkspaceID, "main", "a1", func(e *entry) { e.Pending, e.Branch = tip, "feat/cirak-main" }, time.Now()); err != nil {
		t.Fatal(err)
	}
	before := len(r.g.specs)
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatalf("the healed publish is refused: %v", err)
	}
	for _, s := range r.g.specs[before:] {
		if strings.Contains(strings.Join(s.Argv, " "), " push ") {
			t.Errorf("pushed again: %v", s.Argv)
		}
	}
	rec, _ := loadRecord(r.reg, "proj")
	if c, p, _ := rec.lookup(r.req().WorkspaceID, "main", "a1"); c != tip || p != "" {
		t.Errorf("record commit=%q pending=%q", c, p)
	}
}

// P2-1 (#2138): git quotes non-ASCII and unusual names in a diff; every commit is read as raw bytes, so a workflow added in one commit and removed in the next is still refused.
func TestAWorkflowAddedAndRemovedInTheHistoryIsRefusedWhateverTheNameLooksLike(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, ".github/workflows/çi.yml", "on: push\n")
	git(t, r.agent, "rm", "-q", ".github/workflows/çi.yml")
	git(t, r.agent, "commit", "-q", "-m", "gone again")
	if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordWorkflowChange {
		t.Fatalf("%q", word(err))
	}
	for _, p := range []string{".github", ".GitHub/x", "CODEOWNERS", "docs/CODEOWNERS", ".github/CODEOWNERS"} {
		if !protectedPath(p) {
			t.Errorf("%q is not protected", p)
		}
	}
	for _, p := range []string{"github/x", "src/.github-notes", "docs/codeowners.md"} {
		if protectedPath(p) {
			t.Errorf("%q is protected", p)
		}
	}
}

// F3 / P3-1 (#2138): the clone is checked as the seed checks a source before a publication uses it.
func TestAClonePublishingWouldUseIsRefusedWhenItIsNotAsTheBridgeMadeIt(t *testing.T) {
	for name, mk := range map[string]func(t *testing.T, r *rig){
		"alternates": func(t *testing.T, r *rig) {
			if err := os.WriteFile(filepath.Join(r.clone, ".git", "objects", "info", "alternates"), []byte("/tmp\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"shallow": func(t *testing.T, r *rig) {
			if err := os.WriteFile(filepath.Join(r.clone, ".git", "shallow"), []byte(r.mainHead+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"grafts": func(t *testing.T, r *rig) {
			if err := os.MkdirAll(filepath.Join(r.clone, ".git", "info"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(r.clone, ".git", "info", "grafts"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"hook": func(t *testing.T, r *rig) {
			if err := os.MkdirAll(filepath.Join(r.clone, ".git", "hooks"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(r.clone, ".git", "hooks", "pre-push"), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			commit(t, r.agent, "f1.txt", "1\n")
			mk(t, r)
			if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordCloneUnsafe {
				t.Fatalf("%q", word(err))
			}
			if got := r.remoteRef("refs/heads/feat/cirak-main"); got != "" {
				t.Errorf("pushed: %q", got)
			}
		})
	}
}

// P1-2: a blob over publish.max_object_bytes is refused whatever the bundle's size.
func TestABlobOverTheObjectBoundIsRefused(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "big.bin", strings.Repeat("x", 4096))
	c := r.cfg
	c.MaxObjectBytes = 1024
	r.pub.cfg = func() Config { return c }
	if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordTooBig {
		t.Fatalf("%q", word(err))
	}
	c.MaxObjectBytes = 1 << 20
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatalf("within the bound: %v", err)
	}
}

// P2-1 (#2138): a workflow that exists only in a merge commit's own result (an "evil merge") is seen because merges are diffed against every parent.
func TestAWorkflowThatAppearsOnlyInAMergeIsRefused(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	git(t, r.agent, "checkout", "-q", "-b", "side", "HEAD~1")
	commit(t, r.agent, "side.txt", "s\n")
	git(t, r.agent, "checkout", "-q", "cirak/a1")
	git(t, r.agent, "merge", "-q", "--no-ff", "--no-commit", "side")
	if err := os.MkdirAll(filepath.Join(r.agent, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.agent, ".github", "workflows", "x.yml"), []byte("on: push\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, r.agent, "add", "-A")
	git(t, r.agent, "commit", "-q", "-m", "merge")
	if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordWorkflowChange {
		t.Fatalf("%q", word(err))
	}
}

// P2-4: after a crash the agent went on; the remote holds the earlier intent, which is the Bridge's own, and the new tip goes on top of it as a fast-forward.
func TestACrashFollowedByNewCommitsPushesOnTopOfTheIntent(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	t1 := git(t, r.agent, "rev-parse", "HEAD")
	git(t, r.agent, "push", "-q", r.remote, t1+":refs/heads/feat/cirak-main")
	if err := saveRecord(r.reg, "proj", r.req().WorkspaceID, "main", "a1", func(e *entry) { e.Pending, e.Branch = t1, "feat/cirak-main" }, time.Now()); err != nil {
		t.Fatal(err)
	}
	commit(t, r.agent, "f2.txt", "2\n")
	t2 := git(t, r.agent, "rev-parse", "HEAD")
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatalf("%v", err)
	}
	if got := r.remoteRef("refs/heads/feat/cirak-main"); got != t2 {
		t.Errorf("remote %s, want %s", got, t2)
	}
}
