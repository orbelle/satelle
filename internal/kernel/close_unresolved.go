package kernel

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

type ClosedUnresolved struct {
	TransitionResult
	Workflow   string
	Definition string
}

func UnresolvedSession(session string) error {
	if session != "" {
		return fmt.Errorf("a person moves an item whose workflow does not resolve: an agent session (%s) may not; run it from your own terminal with no session named (SATELLE_SESSION unset, no --session)", session)
	}
	return nil
}

func (k *Kernel) CloseUnresolved(id, to, reason, actor, session string) (ClosedUnresolved, error) {
	it, events, err := k.load(id)
	if err != nil {
		return ClosedUnresolved{}, err
	}
	res := ClosedUnresolved{TransitionResult: TransitionResult{Item: it, From: it.Status, To: to}, Workflow: it.Workflow}
	if err := k.refuseMoved(id, events); err != nil {
		return res, err
	}
	if err := UnresolvedSession(session); err != nil {
		return res, err
	}
	if w, err := k.ItemWorkflow(it); err == nil {
		return res, fmt.Errorf("workflow %s of %s resolves; move %s with --status alone, through its transitions and gates", reporeg.Literal(w.Name), id, id)
	}
	if strings.TrimSpace(reason) == "" {
		return res, fmt.Errorf("a reason is required: say with --reason <text> why %s closes while its workflow %s does not resolve", id, reporeg.Literal(it.Workflow))
	}
	if err := holdError(it, HoldTransition, events); err != nil {
		return res, err
	}
	if seats := item.FoldSeats(events); len(seats) > 0 {
		var fixes []string
		for _, s := range seats {
			fixes = append(fixes, fmt.Sprintf("satelle %s release %s --session %s", it.Kind, id, s.Session))
		}
		return res, fmt.Errorf("%s holds a seat, so a person may not close it under its gone workflow; release each seat first (%s), or run satelle doctor --resolve for a seat whose session is gone; nothing moved", id, strings.Join(fixes, "; "))
	}
	w, commit, err := LastCommittedWorkflow(filepath.Dir(k.Root), it.Workflow)
	if err != nil {
		return res, fmt.Errorf("no committed definition of workflow %s can be read on HEAD's history (%v): no terminal state found; nothing moved", reporeg.Literal(it.Workflow), err)
	}
	at := shortOID(commit)
	if w.Part != "" && w.Part != it.Target() {
		return res, fmt.Errorf("workflow %s as last committed at %s serves repository %s, not %s; nothing moved", reporeg.Literal(it.Workflow), at, reporeg.Literal(w.Part), reporeg.Literal(it.Target()))
	}
	var terminals []string
	for name, st := range w.States {
		if st.Terminal {
			terminals = append(terminals, name)
		}
	}
	sort.Strings(terminals)
	listed := "none"
	if len(terminals) > 0 {
		listed = strings.Join(terminals, ", ")
	}
	if w.IsTerminal(it.Status) {
		return res, fmt.Errorf("%s is already in %s, a terminal state of workflow %s as last committed at %s; nothing moved", id, it.Status, reporeg.Literal(it.Workflow), at)
	}
	if !w.IsTerminal(to) {
		return res, fmt.Errorf("state %s is not a terminal state of workflow %s as last committed at %s; its terminal states: %s; nothing moved", to, reporeg.Literal(it.Workflow), at, listed)
	}
	move := item.Move{From: it.Status, To: to, Terminal: true, Reason: reason, Definition: commit}
	if _, err := k.appendAfter(id, item.KindTransitioned, actor, events[len(events)-1].Hash, move); err != nil {
		return res, err
	}
	res.Moved = true
	res.Definition = commit
	if k.Progress != nil {
		k.Progress(id)
	}
	if res.Item, err = k.Get(id); err != nil {
		return res, err
	}
	return res, nil
}
