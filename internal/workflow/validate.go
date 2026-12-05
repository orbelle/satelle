package workflow

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

type SkillLookup func(name string) (Skill, bool)

type AgentLookup func(name string) bool

func (w *Workflow) Validate(skill SkillLookup, agent AgentLookup) []error {
	var errs []error
	bad := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("workflow %s: "+format, append([]any{w.Name}, args...)...))
	}
	if w.Panel != nil && strings.TrimSpace(*w.Panel) == "" {
		bad("panel is blank")
	}
	var starts, terminals []string
	for _, name := range w.stateNames() {
		st := w.States[name]
		if st.Start {
			starts = append(starts, name)
		}
		if st.Terminal {
			terminals = append(terminals, name)
		}
		if st.Terminal && st.Park {
			bad("state %q is both terminal and park", name)
		}
		if st.Start && (st.Terminal || st.Park) {
			bad("start state %q may not be terminal or park", name)
		}
		if st.Resumes && !st.Park {
			bad("state %q resumes but is not a park state", name)
		}
		if st.Phase != "" && strings.TrimSpace(st.Phase) == "" {
			bad("state %q phase is blank", name)
		}
		if st.Waits != "" {
			switch {
			case strings.TrimSpace(st.Waits) == "":
				bad("state %q waits is blank", name)
			case st.Terminal || st.Park:
				bad("state %q waits, but a terminal or park state already ends a drive", name)
			}
		}
		seenQ := map[string]bool{}
		for _, q := range st.Enqueue {
			switch {
			case strings.TrimSpace(q) == "":
				bad("state %q enqueues into an empty queue name", name)
			case seenQ[q]:
				bad("state %q enqueues into %s twice", name, q)
			}
			seenQ[q] = true
		}
		if _, ok := st.Operated(); ok && (st.Performer.Agent != "" || st.Performer.Skill != "") {
			bad("state %q performer is the operator; it takes no agent or skill", name)
		}
		if st.Edits != "" {
			switch {
			case st.Edits != EditsTree && st.Edits != EditsAttachments:
				bad("state %q edits %q is not %s or %s", name, st.Edits, EditsTree, EditsAttachments)
			case st.Agent() == nil:
				bad("state %q sets edits but has no agent performer; edits says what the state's performer may change", name)
			}
		}
		if p := st.Agent(); p != nil {
			if p.Agent == "" || !agent(p.Agent) {
				bad("state %q performer agent %q is not in the agents catalog", name, p.Agent)
			}
			if _, ok := skill(p.Skill); p.Skill == "" || !ok {
				bad("state %q performer skill %q is not in skills/", name, p.Skill)
			}
		}
	}
	if len(starts) != 1 {
		bad("needs exactly one start state, has %d %v", len(starts), starts)
	}
	if len(terminals) == 0 {
		bad("needs at least one terminal state")
	}
	for name, g := range w.Gates {
		errs = append(errs, w.validateGate(name, g, skill, agent)...)
	}
	type pair struct{ from, to string }
	seen := map[pair]bool{}
	for i, t := range w.Transitions {
		where := fmt.Sprintf("transition %d (%s -> %s)", i+1, strings.Join(t.From, ","), t.To)
		if len(t.From) == 0 {
			bad("%s has no from", where)
		}
		for _, f := range t.From {
			switch st, ok := w.States[f]; {
			case f == AnyState:
				if t.To == Prior {
					bad("%s: %q cannot return to %s (it excludes park states)", where, AnyState, Prior)
				}
			case !ok:
				bad("%s: from state %q does not exist", where, f)
			case st.Terminal:
				bad("%s: from state %q is terminal", where, f)
			case t.To == Prior && !(st.Park && st.Resumes):
				bad("%s: %s is only allowed from a resuming park state, not %q", where, Prior, f)
			}
			if seen[pair{f, t.To}] {
				bad("%s duplicates an earlier transition", where)
			}
			seen[pair{f, t.To}] = true
		}
		if _, ok := w.States[t.To]; !ok && t.To != Prior {
			bad("%s: to state %q does not exist", where, t.To)
		}
		for j, g := range t.Groups {
			if g.Mode != Sequential && g.Mode != Parallel {
				bad("%s group %d: mode %q is not %s or %s", where, j+1, g.Mode, Sequential, Parallel)
			}
			if len(g.Gates) == 0 {
				bad("%s group %d has no gates", where, j+1)
			}
			for _, name := range g.Gates {
				if _, ok := w.Gates[name]; !ok {
					bad("%s group %d: gate %q is not defined", where, j+1, name)
				}
			}
		}
	}
	for _, name := range w.stateNames() {
		errs = append(errs, w.validateHold(name)...)
	}
	if len(starts) == 1 {
		reached := w.reachable(starts[0])
		anyTerminal := false
		for _, name := range w.stateNames() {
			if !reached[name] && !w.States[name].Terminal {
				bad("state %q is not reachable from start %q", name, starts[0])
			}
			if reached[name] && w.States[name].Terminal {
				anyTerminal = true
			}
		}
		if len(terminals) > 0 && !anyTerminal {
			bad("no terminal state is reachable from start %q", starts[0])
		}
	}
	return errs
}

func (w *Workflow) SkillNames() []string {
	seen := map[string]bool{}
	add := func(name string) {
		if name != "" {
			seen[name] = true
		}
	}
	for _, st := range w.States {
		if st.Performer != nil {
			add(st.Performer.Skill)
		}
	}
	for _, g := range w.Gates {
		add(g.Skill)
		add(g.Trigger)
		for _, a := range g.After {
			add(a)
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (w *Workflow) validateHold(name string) []error {
	st := w.States[name]
	h := st.Hold
	if h == nil {
		return nil
	}
	var errs []error
	bad := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("workflow %s: state %q hold: "+format, append([]any{w.Name, name}, args...)...))
	}
	if h.Rounds < 1 {
		bad("rounds %d must be at least 1", h.Rounds)
	}
	if st.Terminal || st.Park {
		bad("a terminal or park state cannot be held")
	}
	target, ok := w.States[h.To]
	if h.To == "" || !ok || !target.Park {
		bad("to %q is not a park state", h.To)
		return errs
	}
	tr, err := w.Find(name, h.To, "")
	switch {
	case err != nil:
		bad("no transition is declared from %q to %q", name, h.To)
	case len(tr.Groups) > 0:
		bad("the transition from %q to %q carries gates; the move into a hold must be gateless", name, h.To)
	}
	return errs
}

func judgeGateProblems(g Gate, skill SkillLookup, agent AgentLookup, bad func(string, ...any)) (Skill, bool) {
	sk, ok := skill(g.Skill)
	if g.Skill == "" || !ok {
		bad("skill %q is not in skills/", g.Skill)
	}
	switch {
	case g.Agent != "" && len(g.Panel) > 0:
		bad("names both agent and panel")
	case ok && sk.IsCheck() && len(g.Judges()) > 0:
		bad("skill %q is a check; a check runs no agent", g.Skill)
	case ok && !sk.IsCheck() && len(g.Judges()) == 0:
		bad("names neither agent nor panel")
	}
	for _, a := range g.Judges() {
		if !agent(a) {
			bad("agent %q is not in the agents catalog", a)
		}
	}
	if g.Combine != "" && len(g.Panel) == 0 {
		bad("combine is only meaningful with a panel")
	}
	if len(g.Panel) > 0 && !slices.Contains([]string{CombineAll, CombineAny, CombineMost}, g.Combine) {
		bad("combine %q is not %s, %s or %s", g.Combine, CombineAll, CombineAny, CombineMost)
	}
	return sk, ok
}

func (w *Workflow) validateGate(name string, g Gate, skill SkillLookup, agent AgentLookup) []error {
	var errs []error
	bad := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("workflow %s: gate %q: "+format, append([]any{w.Name, name}, args...)...))
	}
	sk, ok := judgeGateProblems(g, skill, agent, bad)
	if g.Trigger != "" {
		if t, ok := skill(g.Trigger); !ok || !t.IsCheck() {
			bad("trigger %q is not a check skill in skills/", g.Trigger)
		}
	}
	seenAfter := map[string]bool{}
	for _, name := range g.After {
		if seenAfter[name] {
			bad("after lists %q twice", name)
			continue
		}
		seenAfter[name] = true
		if a, ok := skill(name); !ok || !a.IsCheck() {
			bad("after %q is not a check skill in skills/", name)
		}
	}
	for _, p := range g.Paths {
		if strings.TrimSpace(p) == "" {
			bad("has an empty path pattern")
		}
	}
	if g.Timeout != "" {
		d, err := g.Bound()
		switch {
		case err != nil:
			bad("timeout %q is not a duration (e.g. \"30m\")", g.Timeout)
		case d <= 0:
			bad("timeout %q must be positive", g.Timeout)
		}
		if ok && !sk.IsCheck() && g.Trigger == "" && len(g.After) == 0 {
			bad("timeout bounds check scripts; this gate runs none")
		}
	}
	if limit, set := g.DiffBound(); set {
		if limit <= 0 {
			bad("diff_max_bytes %d must be positive", limit)
		}
		if ok && sk.IsCheck() {
			bad("diff_max_bytes bounds a judge prompt's diff; skill %q is a check", g.Skill)
		}
	}
	return errs
}

func (w *Workflow) reachable(start string) map[string]bool {
	seen := map[string]bool{start: true}
	queue := []string{start}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		for _, t := range w.Transitions {
			if !slices.Contains(t.From, s) && !(slices.Contains(t.From, AnyState) && w.open(s)) {
				continue
			}
			targets := []string{t.To}
			if t.To == Prior {
				targets = w.enteredFrom(s)
			}
			for _, to := range targets {
				if _, ok := w.States[to]; ok && !seen[to] {
					seen[to] = true
					queue = append(queue, to)
				}
			}
		}
	}
	return seen
}

func (w *Workflow) enteredFrom(park string) []string {
	var out []string
	for _, t := range w.Transitions {
		if t.To != park {
			continue
		}
		for _, f := range t.From {
			if f == AnyState {
				for _, n := range w.stateNames() {
					if w.open(n) {
						out = append(out, n)
					}
				}
			} else {
				out = append(out, f)
			}
		}
	}
	return out
}
