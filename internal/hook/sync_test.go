package hook

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/gittest"
)

func TestOriginMainFailureReturnsTheProvedHead(t *testing.T) {
	f := newSyncFixture(t)
	gittest.Git(t, f.main, "fetch", "-q", "origin", "main")
	main := headOf(t, f.main)
	gittest.Git(t, f.main, "commit", "-q", "--allow-empty", "-m", "local")
	other := headOf(t, f.main)
	r := gitfacts.Repo{Dir: f.main}

	seam := pinnedRemoteHead
	t.Cleanup(func() { pinnedRemoteHead = seam })
	pinnedRemoteHead = func(url, ref string, timeout time.Duration) (string, error) {
		head, err := gitfacts.PinnedRemoteHead(url, ref, timeout)
		gittest.Git(t, f.main, "update-ref", "refs/remotes/origin/main", other)
		return head, err
	}
	proved, failure := OriginMainFailure(r, f.main, f.origin)
	if failure != "" || proved != main {
		t.Fatalf("OriginMainFailure = %q, %q; want the remote's head %s and no failure", proved, failure, main)
	}

	gittest.Git(t, f.main, "update-ref", "refs/remotes/origin/main", main)
	pinnedRemoteHead = func(string, string, time.Duration) (string, error) { return other, nil }
	proved, failure = OriginMainFailure(r, f.main, f.origin)
	if proved != "" || !strings.Contains(failure, "is not the commit origin's main holds at the pinned origin") || strings.Contains(failure, f.origin) {
		t.Fatalf("OriginMainFailure with a different remote head = %q, %q; want no id and the mismatch text without the URL", proved, failure)
	}

	pinnedRemoteHead = seam
	if got := originMainFailure(r, f.main); got != "" {
		t.Fatalf("originMainFailure on a synced checkout = %q, want none", got)
	}
	gittest.Git(t, f.main, "update-ref", "refs/remotes/origin/main", other)
	if got := originMainFailure(r, f.main); !strings.Contains(got, "origin/main is not the commit origin's main holds (or origin could not be read)") {
		t.Fatalf("originMainFailure with a moved tracking ref = %q, want today's mismatch text", got)
	}
}

func TestOriginMainFailureNamesAuthFailure(t *testing.T) {
	f := newSyncFixture(t)
	gittest.Git(t, f.main, "fetch", "-q", "origin", "main")
	main := headOf(t, f.main)
	r := gitfacts.Repo{Dir: f.main}
	const url = "https://example.invalid/o/r.git"

	seam := pinnedRemoteHead
	t.Cleanup(func() { pinnedRemoteHead = seam })
	pinnedRemoteHead = func(string, string, time.Duration) (string, error) {
		return "", fmt.Errorf("x: %w", gitfacts.ErrPinnedOriginAuth)
	}
	proved, failure := OriginMainFailure(r, f.main, url)
	for _, want := range []string{"refused authentication", "example.invalid/o/r", "credential.<url>.helper", "ssh://"} {
		if proved != "" || !strings.Contains(failure, want) {
			t.Fatalf("OriginMainFailure on an authentication failure = %q, %q; want no id and a failure naming %q", proved, failure, want)
		}
	}
	if strings.Contains(failure, "is not the commit origin's main holds") {
		t.Fatalf("authentication failure reads as a moved head: %q", failure)
	}

	gittest.Git(t, f.main, "commit", "-q", "--allow-empty", "-m", "other")
	other := headOf(t, f.main)
	gittest.Git(t, f.main, "reset", "-q", "--hard", main)
	pinnedRemoteHead = func(string, string, time.Duration) (string, error) { return other, nil }
	proved, failure = OriginMainFailure(r, f.main, url)
	if proved != "" || !strings.Contains(failure, "is not the commit origin's main holds at the pinned origin") || strings.Contains(failure, "refused authentication") {
		t.Fatalf("OriginMainFailure with a moved head = %q, %q; want the mismatch text and no authentication failure", proved, failure)
	}
}
