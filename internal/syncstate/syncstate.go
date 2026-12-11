package syncstate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bobmcallan/satelle/internal/config"
)

const fileName = "workstate-sync.json"

type State struct {
	RepoPath string `json:"repo_path"`

	SyncStore       string    `json:"sync_store,omitempty"`
	SyncLastAttempt time.Time `json:"sync_last_attempt,omitempty"`
	SyncLastSuccess time.Time `json:"sync_last_success,omitempty"`
	SyncLastFailure time.Time `json:"sync_last_failure,omitempty"`
	SyncReason      string    `json:"sync_reason,omitempty"`
	SyncPasses      int       `json:"sync_passes,omitempty"`
	SyncPushed      int       `json:"sync_pushed,omitempty"`
	SyncPulled      int       `json:"sync_pulled,omitempty"`
	SyncForked      []string  `json:"sync_forked,omitempty"`
	SyncForks       []Fork    `json:"sync_forks,omitempty"`
	SyncUpgrade     string    `json:"sync_upgrade,omitempty"`
	SyncWatermark   *int64    `json:"sync_watermark,omitempty"`
	SyncMarks       string    `json:"sync_marks,omitempty"`

	SnapshotLastSuccess time.Time `json:"snapshot_last_success,omitempty"`
	SnapshotLastFailure time.Time `json:"snapshot_last_failure,omitempty"`
	SnapshotReason      string    `json:"snapshot_reason,omitempty"`
	SnapshotPasses      int       `json:"snapshot_passes,omitempty"`

	FollowPID         int       `json:"follow_pid,omitempty"`
	FollowStart       string    `json:"follow_start,omitempty"`
	FollowConnected   bool      `json:"follow_connected,omitempty"`
	FollowBeat        time.Time `json:"follow_beat,omitzero"`
	FollowProvenAt    time.Time `json:"follow_proven_at,omitzero"`
	FollowProvenMarks string    `json:"follow_proven_marks,omitempty"`

	TimerPassAt  time.Time `json:"timer_pass_at,omitzero"`
	TimerSkipped string    `json:"timer_skipped,omitempty"`

	Unattended Unattended `json:"unattended,omitzero"`
}

func RecordFollow(globalDir, repoPath string, pid int, start string, connected bool, now time.Time) error {
	return record(globalDir, repoPath, func(s *State) {
		s.FollowPID, s.FollowStart, s.FollowConnected, s.FollowBeat = pid, start, connected, now
	})
}

func RecordFollowProof(globalDir, repoPath, marks string, now time.Time) error {
	return record(globalDir, repoPath, func(s *State) {
		s.FollowProvenAt, s.FollowProvenMarks = now, marks
	})
}

func RecordTimerPass(globalDir, repoPath, skipped string, now time.Time) error {
	return record(globalDir, repoPath, func(s *State) {
		s.TimerPassAt, s.TimerSkipped = now, skipped
	})
}

const Released = "released"

type Unattended struct {
	At      time.Time          `json:"at"`
	Actions []UnattendedAction `json:"actions,omitempty"`
	Left    []UnattendedIssue  `json:"left,omitempty"`
}

type UnattendedAction struct {
	Check   string `json:"check"`
	Key     string `json:"key"`
	Problem string `json:"problem"`
	Result  string `json:"result"`
	Detail  string `json:"detail,omitempty"`
}

type UnattendedIssue struct {
	Check   string `json:"check"`
	Key     string `json:"key"`
	Problem string `json:"problem"`
	Why     string `json:"why"`
	Fix     string `json:"fix"`
}

func (u Unattended) Names(check, key string) bool {
	for _, l := range u.Left {
		if l.Check == check && l.Key == key {
			return true
		}
	}
	for _, a := range u.Actions {
		if a.Check == check && a.Key == key && a.Result != Released {
			return true
		}
	}
	return false
}

func RecordUnattended(globalDir, repoPath string, u Unattended) error {
	return record(globalDir, repoPath, func(s *State) { s.Unattended = u })
}

var mu sync.Mutex

func pathFor(globalDir, repoPath string) string {
	return filepath.Join(globalDir, config.RepoKey(repoPath), fileName)
}

func Load(globalDir, repoPath string) (State, bool, error) {
	mu.Lock()
	defer mu.Unlock()
	return loadLocked(globalDir, repoPath)
}

func loadLocked(globalDir, repoPath string) (State, bool, error) {
	b, err := os.ReadFile(pathFor(globalDir, repoPath))
	if err != nil {
		if os.IsNotExist(err) {
			return State{}, false, nil
		}
		return State{}, false, err
	}
	var s State
	if json.Unmarshal(b, &s) != nil {
		return State{}, false, nil
	}
	return s, true, nil
}

const LocalStore = "local"

type Pass struct {
	Store, Reason  string
	Pushed, Pulled int
	Forked         []string
	Forks          []Fork
	Upgrade        string
	Watermark      *int64
	Marks          string
}

type Fork struct {
	Item      string `json:"item"`
	Local     string `json:"local"`
	Store     string `json:"store"`
	State     string `json:"state"`
	Seq       int    `json:"seq"`
	Pulled    bool   `json:"pulled,omitempty"`
	Skipped   int    `json:"skipped,omitempty"`
	LocalPast int    `json:"local_past,omitempty"`
}

func RecordPass(globalDir, repoPath string, p Pass, now time.Time) error {
	return record(globalDir, repoPath, func(s *State) {
		if p.Upgrade != "" {
			s.SyncUpgrade = p.Upgrade
			s.SyncLastAttempt = now
			s.SyncStore, s.SyncReason, s.SyncPasses = "", "", 0
			s.SyncPushed, s.SyncPulled, s.SyncForked, s.SyncForks = 0, 0, nil, nil
			s.SyncWatermark, s.SyncMarks = nil, ""
			return
		}
		s.SyncUpgrade = ""
		s.SyncStore = p.Store
		s.SyncLastAttempt = now
		s.SyncPushed, s.SyncPulled, s.SyncForked, s.SyncForks = p.Pushed, p.Pulled, p.Forked, p.Forks
		if p.Reason == "" || p.Store == LocalStore {
			s.SyncLastSuccess = now
			s.SyncReason = ""
			s.SyncPasses = 0
			s.SyncWatermark, s.SyncMarks = p.Watermark, p.Marks
			return
		}
		s.SyncWatermark, s.SyncMarks = nil, ""
		s.SyncLastFailure = now
		if p.Reason == s.SyncReason {
			s.SyncPasses++
		} else {
			s.SyncReason = p.Reason
			s.SyncPasses = 1
		}
	})
}

func RecordSnapshot(globalDir, repoPath string, success bool, reason string, now time.Time) error {
	return record(globalDir, repoPath, func(s *State) {
		if success {
			s.SnapshotLastSuccess = now
			s.SnapshotReason = ""
			s.SnapshotPasses = 0
			return
		}
		s.SnapshotLastFailure = now
		if reason != "" && reason == s.SnapshotReason {
			s.SnapshotPasses++
		} else {
			s.SnapshotReason = reason
			s.SnapshotPasses = 1
		}
	})
}

func record(globalDir, repoPath string, merge func(*State)) error {
	mu.Lock()
	defer mu.Unlock()
	s, _, err := loadLocked(globalDir, repoPath)
	if err != nil {
		return err
	}
	s.RepoPath = strings.TrimSpace(repoPath)
	merge(&s)
	return writeLocked(globalDir, repoPath, s)
}

func writeLocked(globalDir, repoPath string, s State) error {
	dir := filepath.Join(globalDir, config.RepoKey(repoPath))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return writeJSON(pathFor(globalDir, repoPath), s)
}

func writeJSON(dst string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

const (
	runLockName = "autosync.lock"
	runFileName = "autosync-run.json"
)

func RunLockPath(globalDir string) string { return filepath.Join(globalDir, runLockName) }

type Run struct {
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
}

func (r Run) Took() time.Duration { return r.EndedAt.Sub(r.StartedAt) }

func RecordRun(globalDir string, start, end time.Time) error {
	mu.Lock()
	defer mu.Unlock()
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		return err
	}
	return writeJSON(filepath.Join(globalDir, runFileName), Run{StartedAt: start, EndedAt: end})
}

func LastRun(globalDir string) (Run, bool, error) {
	mu.Lock()
	defer mu.Unlock()
	b, err := os.ReadFile(filepath.Join(globalDir, runFileName))
	if err != nil {
		if os.IsNotExist(err) {
			return Run{}, false, nil
		}
		return Run{}, false, err
	}
	var r Run
	if json.Unmarshal(b, &r) != nil {
		return Run{}, false, nil
	}
	return r, true, nil
}

const backoffFileName = "follow-backoff.json"

type ServerBackoff struct {
	Delay time.Duration `json:"delay"`
	Until time.Time     `json:"until"`
	Since time.Time     `json:"since"`
}

func backoffPath(globalDir string) string { return filepath.Join(globalDir, backoffFileName) }

func loadBackoffsLocked(globalDir string) (map[string]ServerBackoff, error) {
	b, err := os.ReadFile(backoffPath(globalDir))
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]ServerBackoff{}, nil
		}
		return nil, err
	}
	m := map[string]ServerBackoff{}
	if json.Unmarshal(b, &m) != nil {
		return map[string]ServerBackoff{}, nil
	}
	return m, nil
}

func RecordServerBackoff(globalDir, server string, b ServerBackoff) error {
	mu.Lock()
	defer mu.Unlock()
	m, err := loadBackoffsLocked(globalDir)
	if err != nil {
		return err
	}
	if b.Until.IsZero() {
		if _, ok := m[server]; !ok {
			return nil
		}
		delete(m, server)
	} else {
		m[server] = b
	}
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		return err
	}
	return writeJSON(backoffPath(globalDir), m)
}

func LoadServerBackoff(globalDir, server string) (ServerBackoff, bool, error) {
	mu.Lock()
	defer mu.Unlock()
	m, err := loadBackoffsLocked(globalDir)
	if err != nil {
		return ServerBackoff{}, false, err
	}
	b, ok := m[server]
	return b, ok, nil
}
