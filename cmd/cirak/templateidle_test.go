package main

import (
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// Task #2193: the Bridge hands the manager the idle time a template names, by the template's name.
func TestTheBridgeGivesTheManagerATemplatesOwnIdleStopMinutes(t *testing.T) {
	const body = `"version":3,"harnesses":["claudecode"],"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20},"provider":"docker","toolchain":{"source":"preset","preset":"go"}`
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"quick":{` + body + `,"lifecycle":{"idle_stop_minutes":30}},"plain":{` + body + `}}}`))
	if err != nil {
		t.Fatal(err)
	}
	f := templateIdleMinutes(ts)
	if f("quick") != 30 || f("plain") != 0 || f("nope") != 0 || f("") != 0 {
		t.Fatalf("quick %d plain %d nope %d empty %d", f("quick"), f("plain"), f("nope"), f(""))
	}
	if templateIdleMinutes(nil) != nil {
		t.Fatal("no templates must give no function")
	}
}

// The two places that hand it on: the runtime gives the lifecycle the templates' function, the lifecycle gives it to the manager.
func TestTheTemplatesIdleTimeReachesTheManagerThroughTheRuntime(t *testing.T) {
	if !strings.Contains(readSource(t, "workspaceruntime.go"), "templateIdle: templateIdleMinutes(ts)") {
		t.Error("workspaceruntime.go does not give the lifecycle the templates' idle times")
	}
	if !strings.Contains(readSource(t, "workspacelife.go"), "TemplateIdleMinutes: d.templateIdle") {
		t.Error("workspacelife.go does not give the manager the templates' idle times")
	}
}
