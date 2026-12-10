package common

import "testing"

func TestSatelleCommandDeny(t *testing.T) {
	for _, c := range []struct {
		rule, noun, verb string
		ok               bool
	}{
		{"Bash(satelle story set:*)", "story", "set", true},
		{"Bash(satelle task set:*)", "task", "set", true},
		{"Bash(satelle execution set:*)", "execution", "set", true},
		{"Bash(git push:*)", "", "", false},
		{"Bash(satelle story:*)", "", "", false},
		{"Bash(satelle story set x:*)", "", "", false},
		{"Bash(other story set:*)", "", "", false},
		{"Bash(satelle  story set:*)", "", "", false},
		{"Write", "", "", false},
	} {
		noun, verb, ok := SatelleCommandDeny(c.rule)
		if ok != c.ok || noun != c.noun || verb != c.verb {
			t.Errorf("SatelleCommandDeny(%q) = %q, %q, %v; want %q, %q, %v", c.rule, noun, verb, ok, c.noun, c.verb, c.ok)
		}
	}
}
