package grok

import "os"

func ForeignSandbox() bool {
	b, err := os.ReadFile("/proc/self/uid_map")
	if err != nil {
		return false
	}
	return !identityUIDMap(string(b))
}
