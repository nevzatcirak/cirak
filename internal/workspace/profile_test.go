package workspace

import (
	"reflect"
	"strings"
	"testing"
)

// ADR-038 A2 HP2 (D92.4): `profile` is an optional key of template format 2 and nothing else.

func f2WithProfile(extra string) string {
	return f2(`{` + f2Body + `,"egress":["github.com"],"image":"registry.example/dev@sha256:` + strings.Repeat("a", 64) + `"` + extra + `}`)
}

func TestAFormat2TemplateMayNameAProfileAndWithoutOneUsesDefault(t *testing.T) {
	with, err := ParseTemplates([]byte(f2WithProfile(`,"profile":"team-a"`)))
	if err != nil {
		t.Fatal(err)
	}
	x, _ := with.Lookup("dev")
	if x.Profile != "team-a" || x.ProfileName() != "team-a" {
		t.Errorf("named: %q %q", x.Profile, x.ProfileName())
	}
	without, err := ParseTemplates([]byte(f2WithProfile("")))
	if err != nil {
		t.Fatal(err)
	}
	y, _ := without.Lookup("dev")
	if y.Profile != "" || y.ProfileName() != "default" {
		t.Errorf("absent: %q %q", y.Profile, y.ProfileName())
	}
	z, _ := ParseTemplates([]byte(f2WithProfile(`,"profile":"default"`)))
	if w, _ := z.Lookup("dev"); w.ProfileName() != "default" {
		t.Errorf("default named: %q", w.ProfileName())
	}
}

func TestTheProfileNameIsTheStoresNameShapeAndNothingElse(t *testing.T) {
	for name, v := range map[string]string{
		"empty": `""`, "upper": `"Team"`, "slash": `"a/b"`, "dot dot": `".."`, "space": `"a b"`, "underscore": `"a_b"`, "33 chars": `"` + strings.Repeat("a", 33) + `"`,
		"number": `1`, "null": `null`, "list": `["a"]`, "object": `{}`, "true": `true`, "newline": `"a\nb"`, "unicode": `"é"`,
	} {
		if _, err := ParseTemplates([]byte(f2WithProfile(`,"profile":` + v))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, ok := range []string{"a", "default", "team-1", strings.Repeat("a", 32), "0"} {
		if _, err := ParseTemplates([]byte(f2WithProfile(`,"profile":"` + ok + `"`))); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
}

// An older Bridge (and a format 1 file on this one) refuses `profile` as an unknown key: the safe direction (A2 section 5, HP2).
func TestAFormat1TemplateCannotNameAProfileAndAnUnknownKeyStaysRefused(t *testing.T) {
	v1 := `{"formatVersion":1,"templates":{"dev":{"image":"registry.example/dev@sha256:` + strings.Repeat("a", 64) + `","harnesses":["claudecode"],"cpus":2,"memory_mib":2048,"pids":512,"disk_gib":10,"profile":"default"}}}`
	if _, err := ParseTemplates([]byte(v1)); err == nil || !strings.Contains(err.Error(), "unknown key") {
		t.Errorf("format 1 with a profile: %v", err)
	}
	// the key list of format 1 is exactly what it was
	if !reflect.DeepEqual(templateKeys, []string{"image", "harnesses", "cpus", "memory_mib", "pids", "disk_gib", "egress", "secrets"}) {
		t.Errorf("the format 1 key list changed: %v", templateKeys)
	}
	if _, err := ParseTemplates([]byte(f2WithProfile(`,"profiles":"default"`))); err == nil {
		t.Error("a miscased or plural key was accepted")
	}
	if _, err := ParseTemplates([]byte(f2WithProfile(`,"Profile":"default"`))); err == nil {
		t.Error("a capitalised key was accepted")
	}
	if _, err := ParseTemplates([]byte(f2WithProfile(`,"profile":"a","profile":"b"`))); err == nil {
		t.Error("a duplicate key was accepted")
	}
}

// A template carries no secret value and no per-workspace override (D92.2): the key list holds no secret-ish key and the copy keeps the profile.
func TestATemplateHoldsNoSecretOverrideAndALookupCopyKeepsTheProfile(t *testing.T) {
	for _, k := range templateKeys2 {
		if strings.Contains(k, "secret") && k != "secrets" || strings.Contains(k, "token") || strings.Contains(k, "password") {
			t.Errorf("a template key looks like a credential: %s", k)
		}
	}
	ts, _ := ParseTemplates([]byte(f2WithProfile(`,"profile":"team-a","secrets":{"gh_dir":"worker"}`)))
	x, _ := ts.Lookup("dev")
	x.Profile = "changed"
	y, _ := ts.Lookup("dev")
	if y.Profile != "team-a" {
		t.Errorf("a lookup shares state: %q", y.Profile)
	}
	if !ValidProfileName("team-a") || ValidProfileName("Team") {
		t.Error("ValidProfileName")
	}
}

// The workspace's own spec carries no secret and no profile: the profile is the template's, and there is no per-workspace override (D92.2).  ADR-044 P2 adds Owner (a person: a name, never a secret). ADR-022 A1 WP1 adds Binding: a project name, its remote and the identity of its directory, never a value. RESOURCES-BY-JOB adds Chosen: four numbers Chat chose.
func TestASpecHasNoSecretOrProfileField(t *testing.T) {
	var names []string
	rt := reflect.TypeOf(Spec{})
	for i := 0; i < rt.NumField(); i++ {
		names = append(names, rt.Field(i).Name)
	}
	if !reflect.DeepEqual(names, []string{"ID", "Root", "Template", "Worker", "Binding", "Limits", "Chosen", "Owner"}) {
		t.Errorf("Spec fields: %v", names)
	}
}

func TestTheUntrustedTemplateIsTheOneNamedUntrusted(t *testing.T) {
	if !IsUntrusted("untrusted") || IsUntrusted("dev") || IsUntrusted("Untrusted") || IsUntrusted("untrusted2") || IsUntrusted("") {
		t.Error("IsUntrusted")
	}
}
