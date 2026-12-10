package mirror

import "time"

const (
	SyncPeriod      = 30 * time.Second
	SyncPassTimeout = 5 * time.Minute
	StaleAfter      = SyncPassTimeout + 2*SyncPeriod
	SyncFresh       = 4 * SyncPeriod
)

var (
	FollowRetryMin     = 250 * time.Millisecond
	FollowRetryMax     = 2 * time.Second
	FollowBeat         = 10 * time.Second
	FollowProbeTimeout = 5 * time.Second
	FollowBackoffMin   = 10 * time.Second
	FollowBackoffMax   = 5 * time.Minute
)

func FollowStale() time.Duration { return 3 * FollowBeat }

func (p Partition) LastIngest() (time.Time, bool) {
	if p.UpdatedAt == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, p.UpdatedAt)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func (p Partition) Stale(now time.Time) bool {
	t, ok := p.LastIngest()
	if !ok {
		return true
	}
	return now.UTC().Sub(t) > StaleAfter
}
