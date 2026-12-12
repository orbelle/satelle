package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/syncstate"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
)

func TestStatusReportsSync(t *testing.T) {
	newMachine(t)
	srv := fakeserver.Start(t, testToken)
	must(t, "project", "create", "shared", "--bind", "--server", srv.URL)
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	b, ok, err := loadBinding(r)
	if err != nil || !ok {
		t.Fatalf("loadBinding = %v, %v", ok, err)
	}
	global, path := config.GlobalDir(), uiRepoRoot(r)
	pass := func(p syncstate.Pass, at time.Time) {
		t.Helper()
		if err := syncstate.RecordPass(global, path, p, at); err != nil {
			t.Fatal(err)
		}
	}
	backoff := func(rec syncstate.ServerBackoff) {
		t.Helper()
		if err := syncstate.RecordServerBackoff(global, b.Server, rec); err != nil {
			t.Fatal(err)
		}
	}

	if rep, raw := statusJSON(t); rep.Sync != nil || strings.Contains(raw, `"sync"`) {
		t.Fatalf("unsynced: status --json carries sync: %s", raw)
	}

	const store, reason = "satelle.dev project p", "rpc error: code = Unavailable"
	okAt := time.Now().Add(-10 * time.Minute).UTC().Truncate(time.Second)
	pass(syncstate.Pass{Store: store}, okAt)
	rep, raw := statusJSON(t)
	if rep.Sync == nil || !rep.Sync.LastSuccess.Equal(okAt) || rep.Sync.Store != store || rep.Sync.Reason != "" || rep.Sync.Backoff != nil {
		t.Fatalf("succeeded: sync = %+v (%s), want last_success %s and no reason", rep.Sync, raw, okAt)
	}

	failAt := okAt.Add(5 * time.Minute)
	pass(syncstate.Pass{Store: store, Reason: reason}, failAt)
	rep, raw = statusJSON(t)
	if s := rep.Sync; s == nil || s.Reason != reason || !s.LastFailure.Equal(failAt) || s.Failures != 1 || !s.LastSuccess.Equal(okAt) {
		t.Fatalf("failed: sync = %+v (%s)", rep.Sync, raw)
	}
	out := must(t, "status")
	for _, want := range []string{"last synced", "failing: " + reason} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}

	until := time.Now().Add(2 * time.Minute).UTC().Truncate(time.Second)
	backoff(syncstate.ServerBackoff{Delay: 40 * time.Second, Until: until, Since: failAt})
	rep, raw = statusJSON(t)
	if s := rep.Sync; s == nil || s.Backoff == nil || s.Backoff.Server != b.Server || !s.Backoff.Until.Equal(until) || !s.Backoff.Since.Equal(failAt) {
		t.Fatalf("backoff: sync = %+v (%s), want backoff on %s until %s", rep.Sync, raw, b.Server, until)
	}
	if out := must(t, "status"); !strings.Contains(out, "follow backing off until") {
		t.Errorf("status lacks the follow backoff:\n%s", out)
	}

	clearAt := time.Now().UTC().Truncate(time.Second)
	pass(syncstate.Pass{Store: store}, clearAt)
	backoff(syncstate.ServerBackoff{})
	rep, raw = statusJSON(t)
	if s := rep.Sync; s == nil || s.Reason != "" || s.Backoff != nil || !s.LastSuccess.Equal(clearAt) || strings.Contains(raw, `"backoff"`) || strings.Contains(raw, `"reason"`) {
		t.Fatalf("cleared: sync = %+v (%s)", rep.Sync, raw)
	}

	pass(syncstate.Pass{Store: syncstate.LocalStore}, clearAt)
	if rep, raw := statusJSON(t); rep.Sync != nil || strings.Contains(raw, `"sync"`) {
		t.Fatalf("local store: status --json carries sync: %s", raw)
	}
}
