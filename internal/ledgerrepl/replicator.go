package ledgerrepl

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/bobmcallan/satelle/internal/cache"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/workflow"
)

type Objects interface {
	PutIfAbsent(ctx context.Context, key string, body []byte) (existing []byte, created bool, err error)
	Get(ctx context.Context, key string) (body []byte, found bool, err error)
	List(ctx context.Context, prefix, after string) ([]string, error)
}

type Replicator struct {
	Ledger  *ledger.Store
	Store   Store
	Refs    func([]ledger.Event) []ledger.BlobRef
	Out     io.Writer
	Cache   *cache.Cache
	Choose  Chooser
	Mirrors FileMirrors
	Forks   map[string]Fork
}

type Fork struct {
	Local, Store, State string
	Seq                 int
	Pulled              bool
}

func (r *Replicator) known(id string, local []ledger.Event, c Chain) (Fork, bool) {
	f, ok := r.Forks[id]
	if !ok || c.Head == "" || f.Store != c.Head || len(local) == 0 || f.Local != local[len(local)-1].Hash {
		return Fork{}, false
	}
	return f, true
}

type Chooser interface {
	WorkflowFor(it item.Item) (workflow, start string, err error)
	ItemWorkflow(it item.Item) (*workflow.Workflow, error)
}

type FileMirrors interface {
	MirrorTail(id string, local []ledger.Event, from int) bool
	Remirror(id string) (wrote bool, err error)
}

const Actor = item.PlacementActor

const (
	ChainsPrefix = "chains/"
	BlobsPrefix  = "blobs/"
)

func ChainKey(item string, seq int) string {
	return fmt.Sprintf("%s%s/%012d.json", ChainsPrefix, item, seq)
}

func BlobKey(sha string) string { return BlobsPrefix + sha }

var chainKeyPattern = regexp.MustCompile(`^chains/([A-Za-z0-9][A-Za-z0-9_.-]*)/([0-9]{12})\.json$`)

type Divergence struct {
	Item      string
	Seq       int
	StoreHash string
	LocalHash string
	Conflict  *Conflict
}

type Conflict struct {
	LocalSeq, StoreSeq   int
	LocalKind, StoreKind string
	Local, Store         *item.Move
	Fields               []string
}

func bothSet(fields []string) string {
	if len(fields) == 0 {
		return ""
	}
	return ": both set " + strings.Join(fields, ", ")
}

type seatedSide struct {
	session, harness, machine, kind string
	seq                             int
}

func (s seatedSide) String() string {
	return fmt.Sprintf("session %s (harness %s, machine %s, last event %s at %d)", s.session, orUnknown(s.harness), orUnknown(s.machine), s.kind, s.seq)
}

func orUnknown(v string) string {
	if v == "" {
		return "unknown"
	}
	return v
}

func bothSeated(set string, local, store seatedSide) string {
	sep := ": "
	if set != "" {
		sep = "; "
	}
	return fmt.Sprintf("%sboth seated: this runtime's %s, the store's %s", sep, local, store)
}

func (c Conflict) local() string { return side(c.LocalKind, c.Local) }

func (c Conflict) store() string { return side(c.StoreKind, c.Store) }

func side(kind string, m *item.Move) string {
	if m == nil {
		return kind
	}
	return fmt.Sprintf("transition %s → %s", m.From, m.To)
}

func (d Divergence) State() string {
	if d.Conflict == nil {
		return fmt.Sprintf("%s%d", divergedAt, d.Seq)
	}
	return fmt.Sprintf("%s%d: this runtime's %s, the store's %s", conflictAt, d.Seq, d.Conflict.local(), d.Conflict.store())
}

type Result struct {
	Events           int
	Blobs            int
	Items            int
	Gaps             []ledger.Gap
	Diverged         []Divergence
	Refused          []string
	Written          []string
	Placed, Unplaced []string
	NeedsRepo        []string
	Adopted          []string
	Rebased          []string
	Moved            []Moved
}

type Moved struct {
	Item string
	To   ledger.MovedTo
}

func (r *Result) add(o Result) {
	r.Events += o.Events
	r.Blobs += o.Blobs
	r.Items += o.Items
	r.Gaps = append(r.Gaps, o.Gaps...)
	r.Diverged = append(r.Diverged, o.Diverged...)
	r.Refused = append(r.Refused, o.Refused...)
	r.Written = append(r.Written, o.Written...)
	r.Placed = append(r.Placed, o.Placed...)
	r.Unplaced = append(r.Unplaced, o.Unplaced...)
	r.NeedsRepo = append(r.NeedsRepo, o.NeedsRepo...)
	r.Adopted = append(r.Adopted, o.Adopted...)
	r.Rebased = append(r.Rebased, o.Rebased...)
	r.Moved = append(r.Moved, o.Moved...)
}

func (r *Replicator) movedTo(id string, local []ledger.Event) (ledger.MovedTo, bool, error) {
	return item.MovedAway(r.Ledger, id, local)
}

func (r Result) Failed() bool { return len(r.Diverged) > 0 || len(r.Refused) > 0 }

func (r Result) DivergedItems() []string {
	out := make([]string, 0, len(r.Diverged))
	for _, d := range r.Diverged {
		out = append(out, d.Item)
	}
	return out
}

func (r *Replicator) printf(format string, args ...any) {
	if r.Out != nil {
		fmt.Fprintf(r.Out, format, args...)
	}
}

func (r *Replicator) gap(res *Result, g ledger.Gap) {
	res.Gaps = append(res.Gaps, g)
	r.printf("%s\n", g)
}

func (r *Replicator) refuse(res *Result, line string) {
	res.Refused = append(res.Refused, line)
	r.printf("%s\n", line)
}

func (r *Replicator) diverge(res *Result, d Divergence, tail string) {
	res.Diverged = append(res.Diverged, d)
	if c := d.Conflict; c != nil {
		r.printf("conflict: %s at event %d: this runtime's %s does not commute with the store's %s (event %d)%s; nothing re-based, this runtime's events kept (satelle ledger adopt %s resolves it)\n",
			d.Item, c.LocalSeq, c.local(), c.store(), c.StoreSeq, bothSet(c.Fields), d.Item)
		return
	}
	r.printf("diverged: %s at event %d: the store holds %s, this runtime %s; %s\n",
		d.Item, d.Seq, short(d.StoreHash), short(d.LocalHash), tail)
}

func short(h string) string {
	if h == "" {
		return "(no event hash)"
	}
	return ledger.ShortHash(h)
}

func holeLine(item string, seq int) string {
	return fmt.Sprintf("the store's chain %s has no event at %d; %s left untouched", item, seq, item)
}

func refsBySeq(refs []ledger.BlobRef) map[int][]ledger.BlobRef {
	out := map[int][]ledger.BlobRef{}
	for _, r := range refs {
		out[r.Seq] = append(out[r.Seq], r)
	}
	return out
}
