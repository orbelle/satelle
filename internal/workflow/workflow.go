package workflow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

const (
	AnyState    = "*"
	Prior       = "@prior"
	Sequential  = "sequential"
	Parallel    = "parallel"
	CombineAll  = "all"
	CombineAny  = "any"
	CombineMost = "majority"
)

type Workflow struct {
	Name        string           `toml:"name"`
	Panel       *string          `toml:"panel"`
	States      map[string]State `toml:"states"`
	Gates       map[string]Gate  `toml:"gates"`
	Transitions []Transition     `toml:"transition"`
	File        string           `toml:"-"`
	Part        string           `toml:"-"`
	Source      []byte           `toml:"-"`
	Declared    []string         `toml:"-"`
}

func (w *Workflow) PanelName() string {
	if w.Panel == nil {
		return ""
	}
	return strings.TrimSpace(*w.Panel)
}

type State struct {
	Start     bool       `toml:"start"`
	Terminal  bool       `toml:"terminal"`
	Park      bool       `toml:"park"`
	Resumes   bool       `toml:"resumes"`
	Performer *Performer `toml:"performer"`
	Enqueue   []string   `toml:"enqueue"`
	Waits     string     `toml:"waits"`
	Hold      *Hold      `toml:"hold"`
	Edits     string     `toml:"edits"`
	Phase     string     `toml:"phase"`
}

const (
	EditsTree        = "tree"
	EditsAttachments = "attachments"
)

func (s State) EditScope() string {
	if s.Agent() == nil {
		return ""
	}
	if s.Edits == "" {
		return EditsTree
	}
	return s.Edits
}

type Hold struct {
	Rounds int    `toml:"rounds"`
	To     string `toml:"to"`
}

type Performer struct {
	Agent    string `toml:"agent"`
	Skill    string `toml:"skill"`
	Operator string `toml:"operator"`
}

func (s State) Operated() (string, bool) {
	if s.Performer == nil || s.Performer.Operator == "" {
		return "", false
	}
	return s.Performer.Operator, true
}

func (s State) Agent() *Performer {
	if s.Performer == nil || s.Performer.Operator != "" {
		return nil
	}
	return s.Performer
}

type Gate struct {
	Skill        string   `toml:"skill"`
	Agent        string   `toml:"agent"`
	Panel        []string `toml:"panel"`
	Combine      string   `toml:"combine"`
	Paths        []string `toml:"paths"`
	Trigger      string   `toml:"trigger"`
	Carry        bool     `toml:"carry"`
	After        []string `toml:"after"`
	Timeout      string   `toml:"timeout"`
	DiffMaxBytes *int     `toml:"diff_max_bytes"`
	Placement    string   `toml:"placement"`
}

func (g Gate) DiffBound() (int, bool) {
	if g.DiffMaxBytes == nil {
		return 0, false
	}
	return *g.DiffMaxBytes, true
}

func (g Gate) Bound() (time.Duration, error) {
	if g.Timeout == "" {
		return 0, nil
	}
	return time.ParseDuration(g.Timeout)
}

func (g Gate) Judges() []string {
	if len(g.Panel) > 0 {
		return g.Panel
	}
	if g.Agent != "" {
		return []string{g.Agent}
	}
	return nil
}

type Transition struct {
	From    []string           `toml:"from"`
	To      string             `toml:"to"`
	Groups  []Group            `toml:"groups"`
	Request *TransitionRequest `toml:"request"`
}

type TransitionRequest struct {
	Class string   `toml:"class"`
	To    []string `toml:"to"`
	Role  string   `toml:"role"`
}

type Group struct {
	Mode  string   `toml:"mode"`
	Gates []string `toml:"gates"`
}

func DecodeStrict(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return decodeStrictData(path, data, v)
}

func decodeStrictData(path string, data []byte, v any) error {
	_, err := decodeStrictMeta(path, data, v)
	return err
}

func decodeStrictMeta(path string, data []byte, v any) (toml.MetaData, error) {
	md, err := toml.Decode(string(data), v)
	if err != nil {
		return md, fmt.Errorf("%s: %w", path, err)
	}
	if un := md.Undecoded(); len(un) > 0 {
		keys := make([]string, len(un))
		for i, k := range un {
			keys[i] = k.String()
		}
		return md, fmt.Errorf("%s: unknown key %s", path, strings.Join(keys, ", "))
	}
	return md, nil
}

func Parse(path string) (*Workflow, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return ParseData(path, data)
}

func ParseData(path string, data []byte) (*Workflow, error) {
	var w Workflow
	md, err := decodeStrictMeta(path, data, &w)
	if err != nil {
		if hint := afterNotAList(path, data); hint != nil {
			return nil, hint
		}
		return nil, err
	}
	for _, k := range md.Keys() {
		if len(k) == 2 && k[0] == "states" && !slices.Contains(w.Declared, k[1]) {
			w.Declared = append(w.Declared, k[1])
		}
	}
	if w.Name == "" {
		w.Name = strings.TrimSuffix(filepath.Base(path), ".toml")
	}
	w.File = path
	for i, t := range w.Transitions {
		for j, g := range t.Groups {
			if g.Mode == "" {
				w.Transitions[i].Groups[j].Mode = Sequential
			}
		}
	}
	for name, g := range w.Gates {
		if len(g.Panel) > 0 && g.Combine == "" {
			g.Combine = CombineAll
			w.Gates[name] = g
		}
	}
	return &w, nil
}

func afterNotAList(path string, data []byte) error {
	var raw struct {
		Gates map[string]map[string]any `toml:"gates"`
	}
	if _, err := toml.Decode(string(data), &raw); err != nil {
		return nil
	}
	names := make([]string, 0, len(raw.Gates))
	for name := range raw.Gates {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		v, ok := raw.Gates[name]["after"]
		if !ok {
			continue
		}
		list, good := v.([]any)
		for _, e := range list {
			if _, isStr := e.(string); !isStr {
				good = false
			}
		}
		if good {
			continue
		}
		got, example := fmt.Sprint(v), `["<check skill>"]`
		if s, isStr := v.(string); isStr {
			got = fmt.Sprintf("the string %q", s)
			if s != "" {
				example = fmt.Sprintf("[%q]", s)
			}
		}
		return fmt.Errorf("%s: gates.%s.after must be a list of check skill names, not %s: write after = %s", path, name, got, example)
	}
	return nil
}

func Load(dir string) (map[string]*Workflow, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.toml"))
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	out := map[string]*Workflow{}
	var errs []error
	for _, p := range paths {
		w, err := Parse(p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if prev, dup := out[w.Name]; dup {
			errs = append(errs, fmt.Errorf("%s: workflow %q is also defined in %s", p, w.Name, prev.File))
			continue
		}
		out[w.Name] = w
	}
	return out, errors.Join(errs...)
}

func (w *Workflow) StartState() string {
	for _, name := range w.stateNames() {
		if w.States[name].Start {
			return name
		}
	}
	return ""
}

func (w *Workflow) stateNames() []string {
	names := make([]string, 0, len(w.States))
	for n := range w.States {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (w *Workflow) StateNames() []string {
	names := w.stateNames()
	sort.SliceStable(names, func(i, j int) bool {
		a, b := w.States[names[i]], w.States[names[j]]
		if a.Start != b.Start {
			return a.Start
		}
		if a.Terminal != b.Terminal {
			return b.Terminal
		}
		return false
	})
	return names
}

func (w *Workflow) DeclaredStates() []string {
	var out []string
	for _, n := range w.Declared {
		if _, ok := w.States[n]; ok && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	for _, n := range w.stateNames() {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func BoardOrder(flows []*Workflow) []string {
	const (
		start = iota
		middle
		terminal
	)
	class := map[string]int{}
	for _, w := range flows {
		for name, st := range w.States {
			c, seen := class[name]
			switch {
			case st.Start:
				c = start
			case st.Terminal && (!seen || c != start):
				c = terminal
			case !seen:
				c = middle
			}
			class[name] = c
		}
	}
	var out []string
	for _, pass := range []int{start, middle, terminal} {
		for _, w := range flows {
			for _, n := range w.DeclaredStates() {
				if class[n] == pass && !slices.Contains(out, n) {
					out = append(out, n)
				}
			}
		}
	}
	return out
}

func (w *Workflow) IsTerminal(s string) bool {
	st, ok := w.States[s]
	return ok && st.Terminal
}

func (w *Workflow) open(s string) bool {
	st, ok := w.States[s]
	return ok && !st.Terminal && !st.Park
}

func MatchTransition(n int, edge func(i int) (from []string, to string), open func(state string) bool, from, to, prior string) int {
	wild := -1
	for i := range n {
		froms, target := edge(i)
		if target == Prior {
			target = prior
		}
		if target != to {
			continue
		}
		if slices.Contains(froms, from) {
			return i
		}
		if wild < 0 && slices.Contains(froms, AnyState) && open(from) {
			wild = i
		}
	}
	return wild
}

func (w *Workflow) Find(from, to, prior string) (*Transition, error) {
	i := MatchTransition(len(w.Transitions), func(i int) ([]string, string) { return w.Transitions[i].From, w.Transitions[i].To }, w.open, from, to, prior)
	if i < 0 {
		return nil, fmt.Errorf("workflow %s: no transition from %q to %q", w.Name, from, to)
	}
	return &w.Transitions[i], nil
}

func (w *Workflow) Targets(from, prior string) []string {
	var out []string
	for _, t := range w.Transitions {
		if !slices.Contains(t.From, from) && !(slices.Contains(t.From, AnyState) && w.open(from)) {
			continue
		}
		to := t.To
		if to == Prior {
			to = prior
		}
		if to != "" && !slices.Contains(out, to) {
			out = append(out, to)
		}
	}
	return out
}
