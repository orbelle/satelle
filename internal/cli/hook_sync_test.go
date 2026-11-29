package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

func TestHookGateMainSyncNeedsNoSeatAtAll(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	writeOperatorWorkflow(t, dir)
	gittest.Git(t, dir, "branch", "-M", "main")
	origin := filepath.Join(t.TempDir(), "origin.git")
	gittest.Git(t, dir, "init", "-q", "--bare", "-b", "main", origin)
	gittest.Git(t, dir, "remote", "add", "origin", origin)

	a := createID(t, "story", "create", "--title", "ship", "--workflow", "ops")
	must(t, "story", "set", a, "--status", "deploy")
	must(t, "story", "seat", a, "--session", "s-1")
	b := createID(t, "story", "create", "--title", "wait", "--workflow", "gated")
	must(t, "story", "seat", b, "--session", "s-2")

	publish := func() {
		t.Helper()
		gittest.Git(t, dir, "add", "-A")
		gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "fixture")
		gittest.Git(t, dir, "push", "-q", "-u", "origin", "main")
		if st := gittest.Git(t, dir, "status", "--porcelain"); st != "" {
			t.Fatalf("fixture tree is not clean:\n%s", st)
		}
	}
	publish()

	pull := "git -C " + dir + " pull --ff-only"
	const seatReason = "Edits are allowed only while this session holds a seat"
	const seated = "this session holds a seat, or its seats cannot be read"
	gate := func(session string) (bool, string) {
		t.Helper()
		return hookGate(t, dir, session, "Bash", "", pull)
	}

	if deny, reason := gate("s-0"); deny {
		t.Fatalf("a session holding no seat was refused the sync: %s", reason)
	}
	for _, s := range []string{"s-1", "s-2", ""} {
		deny, reason := gate(s)
		if !deny || !strings.Contains(reason, seatReason) || !strings.Contains(reason, seated) {
			t.Errorf("session %q: deny %v, reason %q; want the seat-required refusal naming the held seat", s, deny, reason)
		}
	}

	settings := filepath.Join(dir, ".satelle", "satelle.toml")
	good, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, append(append([]byte{}, good...), "\n[mystery]\nx = 1\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	publish()
	for _, s := range []string{"s-0", "s-1"} {
		deny, reason := gate(s)
		if !deny || !strings.Contains(reason, "configuration is invalid, so only its own files may be edited") {
			t.Errorf("invalid configuration, session %q: deny %v, reason %q; want the lockdown refusal", s, deny, reason)
		}
	}
}
