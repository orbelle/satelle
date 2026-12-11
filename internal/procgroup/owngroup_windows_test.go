//go:build windows

package procgroup

import "testing"

func ownGroup() {}

func assertSeparateGroup(*testing.T, int, int) {}
