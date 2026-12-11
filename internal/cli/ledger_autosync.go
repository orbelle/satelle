package cli

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	ckout "github.com/bobmcallan/satelle/internal/checkout"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/ledgerrepl"
	"github.com/bobmcallan/satelle/internal/ledgerstore"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/syncstate"
)

const autosyncRepoTimeout = 2 * time.Minute

func drawAutosyncOffset() time.Duration { return rand.N(mirror.SyncPeriod) }

var autosyncOffset = drawAutosyncOffset

var autosyncWait = func(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func ledgerAutosyncCmd() *cobra.Command {
	var noOffset bool
	cmd := &cobra.Command{
		Use:         "autosync",
		Short:       "Run the fallback sync pass over this machine's projects (run by satelle-sync.timer)",
		Hidden:      true,
		Annotations: map[string]string{ownSubstrateAnnotation: "true"},
		Long: `satelle ledger follow (satelle-follow.service) owns sync: it pushes and pulls
each project it covers within seconds. This pass is the fallback. A project
follow is connected for gets no push, pull or other store call: connected
means its store is satelle.dev and the project is bound, follow's
subscription is open, and satelle.dev answered follow's probe within the last
30 seconds. Such a project still gets the hook refresh, the mirror
confirmation, the seat fixes and the wakes below; a release or wake there
needs follow's last good pass with no local write after it (a failed follow
pass drops that proof), otherwise it is held with the reason, and follow pushes what it writes. That pass is recorded
as skipped because follow is connected. A project whose satelle.dev server
follow records in backoff (follow backs off from a server answering
Unavailable, DeadlineExceeded or ResourceExhausted, see satelle ledger follow
--help) is skipped the same way, under the same proof rule, until the backoff
period ends, and its pass is recorded as skipped because follow backs off
from a failing satelle.dev. For each other project
(~/.satelle/config.toml [projects]) whose [ledger] store is not local, push
the items this runtime is ahead on, then pull the items the store is ahead
on, by the rules of satelle ledger push and pull. An item in sync is not
touched; one that diverged or was refused is left on both sides and named.
An item that diverged in the last pass is not read from satelle.dev again
while neither its local head nor the store's head has changed: the pass names
it with the same state, fails as before and holds the wakes, and the first
pass after either head changes pulls it again. A pass on a satelle.dev project
first asks SyncService.Watermark; when the watermark equals the one the last
clean pass stored, this runtime's ledger is unchanged since that pass began and
it held no fork, the pass reads no Chain.Heads and pulls nothing (it still makes
the seat fixes and wakes below). A refused or unimplemented Watermark pages heads
as before and stores no watermark. Each project's outcome is recorded for
satelled's project page, and this machine's satelled's mirror of every
project visited, local store or not, is confirmed: marked fresh when
unchanged, otherwise sent a full snapshot. A satelled that is not answering
confirms nothing. A pre-1.0 project is skipped with one "needs upgrade" line
naming satelle upgrade --archive, is recorded so satelled shows it, and does
not fail the pass. Each other project's untracked harness hook files in use
are refreshed first, as satelle agents refresh does; a refresh failure is
printed and does not fail the pass. Before any project is visited the pass
runs doctor's projects check and its fix, as satelle doctor --resolve does: a
project whose path no longer exists is removed from this machine's projects.
In each project visited it also makes doctor's seat fixes that need no
answer, as satelle doctor --resolve does: a seat whose session has ended on
this machine, or whose item is in a terminal state, is released, recorded as
satelle-sync.service, and pushed in the same pass. It releases only where the
ledger store is local or the item was proven in sync with the store this
pass; otherwise it leaves the seat and records why. After the last project it
runs doctor's versions check once and restarts satelled when it runs another
build than the installed one; it never restarts a satelled that is not
answering and never installs or updates satelle. Each fix is one line of
satelle logs --doctor; what each project's pass left is recorded, and session
start lists only that. Each partition of this machine's satelled whose
recorded project path no longer exists is removed; a satelled that is not
answering removes no partition. After the seat fixes, the pass wakes each
queue this machine's ~/.satelle/config.toml [[wake]] names for the project:
where the store is local or the whole pass was proven in sync (one diverged,
refused or unsynced item holds every wake), it fires
the queue as satelle queue fire does (cause wake, by satelle-sync.service)
when it has members and no open run, and pushes the fire in the same pass;
the wake is off unless listed and never fails the pass. Exits 1 when any project's pass failed; a
confirm or a prune that fails does not fail the pass.

` + autosyncGuardHelp(),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			release, err := autosyncGuard(out, time.Now())
			if release == nil {
				return err
			}
			var d time.Duration
			if !noOffset {
				d = autosyncOffset()
			}
			fmt.Fprintf(out, "ledger autosync: this pass starts after a random offset of %s\n", d.Round(100*time.Millisecond))
			if err := autosyncWait(cmd.Context(), d); err != nil {
				release(time.Time{})
				return err
			}
			start := time.Now()
			defer func() { release(start) }()
			gc, err := config.LoadGlobal()
			if err != nil {
				return err
			}
			gc = runProjectsFix(cmd.Context(), gc, out)
			stale := staleHook(substrateTree(NewRootCmd()))
			var failed []string
			var visited []projectFix
			for _, path := range gc.Projects.Paths {
				ok, fix := autosyncProject(cmd.Context(), out, path, stale, gc.WakeQueues)
				if !ok {
					failed = append(failed, path)
				}
				if fix != nil {
					visited = append(visited, *fix)
				}
			}
			now := time.Now()
			machine := unattendedMachine(cmd.Context())
			for _, v := range visited {
				_ = recordUnattended(v.r, v.seats, machine, now)
				reportUnattended(out, v.path, v.seats.Actions, now)
			}
			reportUnattended(out, machineProject, machine.Actions, now)
			pruneGonePartitions(cmd.Context(), out)
			if len(failed) > 0 {
				return &exitError{code: ExitError, msg: fmt.Sprintf("ledger autosync: %d of %d project(s) failed: %s",
					len(failed), len(gc.Projects.Paths), strings.Join(failed, ", "))}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&noOffset, "no-offset", false, "start the pass at once, without the random offset (for a pass run by hand or in tests)")
	return cmd
}

func autosyncGuardHelp() string {
	n := int(mirror.SyncPeriod / time.Second)
	return fmt.Sprintf(`satelle-sync.timer (dev.satelle.sync on macOS) starts this pass every %[1]d
seconds (%[1]d s). A pass that starts waits a random offset of up to %[1]d
seconds, drawn afresh for each pass, before it contacts any store, and prints
that offset; --no-offset starts it at once. How long a pass took does not
count that offset. A pass that starts while another pass on this machine runs
starts nothing: it prints that a pass is already running and exits 0. When the
last finished pass took longer than %[1]d s, a pass that starts sooner after
that pass ended than it took starts nothing, prints when the next pass may
run, and exits 0. A pass that starts nothing contacts no store, makes no fix
and records no pass.`, n)
}

func autosyncGuard(out io.Writer, now time.Time) (release func(start time.Time), err error) {
	dir := config.GlobalDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	unlock, ok, err := ledger.TryLock(syncstate.RunLockPath(dir))
	if err != nil {
		return nil, err
	}
	if !ok {
		fmt.Fprintln(out, "ledger autosync: another pass is already running on this machine; this one starts nothing")
		return nil, nil
	}
	if last, ok, _ := syncstate.LastRun(dir); ok {
		took := last.Took()
		if next := last.EndedAt.Add(took); took > mirror.SyncPeriod && now.Before(next) {
			unlock()
			const stamp = "2006-01-02 15:04:05"
			fmt.Fprintf(out, "ledger autosync: the last pass took %s and ended %s; the next pass may run at %s; this one starts nothing\n",
				took.Round(time.Second), last.EndedAt.Local().Format(stamp), next.Local().Format(stamp))
			return nil, nil
		}
	}
	return func(start time.Time) {
		if !start.IsZero() {
			_ = syncstate.RecordRun(dir, start, time.Now())
		}
		unlock()
	}, nil
}

func runProjectsFix(ctx context.Context, gc config.GlobalConfig, out io.Writer) config.GlobalConfig {
	issues, notes := checkProjects(ctx, nil)
	for _, n := range notes {
		fmt.Fprintf(out, "projects not checked: %s\n", n)
	}
	if len(issues) == 0 {
		return gc
	}
	var rep resolveReport
	resolveProjects(&rep, issues)
	logUnattended(out, machineProject, rep.Actions, time.Now())
	for _, a := range rep.Actions {
		if a.Result == resultFailed {
			fmt.Fprintf(out, "%s: not fixed: %s\n", a.Problem, a.Detail)
			continue
		}
		fmt.Fprintln(out, a.Detail)
	}
	if fresh, err := config.LoadGlobal(); err == nil {
		return fresh
	}
	return gc
}

func pruneGonePartitions(ctx context.Context, out io.Writer) {
	c, ok := uiClient()
	if !ok {
		return
	}
	details, err := homePartitions(ctx)
	if err != nil {
		fmt.Fprintf(out, "partitions not pruned: %v\n", err)
		return
	}
	for _, d := range details {
		if !projectPathGone(d.Path) {
			continue
		}
		if err := c.Remove(ctx, d.RepoKey); err != nil {
			fmt.Fprintf(out, "partitions not pruned: %v\n", err)
			return
		}
		fmt.Fprintf(out, "%s: partition %s pruned: project path no longer exists\n", d.Path, d.RepoKey)
	}
}

func autosyncProject(ctx context.Context, out io.Writer, path string, stale func(string) bool, wakeFor func(string) []string) (bool, *projectFix) {
	if st, err := os.Stat(path); err != nil || !st.IsDir() {
		fmt.Fprintf(out, "%s: skipped: no such directory\n", path)
		return true, nil
	}
	r, err := findOwnRepo(path)
	if err != nil {
		fmt.Fprintf(out, "%s: skipped: %v\n", path, err)
		return true, nil
	}
	if m := kernel.LegacyMarkers(r.DataDir); len(m) > 0 {
		fmt.Fprintln(out, needsUpgradeLine(path, m))
		_ = syncstate.RecordPass(config.GlobalDir(), uiRepoRoot(r), syncstate.Pass{Upgrade: kernel.UpgradeCommand}, time.Now())
		return true, nil
	}
	hooks := refreshProject(r, stale)
	for _, f := range hooks.Changed {
		fmt.Fprintf(out, "%s: refreshed %s hooks\n", f.Path, f.Harness)
	}
	for _, f := range hooks.Failures {
		fmt.Fprintf(out, "%s: harness file not refreshed: %s\n", f.Path, f.Err)
	}
	pf := &projectFix{path: path, r: r}
	in, _ := doctorInputFor(r, nil)
	fix := func(k *kernel.Kernel, why string, synced func(string) bool) []string {
		rep, released := unattendedSeats(ctx, in, k, why, synced)
		pf.seats = rep
		return released
	}
	wake := func(k *kernel.Kernel, synced func(string) bool, why string) []string {
		return wakeQueues(out, path, k, wakeFor(uiRepoRoot(r)), synced, why)
	}
	root := uiRepoRoot(r)
	if st, _, err := syncstate.Load(config.GlobalDir(), root); err == nil && followCovers(r, st, time.Now()) {
		summary := syncFollowed(ctx, r, fix, wake, st, followSkipReason)
		_ = syncstate.RecordTimerPass(config.GlobalDir(), root, followSkipReason, time.Now())
		fmt.Fprintf(out, "%s: %s\n", path, summary)
		return true, pf
	}
	if until, ok := followBackoffUntil(r, time.Now()); ok {
		st, _, _ := syncstate.Load(config.GlobalDir(), root)
		summary := syncFollowed(ctx, r, fix, wake, st, followBackoffReason)
		_ = syncstate.RecordTimerPass(config.GlobalDir(), root, followBackoffReason, time.Now())
		fmt.Fprintf(out, "%s: %s until %s\n", path, summary, until.Format(time.TimeOnly))
		return true, pf
	}
	pass, summary := syncPass(ctx, r, fix, wake)
	_ = syncstate.RecordTimerPass(config.GlobalDir(), root, "", time.Now())
	if pass.Reason != "" {
		fmt.Fprintf(out, "%s: sync failing: %s\n", path, pass.Reason)
		return false, pf
	}
	fmt.Fprintf(out, "%s: %s\n", path, summary)
	return true, pf
}

type queueWake func(k *kernel.Kernel, synced func(string) bool, why string) []string

func syncPass(ctx context.Context, r repo, fix seatFix, wake queueWake) (syncstate.Pass, string) {
	ctx, cancel := context.WithTimeout(ctx, autosyncRepoTimeout)
	defer cancel()
	pass, summary := syncRepo(ctx, r, fix, wake)
	_ = syncstate.RecordPass(config.GlobalDir(), uiRepoRoot(r), pass, time.Now())
	confirmUI(ctx, r)
	return pass, summary
}

func syncRepo(ctx context.Context, r repo, fix seatFix, wake queueWake) (syncstate.Pass, string) {
	if wake == nil {
		wake = func(*kernel.Kernel, func(string) bool, string) []string { return nil }
	}
	k, err := r.open()
	if err != nil {
		fix(nil, err.Error(), nil)
		return syncstate.Pass{Reason: err.Error()}, ""
	}
	defer k.Close()
	if err := k.SetOrigin(k.Machine, ledger.RoleSync, hook.Caller()); err != nil {
		return syncstate.Pass{Reason: err.Error()}, ""
	}
	unlock, err := k.Ledger.LockPass()
	if err != nil {
		return syncstate.Pass{Reason: err.Error()}, ""
	}
	defer unlock()
	const op = "ledger autosync"
	local := func() (syncstate.Pass, string) {
		fix(k, "", allSynced)
		wake(k, allSynced, "")
		return syncstate.Pass{Store: syncstate.LocalStore}, "ledger store is local: nothing replicates"
	}
	unreached := func(store string, err error) (syncstate.Pass, string) {
		reason := hosted.Describe(op, err).Error()
		fix(k, reason, nil)
		return syncstate.Pass{Store: store, Reason: reason}, ""
	}
	spec, defaulted := resolveStore(k)
	if spec.Kind == ledgerstore.KindSatelleDev && !spec.External() && defaulted {
		if _, ok, err := loadBinding(r); err == nil && !ok {
			return local()
		}
	}
	s, closeFn, err := openStore(k, r, "autosync")
	defer closeFn()
	if err != nil {
		return unreached(spec.Kind, err)
	}
	if s == nil {
		return local()
	}
	if d, ok := s.(*ledgerrepl.Dev); ok {
		refreshPrincipal(ctx, k, d.Client)
		refreshWorkspace(ctx, r, d.Client)
	}
	rp := newReplicator(k, s, io.Discard)
	prev, _, _ := syncstate.Load(config.GlobalDir(), uiRepoRoot(r))
	if prev.SyncStore == s.Describe() {
		rp.Forks = knownForks(prev.SyncForks)
	}
	wm, marks := passMarks(ctx, k, s)
	var pushed ledgerrepl.Result
	var reasons []string
	release := func(released []string) {
		if len(released) == 0 {
			return
		}
		follow, err := rp.Push(ctx, distinct(released)...)
		pushed.Events += follow.Events
		pushed.Written = append(pushed.Written, follow.Written...)
		pushed.Items = len(distinct(pushed.Written))
		switch {
		case err != nil:
			reasons = append(reasons, hosted.Describe(op, err).Error())
		default:
			reasons = append(reasons, replicationReason("push", follow))
		}
	}
	if unchangedSince(prev, s.Describe(), wm, marks) {
		released := fix(k, "", allSynced)
		release(append(released, wake(k, allSynced, "")...))
		summary := fmt.Sprintf("synced with %s: unchanged since the last pass, heads not read; pushed %d event(s) on %d item(s)",
			s.Describe(), pushed.Events, pushed.Items)
		return syncstate.Pass{Store: s.Describe(), Reason: joinReasons(reasons), Pushed: pushed.Items, Watermark: wm, Marks: marks}, summary
	}
	res, err := rp.Sync(ctx)
	if err != nil {
		return unreached(s.Describe(), err)
	}
	pushed = res.Push
	reasons = []string{syncReason(res)}
	released := fix(k, "", syncedIn(res))
	release(append(released, wake(k, passSynced(res), "")...))
	summary := fmt.Sprintf("synced with %s: pushed %d event(s) on %d item(s), pulled %d event(s) on %d item(s)",
		s.Describe(), pushed.Events, pushed.Items, res.Pull.Events, res.Pull.Items)
	forked := make([]string, 0, len(res.Unsynced))
	for _, u := range res.Unsynced {
		forked = append(forked, u.Item+" ("+u.State+")")
	}
	return syncstate.Pass{Store: s.Describe(), Reason: joinReasons(reasons), Pushed: pushed.Items, Pulled: res.Pull.Items, Forked: forked, Forks: recordForks(res, prev.SyncForks), Watermark: wm, Marks: marks}, summary
}

func passMarks(ctx context.Context, k *kernel.Kernel, s ledgerrepl.Store) (*int64, string) {
	var wm *int64
	if w, ok := s.(ledgerrepl.Watermarker); ok {
		if v, err := w.Watermark(ctx); err == nil {
			wm = &v
		}
	}
	marks := ""
	if m, err := k.Ledger.Marks(); err == nil {
		marks = marksDigest(m)
	}
	return wm, marks
}

func unchangedSince(prev syncstate.State, store string, wm *int64, marks string) bool {
	return wm != nil && prev.SyncWatermark != nil && *prev.SyncWatermark == *wm &&
		prev.SyncStore == store && prev.SyncReason == "" && len(prev.SyncForks) == 0 &&
		marks != "" && prev.SyncMarks == marks
}

func knownForks(prev []syncstate.Fork) map[string]ledgerrepl.Fork {
	if len(prev) == 0 {
		return nil
	}
	out := make(map[string]ledgerrepl.Fork, len(prev))
	for _, f := range prev {
		out[f.Item] = ledgerrepl.Fork{Local: f.Local, Store: f.Store, State: f.State, Seq: f.Seq, Pulled: f.Pulled}
	}
	return out
}

func recordForks(res ledgerrepl.SyncResult, prev []syncstate.Fork) []syncstate.Fork {
	pulled := res.Pull.DivergedItems()
	var out []syncstate.Fork
	for _, u := range res.Unsynced {
		if !u.Forked() || u.LocalHead == "" || u.StoreHead == "" {
			continue
		}
		f := syncstate.Fork{Item: u.Item, Local: u.LocalHead, Store: u.StoreHead, State: u.State, Seq: u.Fork, Pulled: slices.Contains(pulled, u.Item)}
		if u.Fork >= 0 && u.Local > u.Fork {
			f.LocalPast = u.Local - u.Fork
		}
		if u.Known {
			for _, p := range prev {
				if p.Item == u.Item {
					f.Skipped = p.Skipped + 1
				}
			}
		}
		out = append(out, f)
	}
	return out
}

func refreshPrincipal(ctx context.Context, k *kernel.Kernel, c *hosted.Client) {
	if _, err := c.SyncIdentity(ctx); err != nil {
		return
	}
	k.Identity, k.Principal = ckout.SignedInAccount()
	_ = k.SetOrigin(k.Machine, ledger.RoleSync, hook.Caller())
}

func distinct(ids []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func joinReasons(parts []string) string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "; ")
}

func syncReason(res ledgerrepl.SyncResult) string {
	parts := []string{replicationReason("push", res.Push), replicationReason("pull", res.Pull)}
	if len(res.Unsynced) > 0 {
		lines := make([]string, 0, len(res.Unsynced))
		for _, u := range res.Unsynced {
			lines = append(lines, u.Item+" ("+u.State+")")
		}
		parts = append(parts, fmt.Sprintf("%d item(s) not synced: %s", len(res.Unsynced), strings.Join(lines, ", ")))
	}
	return joinReasons(parts)
}
