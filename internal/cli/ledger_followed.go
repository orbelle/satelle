package cli

import (
	"context"
	"time"

	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/procgroup"
	"github.com/bobmcallan/satelle/internal/syncstate"
)

const (
	followSkipReason = "satelle ledger follow is connected"
	followUnproven   = "a local write since follow's last good pass"
	followNoProof    = "no good follow pass since its last failed one"
)

func followCovers(r repo, st syncstate.State, now time.Time) bool {
	if !st.FollowConnected || now.Sub(st.FollowBeat) > followStale() {
		return false
	}
	if procgroup.Probe(procgroup.Proc{PID: st.FollowPID, Start: st.FollowStart}) != procgroup.Alive {
		return false
	}
	_, ok := followTarget(r)
	return ok
}

func syncFollowed(ctx context.Context, r repo, fix seatFix, wake queueWake, st syncstate.State) string {
	ctx, cancel := context.WithTimeout(ctx, autosyncRepoTimeout)
	defer cancel()
	defer confirmUI(ctx, r)
	k, err := r.open()
	if err != nil {
		fix(nil, err.Error(), nil)
		return "skipped sync: " + followSkipReason
	}
	defer k.Close()
	held := func(why string) {
		fix(k, why, nil)
		wake(k, nil, why)
	}
	if err := k.SetOrigin(k.Machine, ledger.RoleSync, hook.Caller()); err != nil {
		held(err.Error())
		return "skipped sync: " + followSkipReason
	}
	unlock, err := k.Ledger.LockPass()
	if err != nil {
		held(err.Error())
		return "skipped sync: " + followSkipReason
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
	return "skipped sync: " + followSkipReason
}
