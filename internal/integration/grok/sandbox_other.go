//go:build !linux

package grok

func ForeignSandbox() bool { return false }
