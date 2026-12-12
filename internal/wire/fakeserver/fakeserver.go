package fakeserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/wire"
	"github.com/bobmcallan/satelle/internal/wire/chainpb"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
	"github.com/bobmcallan/satelle/internal/wire/syncpb"
)

const MaxMissing = 100

type Server struct {
	URL string

	mu        sync.Mutex
	tokens    map[string]bool
	me        *satellepb.GetMeResponse
	calls     []Call
	projects  []*satellepb.Project
	spaces    []*satellepb.Workspace
	chains    map[string]map[string][]*chainpb.Event
	marks     map[string]int64
	noMark    bool
	subs      map[*subscriber]bool
	items     map[string]map[string]*satellepb.Item
	atts      []*satellepb.Attachment
	runs      map[string]*satellepb.ItemRun
	nodes     map[string]*Node
	relays    map[string]*relayPair
	streams   map[*relayStream]bool
	gh        map[string]*github
	packs     map[packKey]*seededPack
	wsAdmins  map[string]map[string]bool
	projectWS map[string]string
	installs  map[string]int64
	agents    []*satellepb.Agent
	agentToks map[string]string
	trusts    []*satellepb.AgentTrust
	published []*satellepb.PublishPackRequest
	packOrder map[string][]string
	packVis   map[string]*satellepb.Pack
	visReqs   []*satellepb.SetPackVisibilityRequest
	nextID    int
	gate      *streamGate
	grpc      *grpc.Server
	down      bool
	failing   []string
	refusals  []itemRefusal
	busy      []busyRefusal
}

type busyRefusal struct {
	method string
	times  int
	after  time.Duration
	detail bool
}

type streamGate struct {
	open, arrived         chan struct{}
	openOnce, arrivedOnce sync.Once
}

type itemRefusal struct {
	method, item string
	err          error
}

type Call struct {
	Method, Auth, Item string
}

func Start(t testing.TB, tokens ...string) *Server {
	t.Helper()
	s := &Server{
		tokens:    map[string]bool{},
		me:        &satellepb.GetMeResponse{Id: "usr_1", Email: "ada@example.com", DisplayName: "Ada", Role: "member"},
		spaces:    []*satellepb.Workspace{{Id: "wsp_personal", Kind: "personal", Name: "personal"}},
		chains:    map[string]map[string][]*chainpb.Event{},
		marks:     map[string]int64{},
		subs:      map[*subscriber]bool{},
		items:     map[string]map[string]*satellepb.Item{},
		runs:      map[string]*satellepb.ItemRun{},
		nodes:     map[string]*Node{},
		relays:    map[string]*relayPair{},
		streams:   map[*relayStream]bool{},
		projectWS: map[string]string{},
		installs:  map[string]int64{},
	}
	for _, tok := range tokens {
		s.tokens[tok] = true
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := grpc.NewServer(grpc.UnaryInterceptor(s.unaryAuth), grpc.StreamInterceptor(s.streamAuth))
	satellepb.RegisterAccountServiceServer(g, account{s: s})
	satellepb.RegisterProjectServiceServer(g, projects{s: s})
	satellepb.RegisterWorkspaceServiceServer(g, workspaces{s: s})
	satellepb.RegisterLocationServiceServer(g, locations{s: s})
	satellepb.RegisterItemServiceServer(g, itemsSvc{s: s})
	satellepb.RegisterAttachmentServiceServer(g, attachments{s: s})
	satellepb.RegisterRemoteServiceServer(g, remotes{s: s})
	satellepb.RegisterNodeServiceServer(g, nodes{s: s})
	satellepb.RegisterRelayServiceServer(g, relay{s: s})
	satellepb.RegisterGitHubServiceServer(g, githubSvc{s: s})
	satellepb.RegisterPackServiceServer(g, packsSvc{s: s})
	satellepb.RegisterAgentServiceServer(g, agentsSvc{s: s})
	chainpb.RegisterChainServer(g, chain{s: s})
	syncpb.RegisterSyncServiceServer(g, syncSvc{s: s})
	s.grpc = g
	go func() { _ = g.Serve(ln) }()
	t.Cleanup(g.Stop)
	s.URL = "http://" + ln.Addr().String()
	return s
}

func (s *Server) Stop() { s.grpc.Stop() }

func (s *Server) AllowToken(tok string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[tok] = true
}

func (s *Server) RevokeToken(tok string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tokens, tok)
}

func (s *Server) SetDown(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.down = down
}

func (s *Server) HoldStream() (arrived <-chan struct{}, release func()) {
	g := &streamGate{open: make(chan struct{}), arrived: make(chan struct{})}
	s.mu.Lock()
	s.gate = g
	s.mu.Unlock()
	return g.arrived, func() {
		g.openOnce.Do(func() { close(g.open) })
		s.mu.Lock()
		if s.gate == g {
			s.gate = nil
		}
		s.mu.Unlock()
	}
}

func (s *Server) AddWorkspace(id, kind, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spaces = append(s.spaces, &satellepb.Workspace{Id: id, Kind: kind, Name: name})
}

func (s *Server) FailMethods(substr ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failing = append([]string(nil), substr...)
}

func (s *Server) RefuseItem(method, item string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refusals = append(s.refusals, itemRefusal{method: method, item: item, err: err})
}

func (s *Server) RefuseBusy(method string, times int, after time.Duration, detail bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy = append(s.busy, busyRefusal{method: method, times: times, after: after, detail: detail})
}

func (s *Server) busyLocked(ctx context.Context, method string) error {
	for i := range s.busy {
		b := &s.busy[i]
		if b.times == 0 || !strings.Contains(method, b.method) {
			continue
		}
		if b.times > 0 {
			b.times--
		}
		secs := int64((b.after + time.Second - 1) / time.Second)
		_ = grpc.SetTrailer(ctx, metadata.Pairs("retry-after", strconv.FormatInt(secs, 10)))
		st := status.New(codes.ResourceExhausted, "database busy")
		if b.detail {
			if d, err := st.WithDetails(&errdetails.RetryInfo{RetryDelay: durationpb.New(b.after)}); err == nil {
				st = d
			}
		}
		return st.Err()
	}
	return nil
}

func itemOf(req any) string {
	switch r := req.(type) {
	case interface{ GetItemId() string }:
		return r.GetItemId()
	case *satellepb.PutAttachmentRequest:
		return r.GetAttachment().GetItemId()
	}
	return ""
}

func (s *Server) refusal(method string, req any) error {
	item := itemOf(req)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.refusals {
		if f.item == item && strings.Contains(method, f.method) {
			return f.err
		}
	}
	return nil
}

func (s *Server) SetMe(me *satellepb.GetMeResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.me = me
}

func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.calls...)
}

func (s *Server) Events(project, item string) []*chainpb.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.project(project)
	if p == nil {
		return nil
	}
	return append([]*chainpb.Event(nil), s.chains[p.Id][item]...)
}

func (s *Server) SeedItem(project string, fields map[string]any) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.project(project)
	if p == nil {
		panic(fmt.Sprintf("fakeserver: no project %q", project))
	}
	kind, _ := fields["kind"].(string)
	if len(kind) < 3 {
		panic("fakeserver: SeedItem needs a kind of at least three letters")
	}
	id := strings.ToLower(kind[:3]) + "_" + randHex(4)
	payload, err := json.Marshal(fields)
	if err != nil {
		panic(err)
	}
	e := ledger.Event{ID: "evt_" + randHex(8), Item: id, Kind: "item.created", At: time.Now().UTC(), Actor: s.me.GetId(), Payload: payload}
	if e.Hash, err = ledger.HashOf(e); err != nil {
		panic(err)
	}
	pe := wire.ToProto(e)
	pe.Seq = 1
	if s.chains[p.Id] == nil {
		s.chains[p.Id] = map[string][]*chainpb.Event{}
	}
	s.chains[p.Id][id] = []*chainpb.Event{pe}
	s.marks[p.Id]++
	for sub := range s.subs {
		if sub.project == p.Id {
			sub.send(pe)
		}
	}
	return id
}

func (s *Server) SeedEvent(project, item, kind, actor string, payload any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.project(project)
	if p == nil {
		panic(fmt.Sprintf("fakeserver: no project %q", project))
	}
	chain := s.chains[p.Id][item]
	if len(chain) == 0 {
		panic(fmt.Sprintf("fakeserver: no item %q", item))
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	e := ledger.Event{ID: "evt_" + randHex(8), Item: item, Kind: kind, At: time.Now().UTC(), Actor: actor, Payload: raw, Prev: chain[len(chain)-1].GetHash()}
	if e.Hash, err = ledger.HashOf(e); err != nil {
		panic(err)
	}
	pe := wire.ToProto(e)
	pe.Seq = int64(len(chain) + 1)
	s.chains[p.Id][item] = append(chain, pe)
	s.marks[p.Id]++
	for sub := range s.subs {
		if sub.project == p.Id {
			sub.send(pe)
		}
	}
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) Items(project string) []*satellepb.Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.project(project)
	if p == nil {
		return nil
	}
	var out []*satellepb.Item
	for _, it := range s.items[p.Id] {
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Id < out[j].Id })
	return out
}

func (s *Server) Attachments() []*satellepb.Attachment {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*satellepb.Attachment(nil), s.atts...)
}

func bearer(ctx context.Context) string {
	md, _ := metadata.FromIncomingContext(ctx)
	for _, v := range md.Get("authorization") {
		if tok, ok := strings.CutPrefix(v, "Bearer "); ok {
			return tok
		}
	}
	return ""
}

func (s *Server) authorize(ctx context.Context, method, item string) error {
	tok := bearer(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, Call{Method: method, Auth: tok, Item: item})
	if s.down {
		return status.Error(codes.Unavailable, "satelle.dev is down")
	}
	for _, f := range s.failing {
		if strings.Contains(method, f) {
			return status.Error(codes.Unavailable, "satelle.dev is failing "+method)
		}
	}
	if err := s.busyLocked(ctx, method); err != nil {
		return err
	}
	if tok != "" && s.tokens[tok] {
		return nil
	}
	for _, n := range s.nodes {
		if tok != "" && tok == n.Token && !n.ended {
			return nil
		}
	}
	return status.Error(codes.Unauthenticated, "invalid_token")
}

func (s *Server) unaryAuth(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
	if err := s.authorize(ctx, info.FullMethod, itemOf(req)); err != nil {
		return nil, err
	}
	if err := s.refusal(info.FullMethod, req); err != nil {
		return nil, err
	}
	return h(ctx, req)
}

func (s *Server) streamAuth(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) error {
	if err := s.authorize(ss.Context(), info.FullMethod, ""); err != nil {
		return err
	}
	return h(srv, ss)
}

func (s *Server) newID(prefix string) string {
	s.nextID++
	return fmt.Sprintf("%s_%04d", prefix, s.nextID)
}

func (s *Server) project(ref string) *satellepb.Project {
	for _, p := range s.projects {
		if p.Id == ref || p.Slug == ref {
			return p
		}
	}
	return nil
}

func (s *Server) projectOrNotFound(ref string) (*satellepb.Project, error) {
	p := s.project(ref)
	if p == nil {
		return nil, status.Errorf(codes.NotFound, "project %q not found", ref)
	}
	return p, nil
}

type account struct {
	satellepb.UnimplementedAccountServiceServer
	s *Server
}

func (a account) GetMe(context.Context, *satellepb.GetMeRequest) (*satellepb.GetMeResponse, error) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	return proto.Clone(a.s.me).(*satellepb.GetMeResponse), nil
}

type projects struct {
	satellepb.UnimplementedProjectServiceServer
	s *Server
}

func (p projects) ListProjects(context.Context, *satellepb.ListProjectsRequest) (*satellepb.ListProjectsResponse, error) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	out := &satellepb.ListProjectsResponse{}
	for _, pr := range p.s.projects {
		out.Projects = append(out.Projects, p.s.projectView(pr))
	}
	return out, nil
}

func (s *Server) projectView(pr *satellepb.Project) *satellepb.Project {
	out := proto.Clone(pr).(*satellepb.Project)
	out.TeamId = s.projectWS[pr.GetId()]
	if g := s.gh[pr.GetId()]; g != nil {
		for _, b := range g.bindings {
			out.Repositories = append(out.Repositories, proto.Clone(b).(*satellepb.RepositoryBinding))
		}
	}
	return out
}

func (p projects) GetProject(_ context.Context, r *satellepb.GetProjectRequest) (*satellepb.Project, error) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	pr, err := p.s.projectOrNotFound(r.GetProject())
	if err != nil {
		return nil, err
	}
	return p.s.projectView(pr), nil
}

func (p projects) CreateProject(_ context.Context, r *satellepb.CreateProjectRequest) (*satellepb.Project, error) {
	slug := strings.TrimSpace(r.GetSlug())
	if slug == "" {
		return nil, status.Error(codes.InvalidArgument, "a project needs a slug")
	}
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	if p.s.project(slug) != nil {
		return nil, status.Errorf(codes.AlreadyExists, "project slug %q already exists", slug)
	}
	name := r.GetName()
	if name == "" {
		name = slug
	}
	pr := &satellepb.Project{Id: p.s.newID("prj"), Slug: slug, Name: name, Role: "owner"}
	p.s.projects = append(p.s.projects, pr)
	ws := strings.TrimSpace(r.GetWorkspaceId())
	if ws == "" {
		ws = "wsp_personal"
	}
	p.s.projectWS[pr.Id] = ws
	return p.s.projectView(pr), nil
}

type workspaces struct {
	satellepb.UnimplementedWorkspaceServiceServer
	s *Server
}

func (w workspaces) ListWorkspaces(context.Context, *satellepb.ListWorkspacesRequest) (*satellepb.ListWorkspacesResponse, error) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	out := &satellepb.ListWorkspacesResponse{}
	for _, ws := range w.s.spaces {
		out.Workspaces = append(out.Workspaces, proto.Clone(ws).(*satellepb.Workspace))
	}
	return out, nil
}

type locations struct {
	satellepb.UnimplementedLocationServiceServer
	s *Server
}

func (l locations) RegisterLocation(context.Context, *satellepb.RegisterLocationRequest) (*satellepb.RegisterLocationResponse, error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	return &satellepb.RegisterLocationResponse{UserId: l.s.me.GetId()}, nil
}

type chain struct {
	chainpb.UnimplementedChainServer
	s *Server
}

func head(events []*chainpb.Event) string {
	if len(events) == 0 {
		return ""
	}
	return events[len(events)-1].GetHash()
}

func after(events []*chainpb.Event, hash string) ([]*chainpb.Event, bool) {
	if hash == "" {
		return events, true
	}
	for i, e := range events {
		if e.GetHash() == hash {
			return events[i+1:], true
		}
	}
	return nil, false
}

func cloneEvents(in []*chainpb.Event) []*chainpb.Event {
	out := make([]*chainpb.Event, len(in))
	for i, e := range in {
		out[i] = proto.Clone(e).(*chainpb.Event)
	}
	return out
}

func (c chain) Append(_ context.Context, r *chainpb.AppendRequest) (*chainpb.AppendResponse, error) {
	if len(r.GetEvents()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "no events")
	}
	prev := r.GetPrevHash()
	for i, e := range r.GetEvents() {
		if e.GetItemId() != r.GetItemId() {
			return nil, status.Errorf(codes.InvalidArgument, "event %d names item %q, not %q", i, e.GetItemId(), r.GetItemId())
		}
		if e.GetPrevHash() != prev {
			return nil, status.Errorf(codes.InvalidArgument, "event %d prev_hash %q does not link to %q", i, e.GetPrevHash(), prev)
		}
		if !wire.VerifyHash(e) {
			return nil, status.Errorf(codes.InvalidArgument, "event %d hash does not match its content", i)
		}
		prev = e.GetHash()
	}
	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.projectOrNotFound(r.GetProject())
	if err != nil {
		return nil, err
	}
	if s.chains[p.Id] == nil {
		s.chains[p.Id] = map[string][]*chainpb.Event{}
	}
	stored := s.chains[p.Id][r.GetItemId()]
	if h := head(stored); h != r.GetPrevHash() {
		missing, ok := after(stored, r.GetPrevHash())
		if !ok {
			missing = stored
		}
		detail := &chainpb.StaleHead{HeadHash: h, MissingCount: int64(len(missing))}
		if len(missing) > MaxMissing {
			missing = missing[:MaxMissing]
		}
		detail.Missing = cloneEvents(missing)
		st, _ := status.New(codes.FailedPrecondition, "stale head").WithDetails(detail)
		return nil, st.Err()
	}
	var appended []*chainpb.Event
	for _, e := range r.GetEvents() {
		e = proto.Clone(e).(*chainpb.Event)
		e.Seq = int64(len(stored)) + 1
		stored = append(stored, e)
		appended = append(appended, e)
	}
	s.chains[p.Id][r.GetItemId()] = stored
	s.marks[p.Id] += int64(len(appended))
	for sub := range s.subs {
		if sub.project == p.Id {
			for _, e := range appended {
				sub.send(e)
			}
		}
	}
	return &chainpb.AppendResponse{HeadHash: head(stored), Appended: cloneEvents(appended)}, nil
}

func (c chain) Read(_ context.Context, r *chainpb.ReadRequest) (*chainpb.ReadResponse, error) {
	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.projectOrNotFound(r.GetProject())
	if err != nil {
		return nil, err
	}
	events, ok := after(s.chains[p.Id][r.GetItemId()], r.GetAfterHash())
	if !ok {
		return nil, status.Errorf(codes.NotFound, "%s has no event %s", r.GetItemId(), r.GetAfterHash())
	}
	return &chainpb.ReadResponse{Events: cloneEvents(events)}, nil
}

func (c chain) Heads(_ context.Context, r *chainpb.HeadsRequest) (*chainpb.HeadsResponse, error) {
	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.projectOrNotFound(r.GetProject())
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(s.chains[p.Id]))
	for id := range s.chains[p.Id] {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	start := 0
	if r.GetPageToken() != "" {
		if start, err = strconv.Atoi(r.GetPageToken()); err != nil || start < 0 || start > len(ids) {
			return nil, status.Error(codes.InvalidArgument, "bad page token")
		}
	}
	size := int(r.GetPageSize())
	if size <= 0 {
		size = 100
	}
	end := min(start+size, len(ids))
	out := &chainpb.HeadsResponse{}
	for _, id := range ids[start:end] {
		ev := s.chains[p.Id][id]
		out.Heads = append(out.Heads, &chainpb.ItemHead{ItemId: id, HeadHash: head(ev), Seq: int64(len(ev))})
	}
	if end < len(ids) {
		out.NextPageToken = strconv.Itoa(end)
	}
	return out, nil
}

type subscriber struct {
	project string
	ch      chan *chainpb.Event
}

func (sub *subscriber) send(e *chainpb.Event) {
	select {
	case sub.ch <- proto.Clone(e).(*chainpb.Event):
	default:
	}
}

func (c chain) Subscribe(r *chainpb.SubscribeRequest, stream grpc.ServerStreamingServer[chainpb.SubscribeResponse]) error {
	s := c.s
	sub := &subscriber{ch: make(chan *chainpb.Event, 1024)}
	s.mu.Lock()
	p, err := s.projectOrNotFound(r.GetProject())
	if err != nil {
		s.mu.Unlock()
		return err
	}
	sub.project = p.Id
	for item, hash := range r.GetResume() {
		missing, _ := after(s.chains[p.Id][item], hash)
		for _, e := range missing {
			sub.send(e)
		}
	}
	s.subs[sub] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.subs, sub)
		s.mu.Unlock()
	}()
	for {
		select {
		case <-stream.Context().Done():
			return nil
		case e := <-sub.ch:
			s.mu.Lock()
			g := s.gate
			s.mu.Unlock()
			if g != nil {
				g.arrivedOnce.Do(func() { close(g.arrived) })
				select {
				case <-g.open:
				case <-stream.Context().Done():
					return nil
				}
			}
			if err := stream.Send(&chainpb.SubscribeResponse{Event: e}); err != nil {
				return err
			}
		}
	}
}

type itemsSvc struct {
	satellepb.UnimplementedItemServiceServer
	s *Server
}

func (i itemsSvc) PutItems(_ context.Context, r *satellepb.PutItemsRequest) (*satellepb.PutItemsResponse, error) {
	s := i.s
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.projectOrNotFound(r.GetProject())
	if err != nil {
		return nil, err
	}
	if s.items[p.Id] == nil {
		s.items[p.Id] = map[string]*satellepb.Item{}
	}
	for _, it := range r.GetItems() {
		s.items[p.Id][it.GetId()] = proto.Clone(it).(*satellepb.Item)
	}
	return &satellepb.PutItemsResponse{Stored: int32(len(r.GetItems()))}, nil
}

type attachments struct {
	satellepb.UnimplementedAttachmentServiceServer
	s *Server
}

func (a attachments) PutAttachment(_ context.Context, r *satellepb.PutAttachmentRequest) (*satellepb.PutAttachmentResponse, error) {
	in := r.GetAttachment()
	if in == nil || in.GetItemId() == "" || in.GetName() == "" {
		return nil, status.Error(codes.InvalidArgument, "an attachment needs an item and a name")
	}
	sum := sha256.Sum256(in.GetBody())
	sha := hex.EncodeToString(sum[:])
	if in.GetSha256() != "" && in.GetSha256() != sha {
		return nil, status.Errorf(codes.InvalidArgument, "sha256 %s does not match the body (%s)", in.GetSha256(), sha)
	}
	s := a.s
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.projectOrNotFound(in.GetProject())
	if err != nil {
		return nil, err
	}
	for _, have := range s.atts {
		if have.Project == p.Id && have.ItemId == in.GetItemId() && have.Name == in.GetName() && have.Sha256 == sha {
			return &satellepb.PutAttachmentResponse{Created: false, Sha256: sha}, nil
		}
	}
	stored := proto.Clone(in).(*satellepb.Attachment)
	stored.Project, stored.Sha256, stored.Size = p.Id, sha, int64(len(in.GetBody()))
	stored.StoredAt = timestamppb.New(time.Now())
	s.atts = append(s.atts, stored)
	return &satellepb.PutAttachmentResponse{Created: true, Sha256: sha}, nil
}

func (a attachments) GetAttachment(_ context.Context, r *satellepb.GetAttachmentRequest) (*satellepb.Attachment, error) {
	s := a.s
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.projectOrNotFound(r.GetProject())
	if err != nil {
		return nil, err
	}
	for i := len(s.atts) - 1; i >= 0; i-- {
		have := s.atts[i]
		if have.Project == p.Id && have.ItemId == r.GetItemId() && have.Name == r.GetName() &&
			(r.GetSha256() == "" || r.GetSha256() == have.Sha256) {
			return proto.Clone(have).(*satellepb.Attachment), nil
		}
	}
	return nil, status.Errorf(codes.NotFound, "no attachment %s on %s", r.GetName(), r.GetItemId())
}

func (a attachments) ListAttachmentChanges(_ context.Context, r *satellepb.ListAttachmentChangesRequest) (*satellepb.ListAttachmentChangesResponse, error) {
	s := a.s
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.projectOrNotFound(r.GetProject())
	if err != nil {
		return nil, err
	}
	start := 0
	if r.GetSinceToken() != "" {
		if start, err = strconv.Atoi(r.GetSinceToken()); err != nil || start < 0 || start > len(s.atts) {
			return nil, status.Error(codes.InvalidArgument, "bad since token")
		}
	}
	size := int(r.GetPageSize())
	if size <= 0 {
		size = 100
	}
	out := &satellepb.ListAttachmentChangesResponse{}
	i := start
	for ; i < len(s.atts) && len(out.Attachments) < size; i++ {
		if s.atts[i].Project == p.Id {
			c := proto.Clone(s.atts[i]).(*satellepb.Attachment)
			c.Body = nil
			out.Attachments = append(out.Attachments, c)
		}
	}
	out.NextToken = strconv.Itoa(i)
	return out, nil
}

func (s *Server) Watermark(project string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.project(project)
	if p == nil {
		return 0
	}
	return s.marks[p.Id]
}

func (s *Server) SetWatermarkUnimplemented(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noMark = on
}

type syncSvc struct {
	syncpb.UnimplementedSyncServiceServer
	s *Server
}

func (v syncSvc) Watermark(_ context.Context, r *syncpb.WatermarkRequest) (*syncpb.WatermarkResponse, error) {
	s := v.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.noMark {
		return nil, status.Error(codes.Unimplemented, "unknown method Watermark for service satelleserver.sync.v1.SyncService")
	}
	p, err := s.projectOrNotFound(r.GetProject())
	if err != nil {
		return nil, err
	}
	return &syncpb.WatermarkResponse{Watermark: s.marks[p.Id]}, nil
}
