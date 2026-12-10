package grok

import "testing"

func TestIdentityUIDMap(t *testing.T) {
	for in, want := range map[string]bool{
		"         0          0 4294967295\n": true,
		"0 0 4294967295":                     true,
		"0 1000 1\n":                         false,
		"1000 1000 1\n":                      false,
		"0 0 4294967295\n0 0 4294967295\n":   false,
		"":                                   false,
	} {
		if got := identityUIDMap(in); got != want {
			t.Errorf("identityUIDMap(%q) = %v, want %v", in, got, want)
		}
	}
}
