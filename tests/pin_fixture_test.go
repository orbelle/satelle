//go:build integration

package tests

func (s *sandbox) withOrigin() {
	s.t.Helper()
	bare := realDir(s.t, s.t.TempDir())
	s.exec("git", "", "init", "-q", "--bare", bare)
	s.git("remote", "add", "origin", bare)
}

func (s *sandbox) land() {
	s.t.Helper()
	s.git("add", "-A")
	s.git("commit", "-q", "--allow-empty", "-m", "land")
	s.git("push", "-q", "origin", "HEAD:refs/heads/main")
	s.git("fetch", "-q", "origin", "main")
}

func (s *sandbox) landAndPin() {
	s.t.Helper()
	s.land()
	session, had := s.env["SATELLE_SESSION"]
	delete(s.env, "SATELLE_SESSION")
	s.must("project", "pin-origin")
	if had {
		s.env["SATELLE_SESSION"] = session
	}
}
