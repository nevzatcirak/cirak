package dashboard

import (
	"reflect"
	"testing"
)

// ADR-033 section 2 / S1: the registry reader is a SEPARATE read-only interface. Its method set is pinned here, and the Source method-set test
// (TestSourceInterfaceIsReadOnly, the ADR-023 T11 proof) is untouched: a projects reader never widens the dashboard Source.
func TestProjectsSourceIsAReaderWithTheOneMethod(t *testing.T) {
	typ := reflect.TypeOf((*ProjectsSource)(nil)).Elem()
	if typ.NumMethod() != 1 || typ.Method(0).Name != "Projects" {
		var names []string
		for i := 0; i < typ.NumMethod(); i++ {
			names = append(names, typ.Method(i).Name)
		}
		t.Fatalf("ProjectsSource methods = %v, want exactly [Projects]", names)
	}
}

// ProjectsSource is not part of Source: Source has no Projects method.
func TestSourceDoesNotGainTheProjectsReader(t *testing.T) {
	typ := reflect.TypeOf((*Source)(nil)).Elem()
	if _, ok := typ.MethodByName("Projects"); ok {
		t.Fatal("Source gained a Projects method: the T11 method-set proof must stay unchanged")
	}
}

// the row type carries registry fields only: no path, URL or credential reference
func TestProjectRowCarriesNoPathURLOrCredential(t *testing.T) {
	typ := reflect.TypeOf(ProjectRow{})
	allowed := map[string]bool{"Name": true, "Remote": true, "Harnesses": true, "TrustInstructions": true, "State": true, "CreatedAt": true}
	for i := 0; i < typ.NumField(); i++ {
		if !allowed[typ.Field(i).Name] {
			t.Errorf("ProjectRow field %q is not on the allowlist", typ.Field(i).Name)
		}
	}
}
