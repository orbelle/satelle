//go:build integration && unix

package tests

import (
	"os"
	"path/filepath"
	"strings"
)

func (s *sandbox) offMainRefused(id, kind, base, status string) {
	s.t.Helper()
	before := len(s.gateRuns(id))
	r := s.run(kind, "set", id, "--status", status)
	want := id + ": its recorded base " + base[:12] + " is not on origin/main"
	reseat := "satelle " + kind + " seat " + id + " --base origin/main"
	if r.code != 1 || !strings.Contains(r.err, want) || !strings.Contains(r.err, reseat) {
		s.t.Fatalf("%s set %s --status %s: exit %d, want a refusal naming %q and %q\n%s%s", kind, id, status, r.code, want, reseat, r.out, r.err)
	}
	if n := len(s.gateRuns(id)); n != before {
		s.t.Errorf("a gate ran on a base off origin/main (%d gate.run, was %d)", n, before)
	}
}

func (s *treeSandbox) offMain(id, base string) {
	s.t.Helper()
	s.offMainRefused(id, "story", base, "build")
	if st := s.get(id).Status; st != "plan" {
		s.t.Errorf("status %q after a refusal, want plan", st)
	}
}

func (s *treeSandbox) itemOnMain(title string) string {
	s.t.Helper()
	back := strings.TrimSpace(s.git("rev-parse", "--abbrev-ref", "HEAD"))
	s.git("checkout", "-q", "main")
	id := s.item(title)
	s.git("checkout", "-q", back)
	return id
}

func (s *treeSandbox) land(branch string) {
	s.t.Helper()
	s.git("push", "-q", "origin", branch+":refs/heads/main")
	s.git("fetch", "-q", "origin", "main")
}

func (s *sandbox) sshShimDir() string {
	s.t.Helper()
	for _, d := range s.path {
		if _, err := os.Stat(filepath.Join(d, "ssh")); err == nil {
			return d
		}
	}
	s.t.Fatal("the sandbox has no ssh shim on its path")
	return ""
}
