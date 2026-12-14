package kernel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/cache"
	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/workflow"
)

const (
	KindPerformerRun = item.KindPerformerRun
	KindTaskRun      = "task.run"
)

const ExecutionKind = "execution"

var seatLocations = []string{LocationLocal, LocationRemote, LocationCloud}

func (k *Kernel) append(id, kind, actor string, payload any) (ledger.Event, error) {
	e, err := k.Ledger.Append(id, kind, actor, payload)
	if err != nil {
		return e, err
	}
	return e, k.Cache.SyncItem(k.Ledger, id)
}

func (k *Kernel) appendAfter(id, kind, actor, prev string, payload any) (ledger.Event, error) {
	e, err := k.Ledger.NewEvent(id, kind, actor, payload, prev)
	if err != nil {
		return e, err
	}
	if err := k.Ledger.AppendRaw(e); err != nil {
		return e, err
	}
	return e, k.Cache.SyncItem(k.Ledger, id)
}

func (k *Kernel) workflowOf(it item.Item) (*workflow.Workflow, error) {
	return k.ItemWorkflow(it)
}

func (k *Kernel) Get(id string) (item.Item, error) {
	it, _, err := k.load(id)
	return it, err
}

func (k *Kernel) load(id string) (item.Item, []ledger.Event, error) {
	if !ledger.ValidItem(id) {
		return item.Item{}, nil, fmt.Errorf("invalid item id %q", id)
	}
	events, err := k.Ledger.Read(id)
	if err != nil {
		return item.Item{}, nil, err
	}
	if len(events) == 0 {
		return item.Item{}, nil, fmt.Errorf("item %s does not exist", id)
	}
	it, err := item.Fold(events)
	if err == nil {
		k.overlayQueue(&it)
		it.ResolveWith(k.Repos)
	}
	return it, events, err
}

func (k *Kernel) List(q cache.Query) ([]item.Item, error) {
	if err := k.Cache.Sync(k.Ledger); err != nil {
		return nil, err
	}
	items, err := k.Cache.Items(q)
	if err != nil {
		return nil, err
	}
	for i := range items {
		k.overlayQueue(&items[i])
		items[i].ResolveWith(k.Repos)
	}
	return items, nil
}

func (k *Kernel) CachedItem(id string) (item.Item, bool, error) {
	it, ok, err := k.Cache.Item(id)
	if err != nil || !ok {
		return it, ok, err
	}
	k.overlayQueue(&it)
	it.ResolveWith(k.Repos)
	return it, true, nil
}

func (k *Kernel) WorkflowFor(it item.Item) (workflow, start string, err error) {
	return k.Resolver().WorkflowFor(it)
}

func (r Resolver) WorkflowFor(it item.Item) (workflow, start string, err error) {
	it = r.Item(it)
	if t := it.Target(); !r.Repos.Registers(t) {
		return "", "", &RepoUnregistered{Item: it.ID, Kind: it.Kind, Repo: t, Registered: r.Repos.TargetsText()}
	}
	if err := r.Refusal(it); err != nil {
		return "", "", err
	}
	part := r.partName(it)
	name := it.Workflow
	if name == "" {
		name = part
	}
	if name == "" {
		name = r.Rules.Select(it)
	}
	w, ok := r.Workflows[name]
	if !ok {
		return "", "", fmt.Errorf("workflow %q does not exist", name)
	}
	if err := r.Serves(w, it); err != nil {
		return "", "", err
	}
	if it.Workflow != "" && part != "" && name != part {
		return "", "", &PartPlacementOverride{Repo: it.Target(), Workflow: name, PartWorkflow: part}
	}
	return name, w.StartState(), nil
}

func (r Resolver) Reselection(it item.Item, events []ledger.Event) (workflow, land string, err error) {
	draft := it
	draft.Workflow = ""
	name, start, err := r.WorkflowFor(draft)
	if err != nil {
		return "", "", err
	}
	mv := item.FindMoved(events)
	for i, e := range events {
		if i < mv.At {
			continue
		}
		switch e.Kind {
		case gate.KindRun:
			return name, "", fmt.Errorf("%w: %s has a gate run under workflow %s", ErrKeepsWorkflow, it.ID, it.Workflow)
		case item.KindTransitioned:
			if i == mv.Placed {
				continue
			}
			var m item.Move
			if err := e.Decode(&m); err != nil {
				return name, "", err
			}
			if m.From != "" {
				return name, "", fmt.Errorf("%w: %s was moved by workflow %s (%s -> %s)", ErrKeepsWorkflow, it.ID, it.Workflow, m.From, m.To)
			}
		}
	}
	land = start
	if _, ok := r.Workflows[name].States[mv.State]; ok && mv.At >= 0 {
		land = mv.State
	}
	return name, land, nil
}

func (k *Kernel) Create(f item.Fields, actor string) (item.Item, error) {
	return k.create(f, actor, "")
}

func (k *Kernel) create(f item.Fields, actor, id string) (item.Item, error) {
	var draft item.Item
	f.Apply(&draft)
	if strings.TrimSpace(draft.Kind) == "" || strings.TrimSpace(draft.Title) == "" {
		return draft, errors.New("an item needs a kind and a title")
	}
	if f.Status != nil {
		return draft, errors.New("status is not set at create; an item starts in its workflow's start state")
	}
	if draft.Parent != "" {
		if _, err := k.Get(draft.Parent); err != nil {
			return draft, fmt.Errorf("parent: %w", err)
		}
	}
	if err := k.checkTrigger(draft.Kind, f.Trigger); err != nil {
		return draft, err
	}
	if f.Repo != nil {
		if err := k.checkRepo(*f.Repo); err != nil {
			return draft, err
		}
	}
	name, start, err := k.WorkflowFor(draft)
	if err != nil {
		return draft, err
	}
	f.Workflow, f.Status = &name, &start
	if f.Base == nil {
		if f.Base, err = k.itemBase(fieldsTarget(f)); err != nil {
			return draft, err
		}
	}
	prefix := k.Settings.Prefix(draft.Kind)
	if !ledger.ValidItem(prefix + "_x") {
		return draft, fmt.Errorf("id prefix %q for kind %q is not usable in an id", prefix, draft.Kind)
	}
	if id != "" {
		if _, err := k.appendAfter(id, item.KindCreated, actor, "", f); err != nil {
			var stale *ledger.StaleTail
			if errors.As(err, &stale) {
				return draft, fmt.Errorf("item %s already exists: %w", id, err)
			}
			return draft, err
		}
		return k.Get(id)
	}
	for {
		id := item.NewID(prefix)
		if n, _ := k.Ledger.Size(id); n > 0 {
			continue
		}
		if _, err := k.append(id, item.KindCreated, actor, f); err != nil {
			return draft, err
		}
		return k.Get(id)
	}
}

var ErrKeepsWorkflow = errors.New("its workflow has moved or judged it")

func (k *Kernel) Reselect(id, want, actor string) (item.Item, []string, error) {
	it, events, err := k.load(id)
	if err != nil {
		return it, nil, err
	}
	if err := k.refuseMoved(id, events); err != nil {
		return it, nil, err
	}
	w, ok := k.Workflows[want]
	if !ok {
		return it, nil, fmt.Errorf("workflow %s does not exist", want)
	}
	if it.Workflow == want {
		return it, nil, fmt.Errorf("%s is already under workflow %s", id, want)
	}
	name, land, err := k.Resolver().Reselection(it, events)
	if name == "" {
		return it, nil, err
	}
	if name != want {
		return it, nil, fmt.Errorf("the repo's rules select %s for %s, not %s", name, id, want)
	}
	if err != nil {
		return it, nil, err
	}
	f, m := item.Placement(want, it.Status, land, w.States[land].Terminal)
	e1, err := k.appendAfter(id, item.KindUpdated, actor, events[len(events)-1].Hash, f)
	if err != nil {
		return it, nil, err
	}
	if _, err := k.appendAfter(id, item.KindTransitioned, actor, e1.Hash, m); err != nil {
		return it, nil, err
	}
	var released []string
	var releaseErr error
	if w.States[land].Terminal {
		if released, releaseErr = k.releaseSeats(id, actor); releaseErr != nil {
			releaseErr = fmt.Errorf("%s moved to workflow %s at %s, but %w", id, want, land, releaseErr)
		}
	}
	moved, err := k.Get(id)
	if err != nil {
		return moved, released, errors.Join(releaseErr, err)
	}
	return moved, released, releaseErr
}

func (k *Kernel) Update(id string, f item.Fields, actor string) (item.Item, error) {
	it, events, err := k.load(id)
	if err != nil {
		return it, err
	}
	if err := k.refuseMoved(id, events); err != nil {
		return it, err
	}
	if f.Status != nil {
		return it, errors.New("status changes only by a transition")
	}
	if f.Owner != nil {
		return it, errors.New("the owner changes only by satelle story set <id> --owner <identity>, a person's verb")
	}
	if f.Workflow != nil && *f.Workflow != it.Workflow {
		return it, errors.New("an item keeps the workflow it was created under")
	}
	if def := k.queueFiles[id]; def != nil && (f.Title != nil || f.Inputs != nil || f.Trigger != nil) {
		return it, fmt.Errorf("queue %s is defined by %s: edit its title, filter and trigger there", id, k.RelPath(def.File))
	}
	if f.Trigger != nil {
		if err := k.checkTrigger(it.Kind, f.Trigger); err != nil {
			return it, err
		}
	}
	if f.Parent != nil && *f.Parent != "" {
		if *f.Parent == id {
			return it, errors.New("an item cannot be its own parent")
		}
		if _, err := k.Get(*f.Parent); err != nil {
			return it, fmt.Errorf("parent: %w", err)
		}
	}
	var placeAs, placeAt string
	if f.Repo != nil {
		if err := k.checkRepoChange(it, events, *f.Repo); err != nil {
			return it, err
		}
		if k.needsRepo(it, events) {
			moved := it
			moved.Repo = *f.Repo
			placeAs, placeAt, err = k.Resolver().Reselection(moved, events)
			if errors.Is(err, ErrKeepsWorkflow) && it.Workflow != "" {
				placeAs, err = "", nil
			}
			if err != nil {
				return it, err
			}
		}
		if item.HeldSeatSinceMoved(events) {
			f.Repo = nil
		} else if *f.Repo != it.Target() && f.Base == nil {
			if f.Base, err = k.itemBase(*f.Repo); err != nil {
				return it, err
			}
			if f.Base == nil {
				f.Base = new(string)
			}
		}
		if f == (item.Fields{}) {
			return it, nil
		}
	}
	e, err := k.append(id, item.KindUpdated, actor, f)
	if err != nil {
		return it, err
	}
	if placeAs != "" {
		w, ok := k.Workflows[placeAs]
		pf, m := item.Placement(placeAs, it.Status, placeAt, ok && w.States[placeAt].Terminal)
		e1, err := k.appendAfter(id, item.KindUpdated, item.PlacementActor, e.Hash, pf)
		if err != nil {
			return it, err
		}
		if _, err := k.appendAfter(id, item.KindTransitioned, item.PlacementActor, e1.Hash, m); err != nil {
			return it, err
		}
	}
	return k.Get(id)
}

type TransitionResult struct {
	Item         item.Item
	From         string
	To           string
	Moved        bool
	Gates        []gate.Result
	Queued       []QueueOutcome `json:",omitempty"`
	Released     []string       `json:",omitempty"`
	ReleasedGone []string       `json:",omitempty"`
	Held         *item.Hold     `json:",omitempty"`
	Request      *item.Request  `json:",omitempty"`
}

func (r TransitionResult) Rejects() []gate.Result {
	var out []gate.Result
	for _, g := range r.Gates {
		if g.Result == gate.Reject {
			out = append(out, g)
		}
	}
	return out
}

func (r TransitionResult) Errors() []gate.Result {
	var out []gate.Result
	for _, g := range r.Gates {
		if g.Result == gate.Error {
			out = append(out, g)
		}
	}
	return out
}

func (k *Kernel) Transition(ctx context.Context, id, to, actor string) (TransitionResult, error) {
	return k.transitionAs(ctx, id, to, actor, "", nil)
}

func (k *Kernel) TransitionAs(ctx context.Context, id, to, actor, session string) (TransitionResult, error) {
	return k.transitionAs(ctx, id, to, actor, session, nil)
}

func (k *Kernel) TransitionPrefer(ctx context.Context, id, to, actor, session string, prefer map[string]string) (TransitionResult, error) {
	return k.transitionWith(ctx, id, to, actor, session, nil, nil, prefer)
}

func (k *Kernel) transition(ctx context.Context, id, to, actor string, hold *item.Hold) (TransitionResult, error) {
	return k.transitionAs(ctx, id, to, actor, "", hold)
}

func (k *Kernel) transitionAs(ctx context.Context, id, to, actor, session string, hold *item.Hold) (TransitionResult, error) {
	return k.transitionWith(ctx, id, to, actor, session, hold, nil, nil)
}

func (k *Kernel) transitionWith(ctx context.Context, id, to, actor, session string, hold *item.Hold, bv *policyView, prefer map[string]string) (TransitionResult, error) {
	it, events, err := k.load(id)
	if err != nil {
		return TransitionResult{}, err
	}
	if err := k.refuseMoved(id, events); err != nil {
		return TransitionResult{Item: it, From: it.Status, To: to}, err
	}
	res := TransitionResult{Item: it, From: it.Status, To: to}
	if hold == nil {
		if err := holdError(it, HoldTransition, events); err != nil {
			return res, err
		}
	}
	if bv == nil {
		view, dropBase, err := k.gateView(it, to)
		if err != nil {
			return res, err
		}
		defer dropBase()
		bv = &view
	}
	kv := bv.kv
	w, err := kv.workflowOf(it)
	if err != nil {
		return res, err
	}
	tr, err := w.Find(it.Status, to, item.PriorStatus(events))
	if err != nil {
		return res, err
	}
	if typ, ok := w.States[it.Status].Operated(); ok && !operatorRecorded(item.SinceEntered(events), typ) {
		return res, &OperatorRecordError{Item: id, Kind: it.Kind, State: it.Status, Type: typ}
	}
	if err := preferProblem(kv.ReviewFor(it), it, tr, prefer); err != nil {
		return res, err
	}
	var accepted *item.Request
	if hold == nil && tr.Request != nil {
		opened, acc, err := kv.gateRequest(ctx, it, events, tr, to, session, actor)
		if err != nil {
			return res, err
		}
		if opened != nil {
			res.Request = opened
			return res, nil
		}
		accepted = acc
	}
	var queues []string
	for _, name := range w.States[to].Enqueue {
		q, _ := k.ResolveQueue(name)
		if _, err := k.openQueue(q); err != nil {
			return res, fmt.Errorf("state %q of workflow %s enqueues into %s: %w", to, w.Name, name, err)
		}
		queues = append(queues, q)
	}
	view := events
	gone := kv.goneCandidates(it, events, w, tr, session)
	if len(gone) > 0 {
		if v := seatView(id, events, gone); kv.anchored(it, v) {
			view = v
		} else {
			gone = nil
		}
	}
	run, sp, done, err := kv.gateRun(it, events, view, w, tr, it.Status, to)
	if err != nil {
		return res, err
	}
	defer done()
	run.SubstrateFrom, run.Substrate, run.Policy = bv.from, k.SubstrateDir(), kv.substrate
	run.Prefer = prefer
	rec := &recorder{k: k, id: id, actor: actor, key: gate.TransitionKey(it.Status, to), at: item.NewID("att"), head: events[len(events)-1].Hash}
	run.Started, run.Finished = rec.start, rec.finish
	run.Tags = func() ([]string, error) {
		cur, err := k.Get(id)
		return cur.Tags, err
	}
	results, pass := run.Execute(ctx)
	res.Gates = results
	if err := rec.failed(); err != nil {
		return res, err
	}
	if !pass {
		if hold != nil {
			return res, nil
		}
		return k.holdIfCapped(ctx, res, w, actor, bv)
	}
	if !judgedAccept(results) {
		gone = nil
	}
	var frozen *item.Span
	if w.States[to].Terminal && sp.git != nil {
		if frozen, err = kv.frozenSpan(it, w, sp, append(run.Prior, results...)); err != nil {
			return res, err
		}
	}
	if perfRun := kv.sessionPerformerRun(it, events, w, to, actor, hold); perfRun != nil {
		if _, err := k.append(id, KindPerformerRun, actor, *perfRun); err != nil {
			return res, err
		}
	}
	if hold == nil {
		chain, err := k.Ledger.Read(id)
		if err != nil {
			return res, err
		}
		if err := holdError(it, HoldTransition, chain); err != nil {
			return res, err
		}
		if accepted != nil {
			if err := k.confirmAccepted(it, to, *accepted, chain, session, actor); err != nil {
				return res, err
			}
		}
	}
	if _, err := k.append(id, item.KindTransitioned, actor, item.Move{From: it.Status, To: to, Terminal: w.States[to].Terminal, Hold: hold, Change: frozen}); err != nil {
		return res, err
	}
	res.Moved = true
	var releaseErr error
	if len(gone) > 0 {
		var err error
		if res.ReleasedGone, err = k.releaseGone(id, gone, actor); err != nil {
			releaseErr = fmt.Errorf("%s moved to %s, but %w", id, to, err)
		}
	}
	if w.States[to].Terminal {
		var err error
		if res.Released, err = k.releaseSeats(id, actor); err != nil {
			releaseErr = errors.Join(releaseErr, fmt.Errorf("%s moved to %s, but %w", id, to, err))
		}
	}
	if k.Progress != nil {
		k.Progress(id)
	}
	if res.Item, err = k.Get(id); err != nil {
		return res, errors.Join(releaseErr, err)
	}
	cause := item.StateCause(w.Name, it.Status, to)
	for _, q := range queues {
		out, err := k.Enqueue(q, []string{id}, cause, actor)
		if err != nil {
			return res, errors.Join(releaseErr, fmt.Errorf("%s moved to %s, but enqueueing it into %s failed (add it with satelle queue add %s %s): %w", id, to, q, q, id, err))
		}
		res.Queued = append(res.Queued, out)
	}
	return res, releaseErr
}

func (k *Kernel) releaseSeats(id, actor string) ([]string, error) {
	events, err := k.Ledger.Read(id)
	if err != nil {
		return nil, fmt.Errorf("reading its seats failed (satelle doctor --resolve releases them): %w", err)
	}
	var released []string
	for _, s := range item.FoldSeats(events) {
		if err := k.Release(id, s.Session, actor); err != nil {
			return released, fmt.Errorf("releasing the seat of session %s failed (satelle doctor --resolve releases it): %w", s.Session, err)
		}
		released = append(released, s.Session)
	}
	return released, nil
}

func (k *Kernel) coverage(it item.Item, events []ledger.Event, sp span, paths []string) (coverage, change string, err error) {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00", it.Body, strings.Join(it.Criteria, "\x1f"))
	for _, a := range item.FoldAttachments(events) {
		fmt.Fprintf(h, "%s=%s\x00", a.Name, a.SHA256)
	}
	d, err := k.diffSpan(sp, paths)
	if err != nil {
		return "", "", err
	}
	h.Write([]byte(d))
	return sourcedCoverage(hex.EncodeToString(h.Sum(nil)), partSource(k.PartSources, it.Target())), changeHash(d), nil
}

func changeHash(diff string) string {
	s := sha256.Sum256([]byte(diff))
	return hex.EncodeToString(s[:])
}

func (k *Kernel) Attach(id, name string, data []byte, mediaType, actor string) (item.Attachment, error) {
	return k.attach(id, item.Attachment{Name: name, MediaType: mediaType}, data, actor)
}

func (k *Kernel) attach(id string, a item.Attachment, data []byte, actor string) (item.Attachment, error) {
	if _, err := k.Get(id); err != nil {
		return item.Attachment{}, err
	}
	if strings.TrimSpace(a.Name) == "" {
		return item.Attachment{}, errors.New("an attachment needs a name")
	}
	if a.MediaType == "" {
		a.MediaType = "application/octet-stream"
	}
	sha, err := k.Ledger.PutBlob(data)
	if err != nil {
		return item.Attachment{}, err
	}
	a.Item, a.At, a.Actor = "", time.Time{}, ""
	a.SHA256, a.Size = sha, int64(len(data))
	e, err := k.append(id, item.KindAttachmentAdd, actor, a)
	a.Item, a.At, a.Actor = id, e.At, actor
	return a, err
}

func (k *Kernel) Seat(id, session, location, baseRef, actor string) (item.Seat, error) {
	s := item.Seat{Session: session, Location: location}
	it, events, err := k.load(id)
	if err != nil {
		return item.Seat{}, err
	}
	if err := k.CheckTarget(it); err != nil {
		return item.Seat{}, err
	}
	if err := k.SeatOwner(it); err != nil {
		return item.Seat{}, err
	}
	wt, err := k.worktreeFor(it)
	if err != nil {
		dir, absent := k.absentCheckout(it, location)
		if !absent {
			return item.Seat{}, err
		}
		if baseRef != "" {
			return item.Seat{}, fmt.Errorf("item %s targets repo %s, whose checkout %s does not exist yet; seat it without --base, then satelle repo provision %s",
				it.ID, reporeg.Literal(it.Target()), reporeg.PathLiteral(dir), reporeg.Literal(it.Target()))
		}
		s.Checkout = dir
		return k.bindSeat(id, s, actor)
	}
	if wt.target != reporeg.Self {
		w, linked, err := k.seatedWorktree(it.ID, wt, location)
		if err != nil {
			return item.Seat{}, err
		}
		if linked {
			wt, s.Location = w, LocationLocal+w.dir
		}
	}
	if baseRef != "" {
		base, err := k.seatBase(wt, baseRef)
		if err != nil {
			return item.Seat{}, err
		}
		s.Base, s.BaseRef = base, baseRef
	} else if prior, priorRef := releasedSeatBase(events); prior != "" {
		s.Base, s.BaseRef = prior, priorRef
	} else if wt.git != nil {
		s.Base, _ = wt.git.Head()
	}
	if wt.target != reporeg.Self {
		s.Checkout = wt.dir
	}
	return k.bindSeat(id, s, actor)
}

func (k *Kernel) RecordProvisionedBase(target, ref, actor string) ([]item.Seat, []*OwnerRefused, error) {
	if target == "" || target == reporeg.Self {
		return nil, nil, errors.New("only a registered target's seats take a provisioned base")
	}
	wt, err := k.worktreeNamed(target)
	if err != nil {
		return nil, nil, err
	}
	commit, err := k.seatBase(wt, ref)
	if err != nil {
		return nil, nil, err
	}
	all, err := k.Cache.Seats("", "")
	if err != nil {
		return nil, nil, err
	}
	var ids []string
	for _, s := range all {
		if s.Base == "" && s.Machine == k.Machine && !slices.Contains(ids, s.Item) {
			ids = append(ids, s.Item)
		}
	}
	var out []item.Seat
	var refused []*OwnerRefused
	for _, id := range ids {
		it, events, err := k.load(id)
		if err != nil {
			return out, refused, err
		}
		if it.Target() != target {
			continue
		}
		if prior, _ := k.base(it, events); prior != "" {
			continue
		}
		for _, s := range item.FoldSeats(events) {
			if s.Base != "" || s.Checkout != wt.dir || s.Machine != k.Machine {
				continue
			}
			bound, err := k.bindSeat(id, item.Seat{Session: s.Session, Location: s.Location, Checkout: s.Checkout, Base: commit, BaseRef: ref}, actor)
			var ownerErr *OwnerRefused
			if errors.As(err, &ownerErr) {
				ownerErr.Session = s.Session
				refused = append(refused, ownerErr)
				continue
			}
			if err != nil {
				return out, refused, err
			}
			out = append(out, bound)
		}
	}
	return out, refused, nil
}

func (k *Kernel) bindSeat(id string, s item.Seat, actor string) (item.Seat, error) {
	session, location := s.Session, s.Location
	it, err := k.Get(id)
	if err != nil {
		return item.Seat{}, err
	}
	if err := k.CheckTarget(it); err != nil {
		return item.Seat{}, err
	}
	if err := k.SeatOwner(it); err != nil {
		return item.Seat{}, err
	}
	if session == "" {
		return item.Seat{}, errors.New("a seat needs a session")
	}
	known := false
	for _, p := range seatLocations {
		known = known || (strings.HasPrefix(location, p) && len(location) > len(p))
	}
	if !known {
		return item.Seat{}, fmt.Errorf("location %q is not one of %s<where>", location, strings.Join(seatLocations, "<where>, "))
	}
	w, err := k.workflowOf(it)
	if err != nil {
		return item.Seat{}, err
	}
	if w.States[it.Status].Terminal {
		return item.Seat{}, fmt.Errorf("item %s is in terminal state %q", id, it.Status)
	}
	s.Machine, s.Host = k.Machine, k.Host
	if k.User != nil {
		s.User = k.User()
	}
	e, err := k.append(id, item.KindSeatBound, actor, s)
	s.Item, s.BoundAt = id, e.At
	return s, err
}

func (k *Kernel) Release(id, session, actor string) error {
	released, err := k.releaseWithReason(id, session, "", actor, time.Time{})
	if err != nil || released {
		return err
	}
	return fmt.Errorf("session %q holds no seat on %s", session, id)
}

func (k *Kernel) releaseWithReason(id, session, reason, actor string, boundAt time.Time) (bool, error) {
	_, events, err := k.load(id)
	if err != nil {
		return false, err
	}
	for _, s := range item.FoldSeats(events) {
		if s.Session != session {
			continue
		}
		if !boundAt.IsZero() && !s.BoundAt.Equal(boundAt) {
			return false, nil
		}
		_, err := k.append(id, item.KindSeatReleased, actor, item.SeatRelease{Session: session, Reason: reason})
		return err == nil, err
	}
	return false, nil
}

type PerformerRun struct {
	State      string `json:"state"`
	Binding    string `json:"binding"`
	Skill      string `json:"skill"`
	Model      string `json:"model,omitempty"`
	ModelID    string `json:"model_id,omitempty"`
	Command    string `json:"command,omitempty"`
	Harness    string `json:"harness,omitempty"`
	TokensIn   int    `json:"tokens_in"`
	TokensOut  int    `json:"tokens_out"`
	DurationMS int64  `json:"duration_ms"`
	Output     string `json:"output,omitempty"`
	Error      string `json:"error,omitempty"`
	Location   string `json:"location,omitempty"`
}

func UnavailableModel(harness string) string {
	harness = strings.TrimSpace(harness)
	if harness == "" {
		harness = UnknownModel
	}
	return fmt.Sprintf("unavailable (%s)", harness)
}

func (k *Kernel) sessionPerformerRun(it item.Item, events []ledger.Event, w *workflow.Workflow, to, actor string, hold *item.Hold) *PerformerRun {
	if hold != nil || w.States[to].Park || actor == "" {
		return nil
	}
	perf := w.States[it.Status].Agent()
	if perf == nil {
		return nil
	}
	b, ok := k.AgentsFor(w)[perf.Agent]
	if !ok || !agent.IsSession(b) {
		return nil
	}
	if !slices.ContainsFunc(item.FoldSeats(events), func(s item.Seat) bool { return s.Session == actor }) {
		return nil
	}
	var harness, model string
	if k.SessionMeta != nil {
		harness, model = k.SessionMeta(actor)
	}
	harness = strings.TrimSpace(harness)
	if harness == "" {
		harness = UnknownModel
	}
	model = strings.TrimSpace(model)
	var modelID string
	if model == "" {
		model = UnavailableModel(harness)
	} else {
		modelID = k.modelID(model)
	}
	return &PerformerRun{
		State:   it.Status,
		Binding: b.Name,
		Skill:   perf.Skill,
		Command: agent.PresetSession,
		Harness: harness,
		Model:   model,
		ModelID: modelID,
	}
}

func (k *Kernel) Perform(ctx context.Context, id, actor string) (agent.Result, error) {
	it, events, err := k.load(id)
	if err != nil {
		return agent.Result{}, err
	}
	if err := holdError(it, HoldPerform, events); err != nil {
		return agent.Result{}, err
	}
	if err := k.CheckTarget(it); err != nil {
		return agent.Result{}, err
	}
	if err := k.SeatOwner(it); err != nil {
		return agent.Result{}, err
	}
	w, err := k.workflowOf(it)
	if err != nil {
		return agent.Result{}, err
	}
	st := w.States[it.Status]
	if _, ok := st.Operated(); ok {
		return agent.Result{}, fmt.Errorf("state %q is the operator's: nothing is dispatched", it.Status)
	}
	perf := st.Agent()
	if perf == nil {
		return agent.Result{}, fmt.Errorf("state %q has no performer", it.Status)
	}
	b := k.AgentsFor(w)[perf.Agent]
	if agent.IsSession(b) {
		return agent.Result{}, fmt.Errorf("state %q is performed by the session (agent %q), not dispatched", it.Status, b.Name)
	}
	wt, err := k.worktreeOf(it, events)
	if err != nil {
		return agent.Result{}, err
	}
	target := wt.target != reporeg.Self
	if p := b.Placement; target && (strings.HasPrefix(p, agent.PlaceRemote) || p == agent.PlaceCloud) {
		return agent.Result{}, fmt.Errorf("item %s targets repo %s; a remote or cloud performer runs in a checkout of the control repository, so place agent %s locally", it.ID, reporeg.Literal(wt.target), b.Name)
	}
	prompt := renderItem(it) + rejections(it, events)
	var scratch, recordDir string
	switch p := b.Placement; {
	case strings.HasPrefix(p, agent.PlaceRemote):
	case p == agent.PlaceCloud:
		rec, err := k.record(it, events, recordInline)
		if err != nil {
			return agent.Result{}, err
		}
		prompt += rec.Section
	default:
		var rec Record
		if target {
			rec, err = k.targetRecord(it, events, recordFolder, wt)
		} else {
			rec, err = k.record(it, events, recordFolder)
		}
		if err != nil {
			return agent.Result{}, err
		}
		defer rec.Close()
		prompt += rec.Section
		scratch, recordDir = rec.Scratch, rec.Dir
	}
	skills, err := k.SkillsFor(it)
	if err != nil {
		return agent.Result{}, err
	}
	req := agent.Request{Binding: b, System: skills[perf.Skill].Body, Prompt: prompt, Dir: k.Dir, Redact: k.Redact}
	start := time.Now()
	var res agent.Result
	var runErr error
	var loc string
	if target {
		req.Dir = wt.dir
		req.Target = &agent.Target{Repo: wt.target, Worktree: wt.dir, Scratch: scratch, EnvNames: k.Settings.Dispatch.TargetEnv,
			Protected: k.Repos.Tracked[wt.target].EffectiveTier() == reporeg.TierProtected}
		if recordDir != "" {
			req.Target.ReadDirs = []string{recordDir}
		}
		req.Prompt += "\n" + gate.TargetNotice(wt.target, wt.dir)
		a, aerr := agent.AdapterFor(b)
		if aerr == nil {
			req, aerr = agent.ConfineTarget(a, req)
		}
		if aerr != nil {
			runErr = errors.New(req.Clean(aerr.Error()))
		}
	}
	switch p := b.Placement; {
	case runErr != nil:
	case strings.HasPrefix(p, agent.PlaceRemote):
		res, loc, runErr = k.performRemote(ctx, it, strings.TrimPrefix(p, agent.PlaceRemote), req, actor)
	case p == agent.PlaceCloud:
		res, loc, runErr = k.performCloud(ctx, it, req, actor)
		if errors.Is(runErr, ErrCloudByHand) {
			return res, runErr
		}
	default:
		res, runErr = k.performLocal(ctx, it, events, req, actor)
	}
	var art *agent.Artifact
	if runErr == nil {
		art, runErr = agent.ParseArtifact(res.Text)
	}
	rec := PerformerRun{State: it.Status, Binding: b.Name, Skill: perf.Skill, Model: res.Model, Command: res.Command,
		TokensIn: res.TokensIn, TokensOut: res.TokensOut, DurationMS: time.Since(start).Milliseconds(), Location: loc}
	if b.Placement == "" || b.Placement == agent.PlaceLocal {
		if rec.Command == "" {
			rec.Command = b.Command
		}
		if rec.Model == "" {
			rec.Model = b.Model
		}
	}
	rec.ModelID = k.modelID(rec.Model)
	if runErr != nil {
		rec.Error = runErr.Error()
	}
	if res.Text != "" {
		if rec.Output, err = k.Ledger.PutBlob([]byte(res.Text)); err != nil {
			return res, err
		}
	}
	if _, err := k.append(id, KindPerformerRun, actor, rec); err != nil {
		return res, err
	}
	if art != nil && runErr == nil {
		if _, err := k.Attach(id, art.Name, []byte(art.Body), art.MediaType(), actor); err != nil {
			return res, err
		}
	}
	return res, runErr
}

type TaskRunRecord struct {
	Task    string   `json:"task,omitempty"`
	Inputs  []string `json:"inputs"`
	BaseRef string   `json:"base_ref,omitempty"`
	Queue   string   `json:"queue,omitempty"`
}

func firstTaskRun(events []ledger.Event) (TaskRunRecord, bool, error) {
	var rec TaskRunRecord
	for _, e := range events {
		if e.Kind == KindTaskRun {
			err := e.Decode(&rec)
			return rec, true, err
		}
	}
	return rec, false, nil
}

func (k *Kernel) taskRun(id string) (item.Item, TaskRunRecord, bool, error) {
	if !ledger.ValidItem(id) {
		return item.Item{}, TaskRunRecord{}, false, fmt.Errorf("invalid item id %q", id)
	}
	if n, err := k.Ledger.Size(id); err != nil || n == 0 {
		return item.Item{}, TaskRunRecord{}, false, err
	}
	run, events, err := k.load(id)
	if err != nil {
		return run, TaskRunRecord{}, false, err
	}
	rec, settled, err := firstTaskRun(events)
	return run, rec, settled, err
}

func (k *Kernel) TaskInputs(taskID string) ([]string, error) {
	task, err := k.Get(taskID)
	if err != nil {
		return nil, err
	}
	if task.Inputs == nil {
		return nil, fmt.Errorf("item %s names no input selection", taskID)
	}
	matches, err := k.selectInputs(*task.Inputs)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for _, m := range matches {
		if m.ID != taskID && m.Parent != taskID {
			ids = append(ids, m.ID)
		}
	}
	return ids, nil
}

func (k *Kernel) TaskRun(taskID, baseRef, actor string) (item.Item, TaskRunRecord, error) {
	rec := TaskRunRecord{Task: taskID}
	inputs, err := k.TaskInputs(taskID)
	if err != nil {
		return item.Item{}, rec, err
	}
	task, err := k.Get(taskID)
	if err != nil {
		return item.Item{}, rec, err
	}
	if err := k.CheckTarget(task); err != nil {
		return item.Item{}, rec, err
	}
	if err := k.CheckTargets(inputs...); err != nil {
		return item.Item{}, rec, err
	}
	rec.Inputs = inputs
	return k.startRun("", taskRunFields(task), baseRef, rec, actor)
}

func taskRunFields(task item.Item) item.Fields {
	kind, title, parent := ExecutionKind, task.Title, task.ID
	f := item.Fields{Kind: &kind, Title: &title, Parent: &parent}
	if task.Repo != "" {
		repo := task.Repo
		f.Repo = &repo
	}
	return f
}

func fieldsTarget(f item.Fields) string {
	if f.Repo != nil && *f.Repo != "" {
		return *f.Repo
	}
	return reporeg.Self
}

func (k *Kernel) selectInputs(sel item.Selection) ([]item.Item, error) {
	all, err := k.List(cache.Query{Kind: sel.Kind, Status: sel.Status, Tag: sel.Tag, Category: sel.Category})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(it item.Item) bool { return !sel.Matches(it) }), nil
}

func (k *Kernel) startRun(id string, f item.Fields, baseRef string, rec TaskRunRecord, actor string) (item.Item, TaskRunRecord, error) {
	target := fieldsTarget(f)
	if baseRef != "" {
		commit, err := k.runBase(target, baseRef)
		if err != nil {
			return item.Item{}, rec, err
		}
		f.Base, rec.BaseRef = &commit, baseRef
	} else if wt, err := k.worktreeNamed(target); err == nil {
		if g, ok := wt.git.(BranchGit); ok {
			rec.BaseRef, _ = g.Branch()
		}
	}
	exec, err := k.create(f, actor, id)
	var stale *ledger.StaleTail
	if id != "" && errors.As(err, &stale) {
		existing, gerr := k.Get(id)
		if gerr != nil || existing.Kind != ExecutionKind || (f.Parent != nil && existing.Parent != *f.Parent) {
			return exec, rec, err
		}
		exec, err = existing, nil
	}
	if err != nil {
		return exec, rec, err
	}
	_, events, err := k.load(exec.ID)
	if err != nil {
		return exec, rec, err
	}
	if prior, ok, err := firstTaskRun(events); ok || err != nil {
		return exec, prior, err
	}
	if _, err := k.appendAfter(exec.ID, KindTaskRun, actor, events[len(events)-1].Hash, rec); err != nil {
		if !errors.As(err, &stale) {
			return exec, rec, err
		}
		run, prior, settled, rerr := k.taskRun(exec.ID)
		if rerr != nil || !settled {
			return exec, rec, err
		}
		return run, prior, nil
	}
	return exec, rec, nil
}

func renderItem(it item.Item) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Work item %s (%s), state %q.\nTitle: %s\n", it.ID, it.Kind, it.Status, it.Title)
	if it.Body != "" {
		fmt.Fprintf(&b, "\n%s\n", it.Body)
	}
	if len(it.Criteria) > 0 {
		b.WriteString("\nAcceptance criteria:\n")
		for i, c := range it.Criteria {
			fmt.Fprintf(&b, "%d. %s\n", i+1, c)
		}
	}
	return b.String()
}

func judged(skills map[string]workflow.Skill, w *workflow.Workflow, tr *workflow.Transition) bool {
	for _, g := range tr.Groups {
		for _, name := range g.Gates {
			if !skills[w.Gates[name].Skill].IsCheck() {
				return true
			}
		}
	}
	return false
}

func rejections(it item.Item, events []ledger.Event) string {
	attempts := attemptsLeaving(it.Status, events)
	if len(attempts) == 0 {
		return ""
	}
	var b strings.Builder
	for _, r := range attempts[len(attempts)-1].Results {
		if r.Result != gate.Reject {
			continue
		}
		if b.Len() == 0 {
			fmt.Fprintf(&b, "\nThe latest attempt to leave %q was rejected; address these findings:\n", it.Status)
		}
		notes, n := clip(r.Notes, RejectNotesMax)
		fmt.Fprintf(&b, "- gate %s (%s) on %s:\n%s\n", r.Gate, r.Binding, r.Transition, notes)
		if n < len(r.Notes) {
			fmt.Fprintf(&b, "[shown %d of %d bytes of notes]\n", n, len(r.Notes))
		}
	}
	return b.String()
}

func preferProblem(rev workflow.Review, it item.Item, tr *workflow.Transition, prefer map[string]string) error {
	if len(prefer) == 0 {
		return nil
	}
	tiers := rev.Tiers(it.Tags)
	for _, gname := range sortedKeys(prefer) {
		binding := prefer[gname]
		on := false
		for _, g := range tr.Groups {
			on = on || slices.Contains(g.Gates, gname)
		}
		if !on {
			return fmt.Errorf("--prefer-judge %s=%s: gate %q is not on the move %s -> %s", gname, binding, gname, it.Status, tr.To)
		}
		if _, ok := rev.Select[gname]; !ok {
			return fmt.Errorf("--prefer-judge %s=%s: gate %q has no single-judge slot; [review.select.%s] is not configured", gname, binding, gname, gname)
		}
		if len(tiers) != 1 {
			return fmt.Errorf("--prefer-judge %s=%s: item %s carries %d %s tag(s), so no single-judge slot of gate %q applies", gname, binding, it.ID, len(tiers), rev.TierTag, gname)
		}
		eligible := rev.Eligible(gname, tiers[0])
		if len(eligible) == 0 {
			return fmt.Errorf("--prefer-judge %s=%s: gate %q has no single-judge slot at tier %s", gname, binding, gname, tiers[0])
		}
		if !slices.Contains(eligible, binding) {
			return fmt.Errorf("--prefer-judge %s=%s: %q is not eligible for gate %q at tier %s (eligible: %s)", gname, binding, binding, gname, tiers[0], strings.Join(eligible, ", "))
		}
	}
	return nil
}
