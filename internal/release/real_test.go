package release

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The real v0.1.0-rc.6 release (#1056 P1-1/P1-2, #1057 P1): checksums.txt and the bundle the release workflow signed with
// cosign v3 (bundle v0.3: one `certificate`, a DER signature, a Rekor tlog entry with its signed entry timestamp; the
// Fulcio leaf is valid for ten minutes). Production options only: the embedded Fulcio and Rekor material, no Now.

func realRC6(t *testing.T) (bundle, checksums []byte) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "rc6", BundleName))
	if err != nil {
		t.Fatal(err)
	}
	c, err := os.ReadFile(filepath.Join("testdata", "rc6", ChecksumsName))
	if err != nil {
		t.Fatal(err)
	}
	return b, c
}

func TestVerifyAcceptsTheRealRC6Release(t *testing.T) {
	b, c := realRC6(t)
	v, err := Verify(b, c, VerifyOptions{})
	if err != nil {
		t.Fatalf("the real rc.6 release does not verify: %v", err)
	}
	if v.Identity != "https://github.com/nevzatcirak/cirak/.github/workflows/release.yml@refs/tags/v0.1.0-rc.6" || v.Issuer != Issuer {
		t.Fatalf("verified %+v", v)
	}
	if v.Tag() != "v0.1.0-rc.6" {
		t.Fatalf("tag %q", v.Tag())
	}
}

// A checksums.txt other than the one the release signed is refused (the tlog body and the signature bind its digest).
func TestVerifyRefusesTheRealBundleOverAnotherMessage(t *testing.T) {
	b, c := realRC6(t)
	if _, err := Verify(b, append(bytes.Clone(c), '\n'), VerifyOptions{}); err == nil {
		t.Fatal("the real bundle verified a changed checksums.txt")
	}
}

// The tlog entry's time is what makes a ten-minute certificate verifiable later: moving it a day (outside the leaf's
// window, or simply unsigned by Rekor) is refused, never accepted by falling back to another clock.
func TestVerifyRefusesTheRealBundleWithAMovedTlogTime(t *testing.T) {
	b, c := realRC6(t)
	for _, shift := range []string{"86400", "-86400", "1"} {
		mut := mutateTlog(t, b, func(e map[string]any) { e["integratedTime"] = addDecimal(t, e["integratedTime"].(string), shift) })
		if _, err := Verify(mut, c, VerifyOptions{}); err == nil {
			t.Fatalf("a tlog time moved by %s s verified", shift)
		}
	}
}

// A bundle without a tlog entry, or whose entry has no signed entry timestamp, is refused: nothing else proves when the
// short-lived certificate signed.
func TestVerifyRefusesTheRealBundleWithoutItsTlogProof(t *testing.T) {
	b, c := realRC6(t)
	for name, f := range map[string]func(map[string]any){
		"no promise": func(e map[string]any) { delete(e, "inclusionPromise") },
		"foreign log": func(e map[string]any) {
			e["logId"] = map[string]any{"keyId": "zxGZFVvd0FEmjR8WrFwMdcAJ9vtaY/QXf44Y1wUeP6A="}
		},
		"other index":  func(e map[string]any) { e["logIndex"] = "1" },
		"another body": func(e map[string]any) { e["canonicalizedBody"] = "e30=" },
	} {
		if _, err := Verify(mutateTlog(t, b, f), c, VerifyOptions{}); err == nil {
			t.Errorf("%s: verified", name)
		}
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	delete(m["verificationMaterial"].(map[string]any), "tlogEntries")
	noTlog, _ := json.Marshal(m)
	if _, err := Verify(noTlog, c, VerifyOptions{}); err == nil || !strings.Contains(err.Error(), "tlog") {
		t.Fatalf("no tlog entry: %v", err)
	}
}

// The real certificate names rc.6: a pin for another workflow refuses it.
func TestVerifyRefusesTheRealBundleUnderAnotherIdentity(t *testing.T) {
	b, c := realRC6(t)
	re := regexp.MustCompile(`^https://github\.com/nevzatcirak/cirak/\.github/workflows/other\.yml@refs/tags/v`)
	if _, err := Verify(b, c, VerifyOptions{Identity: re}); err == nil {
		t.Fatal("verified under another identity")
	}
}

func mutateTlog(t *testing.T, b []byte, f func(map[string]any)) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	e := m["verificationMaterial"].(map[string]any)["tlogEntries"].([]any)[0].(map[string]any)
	f(e)
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func addDecimal(t *testing.T, a, b string) string {
	t.Helper()
	var x, y int64
	if _, err := fmtSscan(a, &x); err != nil {
		t.Fatal(err)
	}
	if _, err := fmtSscan(b, &y); err != nil {
		t.Fatal(err)
	}
	return itoa(x + y)
}

func fmtSscan(s string, v *int64) (int, error) { return fmt.Sscan(s, v) }
func itoa(v int64) string                      { return strconv.FormatInt(v, 10) }
