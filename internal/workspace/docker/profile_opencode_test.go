package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/ocrender"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 A2 HP4 at create and restart: the profile's OpenCode body is rendered, with its references resolved through the one reader, into a 0600 file of the workspace's own
// private directory and bound read-only. The key is in that file and nowhere else the Bridge sends.

const ocKey = "CANARY-sk-oc-0123456789-NEVER-SEEN"

// the canonical forms the store keeps (ocrender.Canonical): a body with one key reference, and one with none
const ocBodyWithKey = "{\n  \"model\": \"acme/big-1\",\n  \"provider\": {\n    \"acme\": {\n      \"options\": {\n        \"apiKey\": {\n          \"secret\": \"acme_key\"\n        }\n      },\n      \"models\": {\n        \"big-1\": {}\n      }\n    }\n  }\n}\n"
const ocBodyNoKey = "{\n  \"agent\": {\n    \"review\": {\n      \"description\": \"Reviews\"\n    }\n  }\n}\n"

const ocTarget = "/home/ws/.config/opencode/opencode.json"

func ocProfile() workspace.ProfileData {
	return workspace.ProfileData{Name: "oc", Version: 6, OpenCode: ocBodyWithKey, Secrets: []workspace.ProfileSecret{{Name: "acme_key", Expires: time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)}}}
}

func ocDir() string { return state + "/" + string(wsA) + "/profile" }

func TestTheOpenCodeBodyIsRenderedIntoAPrivateFileAndBoundReadOnly(t *testing.T) {
	pr := newProfRig(t, nil)
	if _, err := pr.create(t, "ocdev"); err != nil {
		t.Fatal(err)
	}
	w, ok := pr.sink.files[ocDir()+"/opencode.json"]
	if !ok || w.perm != 0o600 {
		t.Fatalf("the rendered file: %v %v", ok, w.perm)
	}
	b, err := ocrender.Decode([]byte(ocBodyWithKey))
	if err != nil {
		t.Fatal(err)
	}
	want, err := ocrender.Render(b, func(string) (string, error) { return ocKey, nil })
	if err != nil || !bytes.Equal(w.data, want) {
		t.Errorf("the file is not the render of the body:\n%s", w.data)
	}
	m := mountAt(mountsOf(t, pr.rig), ocTarget)
	if m == nil || m["Type"] != "bind" || m["ReadOnly"] != true || m["Source"] != ocDir()+"/opencode.json" || !SecretInside(state, wsA, m["Source"].(string)) {
		t.Errorf("the mount: %v", m)
	}
	// the key reaches the daemon in no body, path, Env, Cmd or label, and the record holds the file's name and no value
	for _, q := range pr.d.Requests() {
		if bytes.Contains(q.Body, []byte(ocKey)) || strings.Contains(q.Path+q.Query, ocKey) {
			t.Fatalf("a request to the daemon carries the key: %s %s", q.Method, q.Path)
		}
	}
	c := pr.d.Containers["cirak-ws-"+string(wsA)]
	if raw, _ := json.Marshal(c); bytes.Contains(raw, []byte(ocKey)) {
		t.Error("the container as the daemon holds it carries the key")
	}
	rec := pr.st.recs[wsA]
	if raw, _ := json.Marshal(rec); bytes.Contains(raw, []byte(ocKey)) || rec.Profile != "oc" || rec.ProfileVersion != 6 || !contains(rec.ProfileFiles, "opencode") {
		t.Errorf("record %+v", rec)
	}
	if pr.d.Count("POST", "/exec") != 0 {
		t.Error("an exec was created")
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestABodyWithoutAKeyNeedsNoSecretAndNoGate(t *testing.T) {
	pr := newProfRig(t, func(c *ProfilesConfig) { c.SecretsGate = false })
	if _, err := pr.create(t, "ocnokey"); err != nil {
		t.Fatal(err)
	}
	w, ok := pr.sink.files[ocDir()+"/opencode.json"]
	if !ok || w.perm != 0o600 || strings.Contains(string(w.data), "apiKey") {
		t.Errorf("%v %q", ok, w.data)
	}
	if mountAt(mountsOf(t, pr.rig), ocTarget) == nil {
		t.Error("no mount")
	}
	if len(pr.src.opens) != 0 {
		t.Errorf("a secret was opened: %v", pr.src.opens)
	}
}

func TestABodyWithAKeyIsRefusedWhileTheGateIsClosedAndNothingIsWritten(t *testing.T) {
	pr := newProfRig(t, func(c *ProfilesConfig) { c.SecretsGate = false })
	_, err := pr.create(t, "ocdev")
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonProfileSecrets)
	if len(pr.d.Requests()) != 0 || len(pr.sink.files) != 0 || len(pr.src.opens) != 0 {
		t.Errorf("a half-start: %d requests, %d files, %v", len(pr.d.Requests()), len(pr.sink.files), pr.src.opens)
	}
}

func TestABodyOutsideTheSchemaIsRefusedAtRenderBeforeTheDaemon(t *testing.T) {
	pr := newProfRig(t, nil)
	_, err := pr.create(t, "ocbad")
	wantErr(t, err, workspace.CodeInvalid, workspace.ReasonProfileInvalid)
	if len(pr.d.Requests()) != 0 || len(pr.sink.files) != 0 {
		t.Error("a half-start")
	}
	// a body that is valid but not in the canonical form the store keeps is refused too: a render never trusts a hand-made string
	p := ocProfile()
	p.OpenCode = strings.ReplaceAll(ocBodyWithKey, "\n", "")
	pr.src.profiles["oc"] = p
	_, err = pr.create(t, "ocdev")
	wantErr(t, err, workspace.CodeInvalid, workspace.ReasonProfileInvalid)
}

func TestAReferenceToASecretTheProfileNoLongerHoldsIsARefusalBeforeTheDaemon(t *testing.T) {
	pr := newProfRig(t, nil)
	_, err := pr.create(t, "ocmissing")
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonSecretMissing)
	if len(pr.d.Requests()) != 0 || len(pr.sink.files) != 0 {
		t.Error("a half-start")
	}
}

func TestAnExpiredKeyAndAnUntrustedTemplateRefuseTheBody(t *testing.T) {
	pr := newProfRig(t, nil)
	p := ocProfile()
	p.Secrets = []workspace.ProfileSecret{{Name: "acme_key", Expires: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}}
	pr.src.profiles["oc"] = p
	_, err := pr.create(t, "ocdev")
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonSecretExpired)
	pr2 := newProfRig(t, nil)
	q := ocProfile()
	q.Name = "team-a" // the untrusted template of this rig names team-a: a profile whose only secret is the body's key
	pr2.src.profiles["team-a"] = q
	pr2.src.values["team-a/acme_key"] = ocKey
	_, err = pr2.create(t, "untrusted")
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonProfileUntrusted)
	if len(pr2.sink.files) != 0 {
		t.Error("a file was written for the untrusted template")
	}
}

func TestAFailedKeyReadLeavesNoFileOfTheBody(t *testing.T) {
	pr := newProfRig(t, nil)
	delete(pr.src.values, "oc/acme_key")
	if _, err := pr.create(t, "ocdev"); err == nil {
		t.Fatal("expected a refusal")
	}
	if _, ok := pr.sink.files[ocDir()+"/opencode.json"]; ok {
		t.Error("a file of the body exists")
	}
	if pr.d.Containers["cirak-ws-"+string(wsA)] != nil {
		t.Error("a container was created after a failed render")
	}
}

func TestARestartRendersTheCurrentKeyIntoTheBodyAndClearsTheMarker(t *testing.T) {
	ctx := context.Background()
	pr := newProfRig(t, nil)
	if _, err := pr.create(t, "ocdev"); err != nil {
		t.Fatal(err)
	}
	p := ocProfile()
	p.Version = 7
	pr.src.profiles["oc"] = p
	pr.src.values["oc/acme_key"] = "REPLACED-" + ocKey
	if err := pr.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if w := pr.sink.files[ocDir()+"/opencode.json"]; !bytes.Contains(w.data, []byte("REPLACED-"+ocKey)) || w.perm != 0o600 {
		t.Errorf("not re-rendered: %q", w.data)
	}
	if rec := pr.st.recs[wsA]; rec.ProfileVersion != 7 {
		t.Errorf("%+v", rec)
	}
}

func TestARestartIsRefusedWhenTheKeyOfTheBodyIsGoneOrExpired(t *testing.T) {
	ctx := context.Background()
	pr := newProfRig(t, nil)
	if _, err := pr.create(t, "ocdev"); err != nil {
		t.Fatal(err)
	}
	p := ocProfile()
	p.Version, p.Secrets = 7, nil
	pr.src.profiles["oc"] = p
	err := pr.p.Start(ctx, wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonSecretMissing)
	p.Secrets = []workspace.ProfileSecret{{Name: "acme_key", Expires: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}}
	pr.src.profiles["oc"] = p
	err = pr.p.Start(ctx, wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonSecretExpired)
}

func TestARestartAfterTheBodyWasRemovedWritesAnEmptyConfigurationAndKeepsTheMarker(t *testing.T) {
	ctx := context.Background()
	pr := newProfRig(t, nil)
	if _, err := pr.create(t, "ocdev"); err != nil {
		t.Fatal(err)
	}
	p := ocProfile()
	p.Version, p.OpenCode = 7, ""
	pr.src.profiles["oc"] = p
	if err := pr.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if w := pr.sink.files[ocDir()+"/opencode.json"]; strings.TrimSpace(string(w.data)) != "{}" || bytes.Contains(w.data, []byte(ocKey)) {
		t.Errorf("%q", w.data)
	}
	if rec := pr.st.recs[wsA]; rec.ProfileVersion != 6 {
		t.Errorf("a changed file set cleared the marker: %+v", rec)
	}
}

func TestABodyAddedAfterCreateIsNotRenderedByARestartAndKeepsTheMarker(t *testing.T) {
	ctx := context.Background()
	pr := newProfRig(t, nil)
	if _, err := pr.create(t, "emptyp"); err != nil {
		t.Fatal(err)
	}
	pr.src.profiles["empty-p"] = workspace.ProfileData{Name: "empty-p", Version: 2, OpenCode: ocBodyNoKey}
	if err := pr.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if _, ok := pr.sink.files[ocDir()+"/opencode.json"]; ok {
		t.Error("a file the container has no mount for was written")
	}
	if rec := pr.st.recs[wsA]; rec.ProfileVersion != 1 {
		t.Errorf("%+v", rec)
	}
}

func TestAnEmptyProfileIsNotEmptyWhenItHasABody(t *testing.T) {
	if (workspace.ProfileData{Name: "x", Version: 1, OpenCode: ocBodyNoKey}).Empty() {
		t.Error("a profile with a body is empty")
	}
}

// a body that gained a key after the create: the restart holds that key to the same refusals as a secret the workspace was created with
func TestARestartHoldsAKeyTheBodyGainedToTheRefusalsOfASecret(t *testing.T) {
	ctx := context.Background()
	pr := newProfRig(t, nil)
	if _, err := pr.create(t, "ocnokey"); err != nil {
		t.Fatal(err)
	}
	pr.src.profiles["oc-nokey"] = workspace.ProfileData{Name: "oc-nokey", Version: 4, OpenCode: ocBodyWithKey,
		Secrets: []workspace.ProfileSecret{{Name: "acme_key", Expires: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}}}
	pr.src.values["oc-nokey/acme_key"] = ocKey
	err := pr.p.Start(ctx, wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonSecretExpired)
	if w, ok := pr.sink.files[ocDir()+"/opencode.json"]; ok && bytes.Contains(w.data, []byte(ocKey)) {
		t.Error("the key was rendered although the restart is refused")
	}
	// the gate of the provider applies as well
	pr2 := newProfRig(t, func(c *ProfilesConfig) { c.SecretsGate = false })
	if _, err := pr2.create(t, "ocnokey"); err != nil {
		t.Fatal(err)
	}
	pr2.src.profiles["oc-nokey"] = workspace.ProfileData{Name: "oc-nokey", Version: 4, OpenCode: ocBodyWithKey, Secrets: []workspace.ProfileSecret{{Name: "acme_key"}}}
	pr2.src.values["oc-nokey/acme_key"] = ocKey
	wantErr(t, pr2.p.Start(ctx, wsA), workspace.CodeForbidden, workspace.ReasonProfileSecrets)
}

// a key the store lists but cannot give is a closed refusal (secret_missing), never an invalid profile and never a half-written configuration
func TestAKeyThatCannotBeReadIsASecretMissingRefusalAtRestart(t *testing.T) {
	pr := newProfRig(t, nil)
	if _, err := pr.create(t, "ocnokey"); err != nil {
		t.Fatal(err)
	}
	pr.src.profiles["oc-nokey"] = workspace.ProfileData{Name: "oc-nokey", Version: 4, OpenCode: ocBodyWithKey, Secrets: []workspace.ProfileSecret{{Name: "acme_key"}}}
	err := pr.p.Start(context.Background(), wsA) // the store has no value for it
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonSecretMissing)
}

// Review #1520 P2-4 (task #1525): the body of a profile that refers to a reserved name (the login of HP3) is refused at plan and at restart, closed, and nothing is rendered.
func TestABodyThatNamesAReservedSecretIsRefusedAtPlanAndAtRestart(t *testing.T) {
	for _, n := range ocrender.ReservedSecretNames {
		// the body is the canonical form of one that names the reserved secret; it is made by hand because Decode (rightly) refuses it
		body := strings.Replace(ocBodyWithKey, "acme_key", n, 1)
		bad := workspace.ProfileData{Name: "oc-nokey", Version: 4, OpenCode: body, Secrets: []workspace.ProfileSecret{{Name: n}}}

		pr := newProfRig(t, nil)
		pr.src.profiles["oc-nokey"] = bad
		pr.src.values["oc-nokey/"+n] = ocKey
		_, err := pr.create(t, "ocnokey")
		wantErr(t, err, workspace.CodeInvalid, workspace.ReasonProfileInvalid)
		if w, ok := pr.sink.files[ocDir()+"/opencode.json"]; ok && bytes.Contains(w.data, []byte(ocKey)) {
			t.Errorf("%s: the key was rendered at create", n)
		}

		// restart: a profile that was fine at create and now names it
		pr2 := newProfRig(t, nil)
		if _, err := pr2.create(t, "ocnokey"); err != nil {
			t.Fatal(err)
		}
		pr2.src.profiles["oc-nokey"] = bad
		pr2.src.values["oc-nokey/"+n] = ocKey
		wantErr(t, pr2.p.Start(context.Background(), wsA), workspace.CodeInvalid, workspace.ReasonProfileInvalid)
		if w, ok := pr2.sink.files[ocDir()+"/opencode.json"]; ok && bytes.Contains(w.data, []byte(ocKey)) {
			t.Errorf("%s: the key was rendered at restart", n)
		}
	}
}

// Review #1532 P3-3 and #1533 (task #1547): the two secret names of HP3's Claude authentication are in the list an OpenCode body may never refer to; if either
// constant or the list changes without the other, an OpenCode body could inline a Claude login into a file every process of the container reads.
func TestTheClaudeLoginNamesOfHP3AreReservedAgainstOpenCodeBodies(t *testing.T) {
	for _, n := range []string{claudeTokenName, claudeCredsName} {
		if !ocrender.IsReservedSecret(n) {
			t.Errorf("%q is a Claude login secret of HP3 but a body may refer to it as a key", n)
		}
		found := false
		for _, r := range ocrender.ReservedSecretNames {
			found = found || r == n
		}
		if !found {
			t.Errorf("%q is not in ocrender.ReservedSecretNames", n)
		}
		// and Decode refuses it, whichever way the body names it
		body := `{"provider":{"acme":{"options":{"apiKey":{"secret":"` + n + `"}}}}}`
		if _, err := ocrender.Decode([]byte(body)); !errors.Is(err, ocrender.ErrReserved) {
			t.Errorf("%q: decode %v", n, err)
		}
	}
	if claudeTokenName == claudeCredsName {
		t.Error("the two names must differ")
	}
}
