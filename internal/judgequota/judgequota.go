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

const FileName = "judge-quota.json"

func Path(runtime string) string { return filepath.Join(runtime, FileName) }

var resets = regexp.MustCompile(`(?i)resets\s+in\s+(?:(\d+)\s*d\s*)?(?:(\d+)\s*h\s*)?(?:(\d+)\s*m\s*)?(?:(\d+)\s*s)?`)

var units = []time.Duration{24 * time.Hour, time.Hour, time.Minute, time.Second}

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

type Entry struct {
	Binding   string    `json:"-"`
	Until     time.Time `json:"until"`
	RefusedAt time.Time `json:"refused_at"`
	Reason    string    `json:"reason,omitempty"`
}

type file struct {
	Bindings map[string]Entry `json:"bindings"`
}

var mu sync.Mutex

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

func (b Book) Until(binding string) (time.Time, bool) {
	mu.Lock()
	defer mu.Unlock()
	e, ok := read(b.Path).Bindings[binding]
	if !ok || !b.now().Before(e.Until) {
		return time.Time{}, false
	}
	return e.Until, true
}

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
