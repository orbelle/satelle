package reporeg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

func TestRegisteredOrigins(t *testing.T) {
	const origin = "ssh://git@example.invalid/o/r.git"
	checkout := t.TempDir()
	env := os.Environ()

	t.Run("a mapped, committed, valid entry", func(t *testing.T) {
		f := gittest.Factory(t, t.TempDir(), map[string]gittest.Registered{"r": {Origin: origin, Path: checkout}})
		regs, errs := RegisteredOrigins([]string{f, f}, checkout, env)
		if len(errs) != 0 || len(regs) != 1 {
			t.Fatalf("regs %+v, errs %v; want one registration", regs, errs)
		}
		if r := regs[0]; r.Name != "r" || r.URL != origin || r.Origin != "example.invalid/o/r" || filepath.Base(r.Factory) != "factory" {
			t.Fatalf("registration %+v", r)
		}
	})

	t.Run("the map points elsewhere", func(t *testing.T) {
		f := gittest.Factory(t, t.TempDir(), map[string]gittest.Registered{"r": {Origin: origin, Path: t.TempDir()}})
		if regs, errs := RegisteredOrigins([]string{f}, checkout, env); len(regs) != 0 || len(errs) != 0 {
			t.Fatalf("regs %+v, errs %v; want none", regs, errs)
		}
	})

	t.Run("a work-tree-only repos.toml contributes nothing", func(t *testing.T) {
		f := gittest.Factory(t, t.TempDir(), map[string]gittest.Registered{"other": {Origin: origin, Path: t.TempDir()}})
		write(t, filepath.Join(f, ".satelle"), TrackedFile, "[repos.r]\norigin = \""+origin+"\"\n")
		write(t, filepath.Join(f, ".satelle"), LocalFile, "[repos.r]\npath = \""+checkout+"\"\n")
		if regs, errs := RegisteredOrigins([]string{f}, checkout, env); len(regs) != 0 || len(errs) != 0 {
			t.Fatalf("regs %+v, errs %v; an uncommitted entry was read", regs, errs)
		}
	})

	t.Run("an entry with credentials is skipped", func(t *testing.T) {
		f := gittest.Factory(t, t.TempDir(), map[string]gittest.Registered{"r": {Origin: "https://u:SECRET@example.invalid/o/r.git", Path: checkout}})
		if regs, _ := RegisteredOrigins([]string{f}, checkout, env); len(regs) != 0 {
			t.Fatalf("regs %+v; an origin with credentials was registered", regs)
		}
	})

	t.Run("a factory that is the checkout is skipped", func(t *testing.T) {
		f := gittest.Factory(t, t.TempDir(), map[string]gittest.Registered{"r": {Origin: origin, Path: checkout}})
		if regs, errs := RegisteredOrigins([]string{f}, f, env); len(regs) != 0 || len(errs) != 0 {
			t.Fatalf("regs %+v, errs %v; want the checkout's own registry skipped", regs, errs)
		}
	})

	t.Run("an unreadable committed file names the factory", func(t *testing.T) {
		f := gittest.Factory(t, t.TempDir(), map[string]gittest.Registered{"r": {Origin: origin, Path: checkout}})
		write(t, filepath.Join(f, ".satelle"), TrackedFile, "[repos.r\n")
		gittest.Git(t, f, "commit", "-q", "-am", "broken")
		regs, errs := RegisteredOrigins([]string{f}, checkout, env)
		if len(regs) != 0 || len(errs) != 1 || !strings.Contains(errs[0].Error(), f) {
			t.Fatalf("regs %+v, errs %v; want one error naming %s", regs, errs, f)
		}
	})
}
