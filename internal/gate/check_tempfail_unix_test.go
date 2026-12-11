//go:build !windows

package gate

import (
	"context"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/workflow"
)

func TestCheckTempFailIsAnError(t *testing.T) {
	for _, c := range []struct {
		script string
		want   string
	}{{"echo up; exit 0", Accept}, {"echo outage; exit 75", Error}, {"echo broken; exit 1", Reject}} {
		r, _ := setup([]workflow.Group{{Mode: workflow.Sequential, Gates: []string{"svc"}}}, map[string]workflow.Gate{"svc": {Skill: "svc", After: []string{"publish"}}})
		r.Skills["svc"] = checkSkill(c.script)
		r.Skills["publish"] = checkSkill("echo published")
		r.Dir = t.TempDir()
		rs, pass := r.Execute(context.Background())
		if len(rs) != 1 || rs[0].Result != c.want || pass != (c.want == Accept) {
			t.Fatalf("%s: %v %+v", c.script, pass, rs)
		}
		if c.want == Error {
			if !strings.HasPrefix(rs[0].Notes, "check exited 75 (temporary failure): recorded as an error") || !strings.Contains(rs[0].Notes, "outage") || strings.Contains(rs[0].Notes, "published") {
				t.Fatalf("temporary failure notes %q", rs[0].Notes)
			}
		} else if !strings.Contains(rs[0].Notes, "published") {
			t.Fatalf("%s: after skill did not run: %q", c.script, rs[0].Notes)
		}
	}
}

func TestRemoteCheckTempFailIsAnError(t *testing.T) {
	r, f := remoteSetup(t, workflow.Gate{Placement: "remote:box"})
	f.out = RemoteOutcome{Node: "nod_1", Exit: TempFailExit, Output: "registry down"}
	rs, pass := r.Execute(context.Background())
	if pass || len(rs) != 1 || rs[0].Result != Error || rs[0].Location != "remote:nod_1" {
		t.Fatalf("%v %+v", pass, rs)
	}
	if !strings.HasPrefix(rs[0].Notes, "check exited 75 (temporary failure)") || !strings.Contains(rs[0].Notes, "remote box: node nod_1 at 0123456789ab: exit 75\nregistry down") {
		t.Fatalf("notes %q", rs[0].Notes)
	}
}
