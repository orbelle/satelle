package grok

import "strings"

func identityUIDMap(content string) bool {
	lines := strings.Split(strings.TrimSpace(content), "\n")
	if len(lines) != 1 {
		return false
	}
	f := strings.Fields(lines[0])
	return len(f) == 3 && f[0] == "0" && f[1] == "0" && f[2] == "4294967295"
}
