package mirror

import (
	"encoding/json"
	"net/http"
	"slices"
	"time"
)

type projectSlot struct {
	running bool
	pending []*applyJob
}

type applyJob struct {
	snap     Snapshot
	prep     prepared
	full     bool
	kinds    []string
	loopback bool
	seq      uint64
	queued   time.Time
	tm       *ingestTiming
	done     chan applyOutcome
}

type applyOutcome struct {
	code int
	msg  string
	body map[string]any
}

func (o applyOutcome) write(w http.ResponseWriter) {
	if o.code != http.StatusOK {
		http.Error(w, o.msg, o.code)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(o.body)
}

func (j *applyJob) coveredBy(newer *applyJob) bool {
	if !newer.full {
		return false
	}
	for _, k := range j.kinds {
		if !slices.Contains(newer.kinds, k) {
			return false
		}
	}
	return true
}

func (h *IngestHandler) enqueue(j *applyJob) {
	key := j.snap.RepoKey
	h.mu.Lock()
	if h.slots == nil {
		h.slots = map[string]*projectSlot{}
	}
	slot := h.slots[key]
	if slot == nil {
		slot = &projectSlot{}
		h.slots[key] = slot
	}
	if j.full {
		kept := slot.pending[:0]
		for _, p := range slot.pending {
			if p.full && p.coveredBy(j) {
				j.tm.coalesced += 1 + p.tm.coalesced
				p.done <- applyOutcome{code: http.StatusOK, body: map[string]any{"ok": true, "superseded": true}}
				continue
			}
			kept = append(kept, p)
		}
		clear(slot.pending[len(kept):])
		slot.pending = kept
	}
	h.seq++
	j.seq = h.seq
	j.queued = time.Now()
	slot.pending = append(slot.pending, j)
	start := !slot.running
	slot.running = true
	h.mu.Unlock()
	if h.onEnqueue != nil {
		h.onEnqueue(j)
	}
	if start {
		go h.drain(key)
	}
}

func (h *IngestHandler) drain(key string) {
	for {
		h.mu.Lock()
		slot := h.slots[key]
		if len(slot.pending) == 0 {
			delete(h.slots, key)
			h.mu.Unlock()
			return
		}
		j := slot.pending[0]
		slot.pending[0] = nil
		slot.pending = slot.pending[1:]
		h.mu.Unlock()
		out := h.runJob(j)
		if j.tm.err != "" {
			j.tm.replaced = h.replacedBy(j)
		}
		h.logIngest(j.tm)
		j.done <- out
	}
}

func (h *IngestHandler) replacedBy(j *applyJob) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	slot := h.slots[j.snap.RepoKey]
	if slot == nil {
		return false
	}
	return slices.ContainsFunc(slot.pending, func(p *applyJob) bool { return j.coveredBy(p) })
}

func (h *IngestHandler) idle() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.slots) == 0
}
