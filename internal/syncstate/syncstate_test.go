package syncstate

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestLoadMissingIsNotAnError(t *testing.T) {
	s, ok, err := Load(t.TempDir(), "/repo")
	if err != nil || ok {
		t.Fatalf("missing = (%+v, %v, %v)", s, ok, err)
	}
}

func TestRoundTrip(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	if err := RecordPass(home, "/repo", Pass{Store: "satelle.dev project p"}, now); err != nil {
		t.Fatal(err)
	}
	got, ok, err := Load(home, "/repo")
	if err != nil || !ok {
		t.Fatalf("load: ok=%v err=%v", ok, err)
	}
	if !got.SyncLastSuccess.Equal(now) || got.SyncStore != "satelle.dev project p" || got.SyncReason != "" {
		t.Fatalf("got %+v", got)
	}
}

func TestSyncMergeDoesNotClobberSnapshot(t *testing.T) {
	home := t.TempDir()
	snapAt := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	pushAt := time.Date(2026, 8, 1, 11, 0, 0, 0, time.UTC)
	if err := RecordSnapshot(home, "/repo", false, "snap fail", snapAt); err != nil {
		t.Fatal(err)
	}
	if err := RecordPass(home, "/repo", Pass{Store: "s"}, pushAt); err != nil {
		t.Fatal(err)
	}
	got, ok, err := Load(home, "/repo")
	if err != nil || !ok {
		t.Fatal(err)
	}
	if got.SnapshotReason != "snap fail" || !got.SnapshotLastFailure.Equal(snapAt) {
		t.Fatalf("snapshot clobbered: %+v", got)
	}
	if !got.SyncLastSuccess.Equal(pushAt) {
		t.Fatalf("sync missing: %+v", got)
	}
}

func TestTornFileIsNoState(t *testing.T) {
	home := t.TempDir()
	repo := "/repo"
	if err := RecordPass(home, repo, Pass{Store: "s"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	p := pathFor(home, repo)
	if err := os.WriteFile(p, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, ok, err := Load(home, repo)
	if err != nil {
		t.Fatalf("torn must not error: %v", err)
	}
	if ok {
		t.Fatal("torn file must be ok=false")
	}
}

func TestRepeatedFailureIncrementsPasses(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	if err := RecordPass(home, "/r", Pass{Store: "s", Reason: "boom"}, now); err != nil {
		t.Fatal(err)
	}
	if err := RecordPass(home, "/r", Pass{Store: "s", Reason: "boom"}, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, _, err := Load(home, "/r")
	if err != nil {
		t.Fatal(err)
	}
	if got.SyncPasses != 2 || got.SyncReason != "boom" {
		t.Fatalf("got %+v", got)
	}
}

func TestRecordPassFailureThenSuccess(t *testing.T) {
	home := t.TempDir()
	okAt := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	failAt := okAt.Add(time.Minute)
	againAt := failAt.Add(time.Minute)
	store := "satelle.dev project shared at https://satelle.dev"
	if err := RecordPass(home, "/repo", Pass{Store: store}, okAt); err != nil {
		t.Fatal(err)
	}
	if err := RecordPass(home, "/repo", Pass{Store: store, Reason: "rpc error: code = Unavailable"}, failAt); err != nil {
		t.Fatal(err)
	}
	got, _, _ := Load(home, "/repo")
	if got.SyncReason != "rpc error: code = Unavailable" || !got.SyncLastFailure.Equal(failAt) || !got.SyncLastSuccess.Equal(okAt) || !got.SyncLastAttempt.Equal(failAt) || got.SyncPasses != 1 || got.SyncStore != store {
		t.Fatalf("after a failure: %+v", got)
	}
	if err := RecordPass(home, "/repo", Pass{Store: store}, againAt); err != nil {
		t.Fatal(err)
	}
	got, _, _ = Load(home, "/repo")
	if got.SyncReason != "" || got.SyncPasses != 0 || !got.SyncLastSuccess.Equal(againAt) || !got.SyncLastFailure.Equal(failAt) {
		t.Fatalf("after a success: %+v", got)
	}
	if err := RecordPass(home, "/local", Pass{Store: LocalStore, Reason: "ignored"}, againAt); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := Load(home, "/local"); got.SyncStore != LocalStore || got.SyncReason != "" || !got.SyncLastSuccess.Equal(againAt) {
		t.Fatalf("a local store: %+v", got)
	}
}

func TestOldPushKeysAreIgnored(t *testing.T) {
	home := t.TempDir()
	if err := RecordPass(home, "/repo", Pass{Store: "local"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pathFor(home, "/repo"), []byte(`{"repo_path":"/repo","push_reason":"old","scope":"personal","sync_store":"local"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, ok, err := Load(home, "/repo")
	if err != nil || !ok || got.SyncStore != "local" || got.SyncReason != "" {
		t.Fatalf("load = %+v %v %v", got, ok, err)
	}
}

func TestRecordPassCounts(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	forks := []Fork{{Item: "sto_x", Local: "l", Store: "s", State: "diverged at 2", Seq: 2, Pulled: true, Skipped: 1}}
	if err := RecordPass(home, "/repo", Pass{Store: "s", Reason: "1 item(s) not synced: sto_x (diverged)", Pushed: 2, Pulled: 3, Forked: []string{"sto_x (diverged)"}, Forks: forks}, now); err != nil {
		t.Fatal(err)
	}
	st, ok, err := Load(home, "/repo")
	if err != nil || !ok || st.SyncPushed != 2 || st.SyncPulled != 3 || len(st.SyncForked) != 1 || st.SyncForked[0] != "sto_x (diverged)" || st.SyncReason == "" {
		t.Fatalf("recorded %+v %v %v", st, ok, err)
	}
	if !slices.Equal(st.SyncForks, forks) {
		t.Fatalf("recorded forks %+v, want %+v", st.SyncForks, forks)
	}
	if err := RecordPass(home, "/repo", Pass{Store: "s", Pushed: 1}, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	st, _, _ = Load(home, "/repo")
	if st.SyncPushed != 1 || st.SyncPulled != 0 || len(st.SyncForked) != 0 || len(st.SyncForks) != 0 || st.SyncReason != "" {
		t.Fatalf("a later pass did not replace the counts: %+v", st)
	}
}

func TestRecordPassUpgrade(t *testing.T) {
	home := t.TempDir()
	ok1 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	fail := ok1.Add(time.Hour)
	up := fail.Add(time.Hour)
	if err := RecordPass(home, "/repo", Pass{Store: "s", Pushed: 1}, ok1); err != nil {
		t.Fatal(err)
	}
	if err := RecordPass(home, "/repo", Pass{Store: "s", Reason: "unknown key review", Forked: []string{"x (y)"}, Forks: []Fork{{Item: "x", Local: "l", Store: "s", State: "diverged at 0"}}}, fail); err != nil {
		t.Fatal(err)
	}
	if err := RecordPass(home, "/repo", Pass{Upgrade: "satelle upgrade --archive"}, up); err != nil {
		t.Fatal(err)
	}
	got, _, err := Load(home, "/repo")
	if err != nil {
		t.Fatal(err)
	}
	if got.SyncUpgrade != "satelle upgrade --archive" || got.SyncReason != "" || got.SyncPasses != 0 ||
		got.SyncStore != "" || got.SyncPushed != 0 || len(got.SyncForked) != 0 || len(got.SyncForks) != 0 {
		t.Fatalf("upgrade pass recorded %+v", got)
	}
	if !got.SyncLastAttempt.Equal(up) || !got.SyncLastSuccess.Equal(ok1) || !got.SyncLastFailure.Equal(fail) {
		t.Fatalf("upgrade pass moved the stamps: %+v", got)
	}
	next := up.Add(time.Minute)
	if err := RecordPass(home, "/repo", Pass{Store: LocalStore}, next); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := Load(home, "/repo"); got.SyncUpgrade != "" || !got.SyncLastSuccess.Equal(next) {
		t.Fatalf("an ordinary pass kept the upgrade: %+v", got)
	}
}

func TestLoadReadsAFileWithTheDroppedSubstrateKeys(t *testing.T) {
	home := t.TempDir()
	repo := "/repo"
	p := pathFor(home, repo)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	old := `{"repo_path":"/repo","sync_store":"s","sync_last_success":"2026-08-01T12:00:00Z","sync_pushed":2,"snapshot_reason":"snap fail","substrate_areas":{"skills":{"state":"ok","paths":["a"],"checked_at":"2026-08-01T12:00:00Z"}},"substrate_checked_attempt":"2026-08-01T12:00:00Z"}`
	if err := os.WriteFile(p, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	got, ok, err := Load(home, repo)
	if err != nil || !ok {
		t.Fatalf("load = ok %v, err %v; want the state", ok, err)
	}
	want := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	if got.RepoPath != "/repo" || got.SyncStore != "s" || !got.SyncLastSuccess.Equal(want) || got.SyncPushed != 2 || got.SnapshotReason != "snap fail" {
		t.Fatalf("got %+v", got)
	}
}

func TestRecordUnattendedKeepsTheOtherGroups(t *testing.T) {
	g := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	if err := RecordPass(g, "/r", Pass{Store: "s", Reason: "down"}, now); err != nil {
		t.Fatal(err)
	}
	if err := RecordSnapshot(g, "/r", false, "no ui", now); err != nil {
		t.Fatal(err)
	}
	before, _, _ := Load(g, "/r")
	u := Unattended{At: now, Actions: []UnattendedAction{{Check: "seats", Key: "sto_1 s", Problem: "p", Result: Released}},
		Left: []UnattendedIssue{{Check: "versions", Key: "k", Problem: "q", Why: "w", Fix: "f"}}}
	if err := RecordUnattended(g, "/r", u); err != nil {
		t.Fatal(err)
	}
	after, _, err := Load(g, "/r")
	if err != nil {
		t.Fatal(err)
	}
	if after.SyncReason != before.SyncReason || after.SyncPasses != before.SyncPasses || !after.SyncLastFailure.Equal(before.SyncLastFailure) ||
		after.SnapshotReason != before.SnapshotReason || after.SnapshotPasses != before.SnapshotPasses {
		t.Errorf("RecordUnattended changed the sync or snapshot group: %+v -> %+v", before, after)
	}
	if !after.Unattended.At.Equal(now) || len(after.Unattended.Actions) != 1 || len(after.Unattended.Left) != 1 || after.Unattended.Left[0] != u.Left[0] {
		t.Errorf("unattended %+v, want %+v", after.Unattended, u)
	}
	if err := RecordUnattended(g, "/r", Unattended{At: now}); err != nil {
		t.Fatal(err)
	}
	if again, _, _ := Load(g, "/r"); len(again.Unattended.Actions) != 0 || len(again.Unattended.Left) != 0 {
		t.Errorf("RecordUnattended did not replace its group: %+v", again.Unattended)
	}
}

func TestRecordPassKeepsUnattended(t *testing.T) {
	g := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	u := Unattended{At: now, Left: []UnattendedIssue{{Check: "seats", Key: "sto_1 s", Why: "w"}}}
	if err := RecordUnattended(g, "/r", u); err != nil {
		t.Fatal(err)
	}
	if err := RecordPass(g, "/r", Pass{Store: LocalStore}, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := RecordSnapshot(g, "/r", true, "", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	st, _, err := Load(g, "/r")
	if err != nil {
		t.Fatal(err)
	}
	if !st.Unattended.At.Equal(now) || len(st.Unattended.Left) != 1 || st.Unattended.Left[0] != u.Left[0] {
		t.Errorf("unattended after RecordPass and RecordSnapshot = %+v, want %+v", st.Unattended, u)
	}
}

func TestUnattendedNames(t *testing.T) {
	u := Unattended{
		Left: []UnattendedIssue{{Check: "seats", Key: "sto_left s"}},
		Actions: []UnattendedAction{
			{Check: "versions", Key: "failed restart", Result: "failed"},
			{Check: "versions", Key: "applied restart", Result: "applied"},
			{Check: "seats", Key: "sto_released s", Result: Released},
		},
	}
	cases := []struct {
		name, check, key string
		want             bool
	}{
		{"left", "seats", "sto_left s", true},
		{"failed", "versions", "failed restart", true},
		{"applied", "versions", "applied restart", true},
		{"released", "seats", "sto_released s", false},
		{"absent", "seats", "sto_other s", false},
		{"same key, other check", "versions", "sto_left s", false},
	}
	for _, tc := range cases {
		if got := u.Names(tc.check, tc.key); got != tc.want {
			t.Errorf("%s: Names(%q, %q) = %v, want %v", tc.name, tc.check, tc.key, got, tc.want)
		}
	}
}

func TestFollowProofAndTimerRecordsRoundTripAndSurviveAPass(t *testing.T) {
	home := t.TempDir()
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	if err := RecordFollow(home, "/r", 42, "start-1", true, at); err != nil {
		t.Fatal(err)
	}
	if err := RecordFollowProof(home, "/r", "digest", at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := RecordTimerPass(home, "/r", "satelle ledger follow is connected", at.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := RecordPass(home, "/r", Pass{Store: "s", Pushed: 3, Pulled: 4}, at.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	got, ok, err := Load(home, "/r")
	if err != nil || !ok {
		t.Fatalf("load: ok=%v err=%v", ok, err)
	}
	if got.FollowPID != 42 || got.FollowStart != "start-1" || !got.FollowConnected || !got.FollowBeat.Equal(at) {
		t.Fatalf("follow record = %+v", got)
	}
	if got.FollowProvenMarks != "digest" || !got.FollowProvenAt.Equal(at.Add(time.Second)) {
		t.Fatalf("proof = %q at %s", got.FollowProvenMarks, got.FollowProvenAt)
	}
	if got.TimerSkipped != "satelle ledger follow is connected" || !got.TimerPassAt.Equal(at.Add(2*time.Second)) {
		t.Fatalf("timer = %q at %s", got.TimerSkipped, got.TimerPassAt)
	}
	if got.SyncPushed != 3 || got.SyncPulled != 4 {
		t.Fatalf("pass = %+v", got)
	}
	if err := RecordTimerPass(home, "/r", "", at.Add(4*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := RecordFollow(home, "/r", 42, "start-1", false, at.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	got, _, _ = Load(home, "/r")
	if got.TimerSkipped != "" || got.FollowConnected || got.SyncPushed != 3 || got.FollowProvenMarks != "digest" {
		t.Fatalf("after full pass and disconnect = %+v", got)
	}
}

func TestRecordRunRoundTrip(t *testing.T) {
	home := t.TempDir()
	if r, ok, err := LastRun(home); err != nil || ok {
		t.Fatalf("missing run record = (%+v, %v, %v)", r, ok, err)
	}
	start := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	end := start.Add(49400 * time.Millisecond)
	if err := RecordRun(home, start, end); err != nil {
		t.Fatal(err)
	}
	r, ok, err := LastRun(home)
	if err != nil || !ok {
		t.Fatalf("LastRun = (%+v, %v, %v)", r, ok, err)
	}
	if !r.StartedAt.Equal(start) || !r.EndedAt.Equal(end) || r.Took() != 49400*time.Millisecond {
		t.Fatalf("LastRun = %+v took %s", r, r.Took())
	}
	if got := RunLockPath(home); got != filepath.Join(home, "autosync.lock") {
		t.Fatalf("RunLockPath = %s", got)
	}
	if err := os.WriteFile(filepath.Join(home, "autosync-run.json"), []byte("{torn"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := LastRun(home); err != nil || ok {
		t.Fatalf("torn run record: ok=%v err=%v", ok, err)
	}
}

func TestServerBackoffRecordRoundTrips(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC)
	a := ServerBackoff{Delay: 20 * time.Second, Until: now.Add(25 * time.Second), Since: now}
	b := ServerBackoff{Delay: 5 * time.Minute, Until: now.Add(7 * time.Minute), Since: now.Add(-time.Hour)}
	if err := RecordServerBackoff(home, "https://a.example", a); err != nil {
		t.Fatal(err)
	}
	if err := RecordServerBackoff(home, "https://b.example", b); err != nil {
		t.Fatal(err)
	}
	for server, want := range map[string]ServerBackoff{"https://a.example": a, "https://b.example": b} {
		got, ok, err := LoadServerBackoff(home, server)
		if err != nil || !ok || got.Delay != want.Delay || !got.Until.Equal(want.Until) || !got.Since.Equal(want.Since) {
			t.Errorf("%s = (%+v, %v, %v), want %+v", server, got, ok, err, want)
		}
	}
	if err := RecordServerBackoff(home, "https://a.example", ServerBackoff{}); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := LoadServerBackoff(home, "https://a.example"); err != nil || ok {
		t.Errorf("cleared server = (%+v, %v, %v), want not found", got, ok, err)
	}
	if got, ok, err := LoadServerBackoff(home, "https://b.example"); err != nil || !ok || got.Delay != b.Delay {
		t.Errorf("other server after a clear = (%+v, %v, %v), want %+v", got, ok, err, b)
	}
	if got, ok, err := LoadServerBackoff(t.TempDir(), "https://a.example"); err != nil || ok {
		t.Errorf("no record = (%+v, %v, %v)", got, ok, err)
	}
}

func TestRecordPassStoresWatermarkOnlyWhenClean(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	ptr := func(v int64) *int64 { return &v }
	load := func() State {
		t.Helper()
		s, _, err := Load(home, "/repo")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	for _, w := range []int64{7, 0} {
		if err := RecordPass(home, "/repo", Pass{Store: "satelle.dev project p", Watermark: ptr(w), Marks: "m"}, now); err != nil {
			t.Fatal(err)
		}
		if s := load(); s.SyncWatermark == nil || *s.SyncWatermark != w || s.SyncMarks != "m" {
			t.Fatalf("clean pass with watermark %d stored %v, marks %q", w, s.SyncWatermark, s.SyncMarks)
		}
	}
	_ = RecordPass(home, "/repo", Pass{Store: "satelle.dev project p", Reason: "x", Watermark: ptr(8), Marks: "m"}, now)
	if s := load(); s.SyncWatermark != nil || s.SyncMarks != "" {
		t.Fatalf("failed pass left watermark %v, marks %q", s.SyncWatermark, s.SyncMarks)
	}
	_ = RecordPass(home, "/repo", Pass{Store: "satelle.dev project p", Watermark: ptr(9), Marks: "m"}, now)
	_ = RecordPass(home, "/repo", Pass{Upgrade: "upgrade satelle"}, now)
	if s := load(); s.SyncWatermark != nil || s.SyncMarks != "" {
		t.Fatalf("upgrade pass left watermark %v, marks %q", s.SyncWatermark, s.SyncMarks)
	}
	_ = RecordPass(home, "/repo", Pass{Store: "satelle.dev project p", Watermark: ptr(9), Marks: "m"}, now)
	_ = RecordPass(home, "/repo", Pass{Store: "satelle.dev project p", Marks: "m"}, now)
	if s := load(); s.SyncWatermark != nil {
		t.Fatalf("clean pass that read no watermark left %v", *s.SyncWatermark)
	}
}
