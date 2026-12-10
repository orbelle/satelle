package localchain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/wire"
	"github.com/bobmcallan/satelle/internal/wire/chainpb"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

const (
	defaultPageSize = 200
	maxPageSize     = 1000
	maxMissing      = 100
)

type Service struct {
	chainpb.UnimplementedChainServer
	satellepb.UnimplementedItemServiceServer
	satellepb.UnimplementedAttachmentServiceServer

	Store    *mirror.Store
	OnChange func(topic string)
	Log      func(format string, args ...any)
	Now      func() time.Time
}

func Register(g *grpc.Server, s *Service) {
	chainpb.RegisterChainServer(g, s)
	satellepb.RegisterItemServiceServer(g, s)
	satellepb.RegisterAttachmentServiceServer(g, s)
}

func Dispatch(grpcSrv http.Handler, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor == 2 && strings.HasPrefix(r.Header.Get("Content-Type"), "application/grpc") {
			grpcSrv.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func partition(project string) (string, error) {
	key := strings.TrimSpace(project)
	if key == "" {
		return "", status.Error(codes.InvalidArgument, "project (this checkout's repo key) is required")
	}
	if mirror.IsReadModelKey(key) {
		return "", status.Error(codes.PermissionDenied, mirror.ErrReadModelPartition.Error())
	}
	return key, nil
}

func (s *Service) fail(op string, err error) error {
	switch {
	case errors.Is(err, mirror.ErrReadModelPartition):
		return status.Error(codes.PermissionDenied, err.Error())
	case errors.Is(err, mirror.ErrPartitionUnknown):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, mirror.ErrChainLinks), errors.Is(err, mirror.ErrNoEvents):
		return status.Error(codes.InvalidArgument, err.Error())
	}
	if s.Log != nil {
		s.Log("localchain: %s: %v", op, err)
	}
	return status.Error(codes.Internal, err.Error())
}

func (s *Service) changed(ctx context.Context, key string, now time.Time) {
	if _, err := s.Store.TouchPush(ctx, key, "", now, true); err != nil && s.Log != nil {
		s.Log("localchain: touch %s: %v", key, err)
	}
	if err := s.Store.MarkFresh(ctx, key, now); err != nil && s.Log != nil {
		s.Log("localchain: mark %s fresh: %v", key, err)
	}
	if s.OnChange != nil {
		for _, topic := range mirror.ChangedTopics {
			s.OnChange(topic)
		}
	}
}

func (s *Service) seeded(ctx context.Context, op, key string) error {
	seeded, err := s.Store.PartitionSeeded(ctx, key)
	if err != nil {
		return s.fail(op, err)
	}
	if !seeded {
		return s.fail(op, mirror.PartitionUnknown(key))
	}
	return nil
}

func protos(events []ledger.Event, first int) []*chainpb.Event {
	out := wire.ToProtos(events)
	for i, e := range out {
		e.Seq = int64(first + i)
	}
	return out
}

func (s *Service) Append(ctx context.Context, r *chainpb.AppendRequest) (*chainpb.AppendResponse, error) {
	key, err := partition(r.GetProject())
	if err != nil {
		return nil, err
	}
	if len(r.GetEvents()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "no events")
	}
	now := s.now()
	res, err := s.Store.AppendChain(ctx, key, r.GetItemId(), r.GetPrevHash(), wire.FromProtos(r.GetEvents()), now)
	if err != nil {
		return nil, s.fail("Chain.Append", err)
	}
	if st := res.Stale; st != nil {
		missing := st.Missing
		detail := &chainpb.StaleHead{HeadHash: st.Head, MissingCount: int64(len(missing))}
		first := res.First - len(missing)
		if len(missing) > maxMissing {
			missing = missing[:maxMissing]
		}
		detail.Missing = protos(missing, first)
		sts, derr := status.New(codes.FailedPrecondition, "stale head: "+r.GetItemId()+" ends at "+st.Head+", not "+r.GetPrevHash()).WithDetails(detail)
		if derr != nil {
			return nil, status.Error(codes.Internal, derr.Error())
		}
		return nil, sts.Err()
	}
	s.changed(ctx, key, now)
	return &chainpb.AppendResponse{HeadHash: res.Head, Appended: protos(wire.FromProtos(r.GetEvents()), res.First)}, nil
}

func (s *Service) Read(ctx context.Context, r *chainpb.ReadRequest) (*chainpb.ReadResponse, error) {
	key, err := partition(r.GetProject())
	if err != nil {
		return nil, err
	}
	chain, err := s.Store.LocalChain(ctx, key, r.GetItemId())
	if err != nil {
		return nil, s.fail("Chain.Read", err)
	}
	if len(chain) == 0 {
		return nil, status.Errorf(codes.NotFound, "satelled holds no chain %s in %s", r.GetItemId(), key)
	}
	tail, ok := mirror.ChainAfter(chain, r.GetAfterHash())
	if !ok {
		return nil, status.Errorf(codes.NotFound, "%s has no event %s", r.GetItemId(), r.GetAfterHash())
	}
	return &chainpb.ReadResponse{Events: protos(tail, len(chain)-len(tail)+1)}, nil
}

func pageSize(n int32) int {
	switch {
	case n <= 0:
		return defaultPageSize
	case n > maxPageSize:
		return maxPageSize
	}
	return int(n)
}

func (s *Service) Heads(ctx context.Context, r *chainpb.HeadsRequest) (*chainpb.HeadsResponse, error) {
	key, err := partition(r.GetProject())
	if err != nil {
		return nil, err
	}
	if err := s.seeded(ctx, "Chain.Heads", key); err != nil {
		return nil, err
	}
	heads, err := s.Store.ChainHeads(ctx, key)
	if err != nil {
		return nil, s.fail("Chain.Heads", err)
	}
	start := 0
	if token := r.GetPageToken(); token != "" {
		start = sort.Search(len(heads), func(i int) bool { return heads[i].Item > token })
	}
	end := min(start+pageSize(r.GetPageSize()), len(heads))
	out := &chainpb.HeadsResponse{}
	for _, h := range heads[start:end] {
		out.Heads = append(out.Heads, &chainpb.ItemHead{ItemId: h.Item, HeadHash: h.Hash, Seq: int64(h.Seq)})
	}
	if end < len(heads) {
		out.NextPageToken = heads[end-1].Item
	}
	return out, nil
}

var itemKinds = []string{"story", "task", "execution", "queue"}

func (s *Service) PutItems(ctx context.Context, r *satellepb.PutItemsRequest) (*satellepb.PutItemsResponse, error) {
	key, err := partition(r.GetProject())
	if err != nil {
		return nil, err
	}
	rows := map[string][]mirror.ItemRow{}
	for _, in := range r.GetItems() {
		var it item.Item
		if err := json.Unmarshal(in.GetRecord(), &it); err != nil || it.ID == "" {
			return nil, status.Errorf(codes.InvalidArgument, "item %q: record is not a folded item", in.GetId())
		}
		b, err := json.Marshal(mirror.RowOf(it))
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		kind := mirror.RowKind(it)
		rows[kind] = append(rows[kind], mirror.ItemRow{ID: it.ID, Payload: string(b)})
	}
	if err := s.seeded(ctx, "ItemService.PutItems", key); err != nil {
		return nil, err
	}
	var merge []mirror.KindRows
	for _, kind := range itemKinds {
		if len(rows[kind]) > 0 {
			merge = append(merge, mirror.KindRows{Kind: kind, Items: rows[kind]})
		}
	}
	now := s.now()
	if len(merge) > 0 {
		if err := s.Store.ApplySnapshot(ctx, key, nil, merge, now, true); err != nil {
			return nil, s.fail("ItemService.PutItems", err)
		}
		s.changed(ctx, key, now)
	}
	return &satellepb.PutItemsResponse{Stored: int32(len(r.GetItems()))}, nil
}

func (s *Service) PutAttachment(ctx context.Context, r *satellepb.PutAttachmentRequest) (*satellepb.PutAttachmentResponse, error) {
	in := r.GetAttachment()
	if in == nil || in.GetItemId() == "" || in.GetName() == "" {
		return nil, status.Error(codes.InvalidArgument, "an attachment needs an item and a name")
	}
	key, err := partition(in.GetProject())
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(in.GetBody())
	sha := hex.EncodeToString(sum[:])
	if in.GetSha256() != "" && in.GetSha256() != sha {
		return nil, status.Errorf(codes.InvalidArgument, "sha256 %s does not match the body (%s)", in.GetSha256(), sha)
	}
	created, err := s.Store.PutAttachment(ctx, key, mirror.Blob{
		Item: in.GetItemId(), Name: in.GetName(), SHA256: sha, MediaType: in.GetMediaType(), Body: in.GetBody(),
	}, s.now())
	if err != nil {
		return nil, s.fail("AttachmentService.PutAttachment", err)
	}
	return &satellepb.PutAttachmentResponse{Created: created, Sha256: sha}, nil
}

func attachment(key string, b mirror.Blob) *satellepb.Attachment {
	return &satellepb.Attachment{
		Project: key, ItemId: b.Item, Name: b.Name, Sha256: b.SHA256, Size: b.Size,
		MediaType: b.MediaType, Body: b.Body, StoredAt: timestamppb.New(b.StoredAt),
	}
}

func (s *Service) GetAttachment(ctx context.Context, r *satellepb.GetAttachmentRequest) (*satellepb.Attachment, error) {
	key, err := partition(r.GetProject())
	if err != nil {
		return nil, err
	}
	b, ok, err := s.Store.GetAttachment(ctx, key, r.GetItemId(), r.GetName(), r.GetSha256())
	if err != nil {
		return nil, s.fail("AttachmentService.GetAttachment", err)
	}
	if !ok {
		return nil, status.Errorf(codes.NotFound, "no attachment %s on %s", r.GetName(), r.GetItemId())
	}
	return attachment(key, b), nil
}

func (s *Service) ListAttachmentChanges(ctx context.Context, r *satellepb.ListAttachmentChangesRequest) (*satellepb.ListAttachmentChangesResponse, error) {
	key, err := partition(r.GetProject())
	if err != nil {
		return nil, err
	}
	var since int64
	if t := r.GetSinceToken(); t != "" {
		if since, err = strconv.ParseInt(t, 10, 64); err != nil || since < 0 {
			return nil, status.Error(codes.InvalidArgument, "bad since token")
		}
	}
	size := pageSize(r.GetPageSize())
	blobs, err := s.Store.ListAttachments(ctx, key, since, size)
	if err != nil {
		return nil, s.fail("AttachmentService.ListAttachmentChanges", err)
	}
	out := &satellepb.ListAttachmentChangesResponse{}
	for _, b := range blobs {
		out.Attachments = append(out.Attachments, attachment(key, b))
	}
	if len(blobs) == size {
		out.NextToken = strconv.FormatInt(blobs[len(blobs)-1].Token, 10)
	}
	return out, nil
}
