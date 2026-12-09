package readmodel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/wire"
	"github.com/bobmcallan/satelle/internal/wire/chainpb"
	"github.com/bobmcallan/satelle/internal/wire/localpb"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

const (
	headsPage    = 200
	streamBuffer = 256
	maxPasses    = 4
	neverSynced  = "satelled has not synced this project with satelle.dev yet"
)

type Replica struct {
	Store  *mirror.Store
	Creds  hosted.Store
	Log    func(format string, args ...any)
	Now    func() time.Time
	Server string

	once    sync.Once
	mu      sync.Mutex
	server  string
	reason  string
	states  map[string]connState
	watches map[string]*projectWatch
	notify  *notifier
	passes  chan struct{}
}

type connState struct {
	connected bool
	reason    string
}

type projectWatch struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (r *Replica) init() {
	r.once.Do(func() {
		r.states = map[string]connState{}
		r.watches = map[string]*projectWatch{}
		r.passes = make(chan struct{}, maxPasses)
		r.notify = newNotifier(r.watchResponse)
		if r.Now == nil {
			r.Now = time.Now
		}
		if r.Log == nil {
			r.Log = func(string, ...any) {}
		}
		r.reason = neverSynced
	})
}

func (r *Replica) Run(ctx context.Context) {
	r.init()
	defer r.stopAll()
	for {
		r.listPass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(mirror.SyncPeriod):
		}
	}
}

func (r *Replica) configuredServer() string {
	if r.Server != "" {
		return hosted.Normalize(r.Server)
	}
	gc, _ := config.LoadGlobal()
	return hosted.Normalize(hosted.ConfiguredServer(gc))
}

func (r *Replica) listPass(ctx context.Context) {
	server := r.configuredServer()
	r.mu.Lock()
	if r.server != "" && r.server != server {
		r.stopAllLocked()
	}
	r.server = server
	r.mu.Unlock()

	c, err := hosted.Dial(server, r.Creds, hosted.Options{})
	if err != nil {
		r.setGlobal(r.reasonFor(server, err))
		return
	}
	defer c.Close()
	lctx, cancel := context.WithTimeout(ctx, mirror.FollowProbeTimeout)
	resp, err := c.Projects.ListProjects(lctx, &satellepb.ListProjectsRequest{})
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			r.setGlobal(r.reasonFor(server, err))
		}
		return
	}
	r.setGlobal("")
	listed := map[string]bool{}
	for _, p := range resp.GetProjects() {
		key := mirror.ReadModelKey(server, p.GetId())
		listed[key] = true
		meta := mirror.ProjectMeta{ID: p.GetId(), Slug: p.GetSlug(), Name: p.GetName(), Server: server}
		if err := r.Store.TouchDevPartition(ctx, key, meta); err != nil {
			r.Log("readmodel: %s: %v", p.GetSlug(), err)
			continue
		}
		r.ensureWatch(ctx, server, key, p.GetId())
	}
	parts, err := r.Store.ListDevPartitions(ctx)
	if err != nil {
		r.Log("readmodel: list partitions: %v", err)
		return
	}
	for _, d := range parts {
		if listed[d.RepoKey] {
			continue
		}
		r.stopWatch(d.RepoKey)
		if err := r.Store.DeleteDevPartition(ctx, d.RepoKey); err != nil {
			r.Log("readmodel: remove %s: %v", d.RepoKey, err)
			continue
		}
		r.notify.Changed(d.Project.ID)
	}
}

func (r *Replica) reasonFor(server string, err error) string {
	if errors.Is(err, hosted.ErrLoginRequired) {
		return "not signed in to " + server
	}
	return "satelle.dev unreachable: " + err.Error()
}

func (r *Replica) setGlobal(reason string) {
	r.mu.Lock()
	r.reason = reason
	r.mu.Unlock()
}

func (r *Replica) ensureWatch(ctx context.Context, server, key, projectID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.watches[key]; ok {
		return
	}
	wctx, cancel := context.WithCancel(ctx)
	w := &projectWatch{cancel: cancel, done: make(chan struct{})}
	r.watches[key] = w
	go func() {
		defer close(w.done)
		r.follow(wctx, server, key, projectID)
	}()
}

func (r *Replica) stopWatch(key string) {
	r.mu.Lock()
	w := r.watches[key]
	delete(r.watches, key)
	delete(r.states, key)
	r.mu.Unlock()
	if w != nil {
		w.cancel()
		<-w.done
	}
}

func (r *Replica) stopAll() {
	r.mu.Lock()
	r.stopAllLocked()
	r.mu.Unlock()
}

func (r *Replica) stopAllLocked() {
	for key, w := range r.watches {
		w.cancel()
		delete(r.watches, key)
		delete(r.states, key)
	}
}

func (r *Replica) setState(key, projectID string, connected bool, reason string) {
	r.mu.Lock()
	prev, known := r.states[key]
	next := connState{connected: connected, reason: reason}
	r.states[key] = next
	r.mu.Unlock()
	if !known || prev != next {
		r.notify.Changed(projectID)
	}
}

func (r *Replica) follow(ctx context.Context, server, key, projectID string) {
	delay := mirror.FollowRetryMin
	for {
		steady, err := r.followOnce(ctx, server, key, projectID)
		if ctx.Err() != nil {
			return
		}
		r.setState(key, projectID, false, r.reasonFor(server, err))
		if steady {
			delay = mirror.FollowRetryMin
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, mirror.FollowRetryMax)
	}
}

func (r *Replica) followOnce(ctx context.Context, server, key, projectID string) (steady bool, err error) {
	c, err := hosted.Dial(server, r.Creds, hosted.Options{})
	if err != nil {
		return false, err
	}
	defer c.Close()
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	heads, err := r.storedHeads(sctx, key)
	if err != nil {
		return false, err
	}
	stream, err := c.Chain.Subscribe(sctx, &chainpb.SubscribeRequest{Project: projectID, Resume: heads})
	if err != nil {
		return false, err
	}
	if err := r.headsPass(sctx, c.Chain, key, projectID); err != nil {
		return false, err
	}
	if err := r.Store.MarkFresh(sctx, key, r.Now()); err != nil {
		return false, err
	}
	r.setState(key, projectID, true, "")
	probe := make(chan error, 1)
	go func() {
		err := r.beat(sctx, c.Chain, key, projectID)
		if err != nil {
			cancel()
		}
		probe <- err
	}()
	received := make(chan streamed, streamBuffer)
	recvErr := make(chan error, 1)
	recvDone := make(chan struct{})
	defer func() {
		cancel()
		<-recvDone
		for {
			select {
			case s := <-received:
				s.release()
			default:
				return
			}
		}
	}()
	go func() {
		defer close(recvDone)
		for {
			resp, err := stream.Recv()
			if err != nil {
				recvErr <- err
				return
			}
			s := streamed{event: wire.FromProto(resp.GetEvent()), release: r.notify.Hold(projectID)}
			select {
			case received <- s:
			case <-sctx.Done():
				s.release()
				return
			}
		}
	}()
	for {
		var batch []streamed
		select {
		case s := <-received:
			batch = drain(received, s)
		case err := <-recvErr:
			cancel()
			if perr := <-probe; perr != nil {
				return true, perr
			}
			if errors.Is(err, io.EOF) {
				err = errors.New("stream closed by the server")
			}
			return true, err
		}
		err := r.syncBatch(sctx, c.Chain, key, projectID, batch)
		for _, s := range batch {
			s.release()
		}
		if err != nil {
			cancel()
			<-probe
			return true, err
		}
	}
}

type streamed struct {
	event   ledger.Event
	release func()
}

func drain(received <-chan streamed, first streamed) []streamed {
	batch := []streamed{first}
	for {
		select {
		case s := <-received:
			batch = append(batch, s)
		default:
			return batch
		}
	}
}

func (r *Replica) syncBatch(ctx context.Context, chain chainpb.ChainClient, key, projectID string, batch []streamed) error {
	var order []string
	byItem := map[string][]ledger.Event{}
	for _, s := range batch {
		id := s.event.Item
		if _, seen := byItem[id]; !seen {
			order = append(order, id)
		}
		byItem[id] = append(byItem[id], s.event)
	}
	for _, id := range order {
		if err := r.syncItem(ctx, chain, key, projectID, id, byItem[id]); err != nil {
			return err
		}
	}
	return nil
}

func (r *Replica) beat(ctx context.Context, chain chainpb.ChainClient, key, projectID string) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(mirror.FollowBeat):
		}
		pctx, cancel := context.WithTimeout(ctx, mirror.FollowProbeTimeout)
		_, err := chain.Heads(pctx, &chainpb.HeadsRequest{Project: projectID, PageSize: 1})
		cancel()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			r.setState(key, projectID, false, "satelle.dev unreachable: "+err.Error())
			return err
		}
		if err := r.Store.MarkFresh(ctx, key, r.Now()); err != nil {
			return err
		}
	}
}

func (r *Replica) storedHeads(ctx context.Context, key string) (map[string]string, error) {
	rows, err := r.Store.ListItems(ctx, key, mirror.KindLedgerEvent)
	if err != nil {
		return nil, err
	}
	heads := map[string]string{}
	for _, row := range rows {
		var e mirror.Event
		if json.Unmarshal([]byte(row.Payload), &e) == nil {
			heads[e.Item] = e.Hash
		}
	}
	return heads, nil
}

func (r *Replica) headsPass(ctx context.Context, chain chainpb.ChainClient, key, projectID string) error {
	select {
	case r.passes <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-r.passes }()
	stored, err := r.storedHeads(ctx, key)
	if err != nil {
		return err
	}
	token := ""
	for {
		resp, err := chain.Heads(ctx, &chainpb.HeadsRequest{Project: projectID, PageSize: headsPage, PageToken: token})
		if err != nil {
			return err
		}
		for _, h := range resp.GetHeads() {
			if h.GetHeadHash() == stored[h.GetItemId()] {
				continue
			}
			if err := r.syncItem(ctx, chain, key, projectID, h.GetItemId(), nil); err != nil {
				return err
			}
		}
		if token = resp.GetNextPageToken(); token == "" {
			return nil
		}
	}
}

func (r *Replica) syncItem(ctx context.Context, chain chainpb.ChainClient, key, projectID, itemID string, streamed []ledger.Event) error {
	stored, err := r.loadChain(ctx, key, itemID)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, e := range stored {
		have[e.Hash] = true
	}
	var fresh []ledger.Event
	for _, e := range streamed {
		if !have[e.Hash] {
			fresh = append(fresh, e)
		}
	}
	if len(streamed) > 0 && len(fresh) == 0 {
		return nil
	}
	if len(fresh) > 0 && links(itemID, stored, fresh) {
		return r.applyItem(ctx, key, projectID, itemID, append(stored, fresh...))
	}
	after := ""
	if len(stored) > 0 {
		after = stored[len(stored)-1].Hash
	}
	resp, err := chain.Read(ctx, &chainpb.ReadRequest{Project: projectID, ItemId: itemID, AfterHash: after})
	if status.Code(err) == codes.NotFound {
		r.Log("readmodel: %s/%s: satelle.dev does not hold the stored head; kept as stored", projectID, itemID)
		return nil
	}
	if err != nil {
		return err
	}
	read := wire.FromProtos(resp.GetEvents())
	if links(itemID, stored, read) {
		if len(read) == 0 {
			return nil
		}
		return r.applyItem(ctx, key, projectID, itemID, append(stored, read...))
	}
	if after != "" {
		full, err := chain.Read(ctx, &chainpb.ReadRequest{Project: projectID, ItemId: itemID})
		if err != nil {
			return err
		}
		if read = wire.FromProtos(full.GetEvents()); len(read) > 0 && links(itemID, nil, read) {
			return r.applyItem(ctx, key, projectID, itemID, read)
		}
	}
	r.Log("readmodel: %s/%s: chain does not verify; kept as stored", projectID, itemID)
	return nil
}

func links(itemID string, base, events []ledger.Event) bool {
	prev := ""
	if len(base) > 0 {
		prev = base[len(base)-1].Hash
	}
	for _, e := range events {
		if e.Item != itemID || e.Prev != prev {
			return false
		}
		if h, err := ledger.HashOf(e); err != nil || h != e.Hash {
			return false
		}
		prev = e.Hash
	}
	return true
}

func (r *Replica) loadChain(ctx context.Context, key, itemID string) ([]ledger.Event, error) {
	return storedChain(ctx, r.Store, key, itemID)
}

func storedChain(ctx context.Context, store *mirror.Store, key, itemID string) ([]ledger.Event, error) {
	rows, err := store.ListItemsPrefix(ctx, key, mirror.KindLedgerEvent, itemID+"/")
	if err != nil {
		return nil, err
	}
	out := make([]ledger.Event, 0, len(rows))
	for _, row := range rows {
		var e mirror.Event
		if err := json.Unmarshal([]byte(row.Payload), &e); err != nil {
			return nil, fmt.Errorf("readmodel: stored event %s: %w", row.ID, err)
		}
		out = append(out, ledger.Event{ID: e.ID, Item: e.Item, Kind: e.Kind, At: e.At, Actor: e.Actor, Payload: e.Payload, Prev: e.Prev, Hash: e.Hash})
	}
	return out, nil
}

func (r *Replica) applyItem(ctx context.Context, key, projectID, itemID string, chain []ledger.Event) error {
	it, err := item.Fold(chain)
	if err != nil {
		r.Log("readmodel: %s/%s: %v; kept as stored", projectID, itemID, err)
		return nil
	}
	var seat *item.RequestSeat
	if seats := item.FoldSeats(chain); len(seats) > 0 {
		s := seats[len(seats)-1]
		seat = &item.RequestSeat{Machine: s.Machine, Location: s.Location, Session: s.Session}
	}
	var requests []mirror.ItemRow
	for _, req := range item.FoldRegister(chain) {
		req.ItemTitle, req.Seat = it.Title, seat
		requests = append(requests, mirror.ItemRow{ID: itemID + "/" + req.ID, Payload: mustJSON(req)})
	}
	events := make([]mirror.ItemRow, len(chain))
	for i, e := range chain {
		events[i] = mirror.ItemRow{ID: mirror.EventRowID(itemID, i+1), Payload: mustJSON(mirror.Event{
			ID: e.ID, Item: e.Item, Kind: e.Kind, At: e.At, Actor: e.Actor, Payload: e.Payload, Prev: e.Prev, Hash: e.Hash,
		})}
	}
	row := mirror.ItemRow{ID: it.ID, Payload: mustJSON(mirror.RowOf(it))}
	now := r.Now()
	if err := r.Store.ApplyChain(ctx, key, itemID, mirror.RowKind(it), row, events, requests, now); err != nil {
		return err
	}
	if err := r.Store.MarkFresh(ctx, key, now); err != nil {
		return err
	}
	r.notify.Changed(projectID)
	return nil
}

func (r *Replica) Mirror(p mirror.Partition) *localpb.Mirror {
	r.init()
	r.mu.Lock()
	st, known := r.states[p.RepoKey]
	global := r.reason
	r.mu.Unlock()
	m := &localpb.Mirror{}
	last, synced := p.LastIngest()
	if synced {
		m.LastSync = timestamppb.New(last)
	}
	if known && st.connected && synced {
		return m
	}
	m.MayBeStale = true
	switch {
	case global != "" && global != neverSynced:
		m.Reason = global
	case known && st.reason != "":
		m.Reason = st.reason
	case global != "":
		m.Reason = global
	default:
		m.Reason = neverSynced
	}
	return m
}

func (r *Replica) Overall() *localpb.Mirror {
	r.init()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.reason == "" {
		return &localpb.Mirror{}
	}
	return &localpb.Mirror{MayBeStale: true, Reason: r.reason}
}

func (r *Replica) watchResponse(projectID string) *localpb.WatchResponse {
	resp := &localpb.WatchResponse{Project: projectID}
	parts, err := r.Store.ListDevPartitions(context.Background())
	if err != nil {
		return resp
	}
	for _, d := range parts {
		if d.Project.ID == projectID {
			resp.Mirror = r.Mirror(d.Partition)
			return resp
		}
	}
	resp.Mirror = &localpb.Mirror{MayBeStale: true, Reason: "satelle.dev no longer lists this project"}
	return resp
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func sameProject(ref string, p mirror.ProjectMeta) bool {
	ref = strings.TrimSpace(ref)
	return ref != "" && (ref == p.ID || ref == p.Slug)
}
