package readmodel

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/wire/localpb"
)

const BoardUnavailable = "the board needs this project's .satelle configuration (workflows and [board] phases), which satelle.dev does not carry; " +
	"no checkout of it on this machine has pushed one to satelled over loopback since the partition was last written by another peer"

type Service struct {
	localpb.UnimplementedReadServiceServer
	Store   *mirror.Store
	Replica *Replica
}

func NewGRPCServer(svc *Service) *grpc.Server {
	g := grpc.NewServer(grpc.UnaryInterceptor(UnaryLoopbackOnly), grpc.StreamInterceptor(StreamLoopbackOnly),
		grpc.MaxRecvMsgSize(hosted.MaxMessageBytes), grpc.MaxSendMsgSize(hosted.MaxMessageBytes))
	localpb.RegisterReadServiceServer(g, svc)
	return g
}

var errNotLoopback = status.Error(codes.PermissionDenied, "satelled's read service answers loopback clients only")

func loopbackPeer(ctx context.Context) bool {
	p, ok := peer.FromContext(ctx)
	return ok && p.Addr != nil && mirror.LoopbackRemote(p.Addr.String())
}

func UnaryLoopbackOnly(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
	if !loopbackPeer(ctx) {
		return nil, errNotLoopback
	}
	return h(ctx, req)
}

func StreamLoopbackOnly(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, h grpc.StreamHandler) error {
	if !loopbackPeer(ss.Context()) {
		return errNotLoopback
	}
	return h(srv, ss)
}

func (s *Service) project(ctx context.Context, ref string) (mirror.DevPartition, error) {
	parts, err := s.Store.ListDevPartitions(ctx)
	if err != nil {
		return mirror.DevPartition{}, status.Error(codes.Internal, err.Error())
	}
	for _, d := range parts {
		if sameProject(ref, d.Project) {
			return d, nil
		}
	}
	return mirror.DevPartition{}, status.Errorf(codes.NotFound, "satelled mirrors no satelle.dev project %q", ref)
}

func (s *Service) ListProjects(ctx context.Context, _ *localpb.ListProjectsRequest) (*localpb.ListProjectsResponse, error) {
	parts, err := s.Store.ListDevPartitions(ctx)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	out := &localpb.ListProjectsResponse{Projects: []*localpb.Project{}, Mirror: s.Replica.Overall()}
	for _, d := range parts {
		out.Projects = append(out.Projects, &localpb.Project{Id: d.Project.ID, Slug: d.Project.Slug, Name: d.Project.Name})
	}
	return out, nil
}

func (s *Service) rows(ctx context.Context, d mirror.DevPartition, kind string) ([][]byte, error) {
	rows, err := s.Store.ListItems(ctx, d.RepoKey, kind)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return payloads(rows), nil
}

func payloads(rows []mirror.ItemRow) [][]byte {
	out := make([][]byte, len(rows))
	for i, r := range rows {
		out[i] = []byte(r.Payload)
	}
	return out
}

func (s *Service) ListStories(ctx context.Context, req *localpb.ProjectRequest) (*localpb.RowsResponse, error) {
	d, err := s.project(ctx, req.GetProject())
	if err != nil {
		return nil, err
	}
	rows, err := s.rows(ctx, d, "story")
	if err != nil {
		return nil, err
	}
	return &localpb.RowsResponse{Rows: rows, Mirror: s.Replica.Mirror(d.Partition)}, nil
}

func (s *Service) requests(ctx context.Context, d mirror.DevPartition) ([]item.Request, error) {
	rows, err := s.Store.ListItems(ctx, d.RepoKey, mirror.KindRequest)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	out := make([]item.Request, 0, len(rows))
	for _, r := range rows {
		var req item.Request
		if err := json.Unmarshal([]byte(r.Payload), &req); err != nil {
			return nil, status.Errorf(codes.Internal, "request row %s: %v", r.ID, err)
		}
		out = append(out, req)
	}
	slices.SortStableFunc(out, func(a, b item.Request) int {
		return cmp.Or(a.OpenedAt.Compare(b.OpenedAt), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (s *Service) ListRequests(ctx context.Context, req *localpb.ListRequestsRequest) (*localpb.RowsResponse, error) {
	d, err := s.project(ctx, req.GetProject())
	if err != nil {
		return nil, err
	}
	reqs, err := s.requests(ctx, d)
	if err != nil {
		return nil, err
	}
	out := &localpb.RowsResponse{Rows: [][]byte{}, Mirror: s.Replica.Mirror(d.Partition)}
	for _, r := range reqs {
		if req.GetOpen() && !r.Open() {
			continue
		}
		out.Rows = append(out.Rows, []byte(mustJSON(r)))
	}
	return out, nil
}

func (s *Service) GetRequest(ctx context.Context, req *localpb.GetRequestRequest) (*localpb.RowResponse, error) {
	d, err := s.project(ctx, req.GetProject())
	if err != nil {
		return nil, err
	}
	reqs, err := s.requests(ctx, d)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(reqs, func(r item.Request) bool { return r.ID == req.GetId() })
	if i < 0 {
		return nil, status.Errorf(codes.NotFound, "no request %s", req.GetId())
	}
	r := reqs[i]
	chain, err := storedChain(ctx, s.Store, d.RepoKey, r.Item)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	detail := item.RequestDetail{Request: r, Notes: item.RequestNotes(r, chain)}
	return &localpb.RowResponse{Row: []byte(mustJSON(detail)), Mirror: s.Replica.Mirror(d.Partition)}, nil
}

func (s *Service) ListItemEvents(ctx context.Context, req *localpb.ItemRequest) (*localpb.RowsResponse, error) {
	d, err := s.project(ctx, req.GetProject())
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.GetItem()) == "" {
		return nil, status.Error(codes.InvalidArgument, "item required")
	}
	rows, err := s.Store.ListItemsPrefix(ctx, d.RepoKey, mirror.KindLedgerEvent, req.GetItem()+"/")
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &localpb.RowsResponse{Rows: payloads(rows), Mirror: s.Replica.Mirror(d.Partition)}, nil
}

func (s *Service) GetBoard(ctx context.Context, req *localpb.ProjectRequest) (*localpb.BoardResponse, error) {
	d, err := s.project(ctx, req.GetProject())
	if err != nil {
		return nil, err
	}
	m := s.Replica.Mirror(d.Partition)
	board, asOf, ok, err := s.Store.LoopbackBoard(ctx, d.Project.Server, []string{d.Project.ID, d.Project.Slug})
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if !ok {
		return &localpb.BoardResponse{Columns: []*localpb.Column{}, UnavailableReason: BoardUnavailable, Mirror: m}, nil
	}
	stories, err := s.Store.ListItems(ctx, d.RepoKey, "story")
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	byID := make(map[string][]byte, len(stories))
	for _, r := range stories {
		byID[r.ID] = []byte(r.Payload)
	}
	out := &localpb.BoardResponse{Columns: []*localpb.Column{}, Available: true, AsOf: timestamppb.New(asOf), Mirror: m}
	for _, c := range board.Columns {
		col := &localpb.Column{Name: c.Name, Stories: [][]byte{}}
		for _, id := range c.Stories {
			if row, ok := byID[id]; ok {
				col.Stories = append(col.Stories, row)
			}
		}
		out.Columns = append(out.Columns, col)
	}
	if time.Since(asOf) > mirror.SyncPeriod {
		note := "board placement last pushed " + asOf.UTC().Format(time.RFC3339)
		m.MayBeStale = true
		m.Reason = strings.TrimPrefix(m.Reason+"; "+note, "; ")
	}
	return out, nil
}

func (s *Service) Watch(req *localpb.WatchRequest, stream grpc.ServerStreamingServer[localpb.WatchResponse]) error {
	var ids []string
	for _, ref := range req.GetProjects() {
		d, err := s.project(stream.Context(), ref)
		if err != nil {
			return err
		}
		ids = append(ids, d.Project.ID)
	}
	s.Replica.init()
	w := s.Replica.notify.subscribe(ids)
	defer s.Replica.notify.unsubscribe(w)
	for {
		select {
		case <-stream.Context().Done():
			return nil
		case <-w.overflow:
			return status.Error(codes.ResourceExhausted, "watch fell more than 16 notifications behind; watch again")
		case resp := <-w.ch:
			if err := stream.Send(resp); err != nil {
				return err
			}
		}
	}
}
