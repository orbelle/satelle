//go:build integration && unix

package tests

import (
	"os"
	"path/filepath"
)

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
