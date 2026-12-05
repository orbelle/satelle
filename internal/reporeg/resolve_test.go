package reporeg

import (
	"testing"

	"github.com/bobmcallan/satelle/internal/remotedef"
)

func TestGitHubHostIsRemotedefs(t *testing.T) {
	if gitHubHost != remotedef.DefaultGitHubHost {
		t.Fatalf("gitHubHost %q, remotedef.DefaultGitHubHost %q", gitHubHost, remotedef.DefaultGitHubHost)
	}
}

func TestRegistryResolve(t *testing.T) {
	reg := func(origins map[string]string) Registry {
		r := Registry{Tracked: map[string]Entry{}}
		for n, o := range origins {
			r.Tracked[n] = Entry{URL: o}
		}
		return r
	}
	bad := reg(map[string]string{"x": "https://github.com/o/x"})
	bad.Tracked["x"] = Entry{URL: "https://github.com/o/x", Tier: "bogus"}
	for _, c := range []struct {
		name string
		reg  Registry
		repo string
		want string
	}{
		{"one match", reg(map[string]string{"x": "https://github.com/o/x", "y": "https://github.com/o/y"}), "o/x", "x"},
		{"host case and .git", reg(map[string]string{"x": "https://GitHub.com/O/x.git"}), "O/x", "x"},
		{"two matches", reg(map[string]string{"x": "https://github.com/o/x", "x2": "git@github.com:o/x.git"}), "o/x", "o/x"},
		{"no match", reg(map[string]string{"y": "https://github.com/o/y"}), "o/x", "o/x"},
		{"invalid entry", bad, "o/x", "o/x"},
		{"other host", reg(map[string]string{"x": "https://gitlab.com/o/x"}), "o/x", "o/x"},
		{"registered name", reg(map[string]string{"x": "https://github.com/o/x"}), "x", "x"},
		{"self", reg(map[string]string{"x": "https://github.com/o/x"}), Self, Self},
		{"empty", reg(map[string]string{"x": "https://github.com/o/x"}), "", ""},
		{"control character", reg(map[string]string{"x": "https://github.com/o/x"}), "o/x\x07", "o/x\x07"},
	} {
		if got := c.reg.Resolve(c.repo); got != c.want {
			t.Errorf("%s: Resolve(%q) = %q, want %q", c.name, c.repo, got, c.want)
		}
	}
}
