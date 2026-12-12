package cli

import (
	"context"
	"time"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/procgroup"
	"github.com/bobmcallan/satelle/internal/syncstate"
)

const (
	followSkipReason    = "satelle ledger follow is connected"
	followBackoffReason = "satelle ledger follow backs off from a failing satelle.dev"
	followUnproven      = "a local write since follow's last good pass"
	followNoProof       = "no good follow pass since its last failed one"
)

func followCovers(r repo, st syncstate.State, now time.Time) bool {
	if !st.FollowConnected || now.Sub(st.FollowBeat) > mirror.FollowStale() {
		return false
	}
	if procgroup.Probe(procgroup.Proc{PID: st.FollowPID, Start: st.FollowStart}) != procgroup.Alive {
		return false
	}
	_, ok := followTarget(r, nil)
	return ok
}

func followBackoff(b binding) (syncstate.ServerBackoff, bool) {
	rec, found, err := syncstate.LoadServerBackoff(config.GlobalDir(), b.Server)
	return rec, err == nil && found
}

func followBackoffUntil(r repo, now time.Time) (time.Time, bool) {
	b, ok := followTarget(r, nil)
	if !ok {
		return time.Time{}, false
	}
	rec, ok := followBackoff(b)
	if !ok {
		return time.Time{}, false
	}
	return rec.Until, now.Before(rec.Until)
}

func syncFollowed(ctx context.Context, r repo, fix seatFix, wake queueWake, st syncstate.State, reason string) string {
	ctx, cancel := context.WithTimeout(ctx, autosyncRepoTimeout)
	defer cancel()
	defer confirmUI(ctx, r)
	k, err := r.open()
	if err != nil {
		fix(nil, err.Error(), nil)
		return "skipped sync: " + reason
	}
	defer k.Close()
	held := func(why string) {
		fix(k, why, nil)
		wake(k, nil, why)
	}
	if err := k.SetOrigin(k.Machine, ledger.RoleSync, hook.Caller()); err != nil {
		held(err.Error())
		return "skipped sync: " + reason
	}
	unlock, err := k.Ledger.LockPass()
	if err != nil {
		held(err.Error())
		return "skipped sync: " + reason
	}
	defer unlock()
	marks, err := k.Ledger.Marks()
	switch {
	case st.FollowProvenAt.IsZero() || st.FollowProvenMarks == "":
		held(followNoProof)
	case err == nil && marksDigest(marks) == st.FollowProvenMarks:
		fix(k, "", allSynced)
		wake(k, allSynced, "")
	default:
		held(followUnproven)
	}
	return "skipped sync: " + reason
}
