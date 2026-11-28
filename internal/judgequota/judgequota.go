// Package judgequota remembers, per machine and repo, which judge bindings a
// harness refused for quota and until when, so their gates go straight to the
// binding's fallback until the reported reset time.
package judgequota

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// FileName is the memory's file in the per-repo runtime dir.
const FileName = "judge-quota.json"

// Path is the memory's file under the runtime dir.
func Path(runtime string) string { return filepath.Join(runtime, FileName) }

var resets = regexp.MustCompile(`(?i)resets\s+in\s+(?:(\d+)\s*d\s*)?(?:(\d+)\s*h\s*)?(?:(\d+)\s*m\s*)?(?:(\d+)\s*s)?`)

var units = []time.Duration{24 * time.Hour, time.Hour, time.Minute, time.Second}

// Parse reports whether text is a quota refusal that states a reset time
// ("... quota ... Resets in 41m25s"), and that time counted from at. A quota
// refusal with no reset time is not recognised.
func Parse(text string, at time.Time) (time.Time, bool) {
	q := strings.Index(strings.ToLower(text), "quota")
	if q < 0 {
		return time.Time{}, false
	}
	m := resets.FindStringSubmatch(text[q:])
	if m == nil {
		return time.Time{}, false
	}
	var d time.Duration
	for i, u := range units {
		if m[i+1] == "" {
			continue
		}
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return time.Time{}, false
		}
		d += time.Duration(n) * u
	}
	if d <= 0 {
		return time.Time{}, false
	}
	return at.Add(d), true
}

// Entry is one binding's remembered quota refusal.
type Entry struct {
	Binding   string    `json:"-"`
	Until     time.Time `json:"until"`
	RefusedAt time.Time `json:"refused_at"`
	Reason    string    `json:"reason,omitempty"`
}

type file struct {
	Bindings map[string]Entry `json:"bindings"`
}

// mu serialises the read-modify-write of the file within a process (panel
// members judge in parallel). A lost update across processes can only drop an
// entry, which costs one extra try of the primary.
var mu sync.Mutex

// Book is the memory kept in the file at Path.
type Book struct {
	Path string
	Now  func() time.Time
}

func (b Book) now() time.Time {
	if b.Now == nil {
		return time.Now()
	}
	return b.Now()
}

// Until reports the binding's reset time while it is still ahead.
func (b Book) Until(binding string) (time.Time, bool) {
	mu.Lock()
	defer mu.Unlock()
	e, ok := read(b.Path).Bindings[binding]
	if !ok || !b.now().Before(e.Until) {
		return time.Time{}, false
	}
	return e.Until, true
}

// Refused records the binding's refusal when reason is a quota refusal that
// states a reset time, and returns that time.
func (b Book) Refused(binding, reason string) (time.Time, bool) {
	now := b.now()
	until, ok := Parse(reason, now)
	if !ok {
		return time.Time{}, false
	}
	mu.Lock()
	defer mu.Unlock()
	f := read(b.Path)
	f.Bindings[binding] = Entry{Until: until, RefusedAt: now, Reason: reason}
	_ = write(b.Path, f)
	return until, true
}

// Answered forgets the binding: it was asked and answered.
func (b Book) Answered(binding string) {
	mu.Lock()
	defer mu.Unlock()
	f := read(b.Path)
	if _, ok := f.Bindings[binding]; !ok {
		return
	}
	delete(f.Bindings, binding)
	_ = write(b.Path, f)
}

// Load lists the entries in the file at path, by binding name. A missing or
// unreadable file holds none.
func Load(path string) []Entry {
	mu.Lock()
	defer mu.Unlock()
	f := read(path)
	var out []Entry
	for _, name := range slices.Sorted(maps.Keys(f.Bindings)) {
		e := f.Bindings[name]
		e.Binding = name
		out = append(out, e)
	}
	return out
}

func read(path string) file {
	var f file
	if raw, err := os.ReadFile(path); err != nil || json.Unmarshal(raw, &f) != nil || f.Bindings == nil {
		f = file{Bindings: map[string]Entry{}}
	}
	return f
}

func write(path string, f file) error {
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), FileName+".*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}
