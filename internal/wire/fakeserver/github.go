package fakeserver

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

type github struct {
	repo     string
	bindings []*satellepb.RepositoryBinding
	reviews  []*satellepb.PublishReviewRequest
	statuses []*satellepb.PublishStatusRequest
	events   []*satellepb.PullRequestEvent
	refuse   string
}

func (s *Server) RefuseStatuses(project, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.project(project)
	if p == nil || s.gh[p.Id] == nil {
		panic("fakeserver: RefuseStatuses on a project with no GitHub binding: " + project)
	}
	s.gh[p.Id].refuse = message
}

func (s *Server) BindGitHub(project, repo string) {
	s.BindGitHubVia(project, repo, 1)
}

func (s *Server) BindGitHubVia(project, repo string, installationID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.project(project)
	if p == nil {
		panic("fakeserver: BindGitHub on unknown project " + project)
	}
	if s.gh == nil {
		s.gh = map[string]*github{}
	}
	s.installs[repo] = installationID
	g := s.gh[p.Id]
	if g == nil {
		g = &github{repo: repo}
		s.gh[p.Id] = g
	}
	for _, b := range g.bindings {
		if b.Repository == repo {
			b.InstallationId = installationID
			return
		}
	}
	g.bindings = append(g.bindings, &satellepb.RepositoryBinding{Repository: repo, InstallationId: installationID})
}

func (s *Server) SeedPullRequestEvent(project string, ev *satellepb.PullRequestEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.gh[s.project(project).GetId()]
	if g == nil {
		panic("fakeserver: SeedPullRequestEvent on a project with no GitHub binding")
	}
	e := proto.Clone(ev).(*satellepb.PullRequestEvent)
	if e.Repository == "" {
		e.Repository = g.repo
	}
	g.events = append(g.events, e)
}

func (s *Server) PublishedReviews(project string) []*satellepb.PublishReviewRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g := s.gh[s.project(project).GetId()]; g != nil {
		return append([]*satellepb.PublishReviewRequest(nil), g.reviews...)
	}
	return nil
}

func (s *Server) PublishedStatuses(project string) []*satellepb.PublishStatusRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g := s.gh[s.project(project).GetId()]; g != nil {
		return append([]*satellepb.PublishStatusRequest(nil), g.statuses...)
	}
	return nil
}

var errItemRequired = status.Error(codes.InvalidArgument, "item_id is required: the server resolves the repository from the item")

type githubSvc struct {
	satellepb.UnimplementedGitHubServiceServer
	s *Server
}

func (s *Server) bound(project string) (*github, error) {
	p, err := s.projectOrNotFound(project)
	if err != nil {
		return nil, err
	}
	g := s.gh[p.Id]
	if g == nil || len(g.bindings) == 0 {
		return nil, status.Errorf(codes.FailedPrecondition, "project %s has no GitHub binding: install the satelle GitHub app on its repository", p.Slug)
	}
	return g, nil
}

func (h githubSvc) PublishReview(_ context.Context, r *satellepb.PublishReviewRequest) (*satellepb.PublishReviewResponse, error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	if strings.TrimSpace(r.GetItemId()) == "" {
		return nil, errItemRequired
	}
	g, err := h.s.bound(r.GetProject())
	if err != nil {
		return nil, err
	}
	g.reviews = append(g.reviews, proto.Clone(r).(*satellepb.PublishReviewRequest))
	id := int64(len(g.reviews))
	return &satellepb.PublishReviewResponse{
		ReviewId:   id,
		HtmlUrl:    fmt.Sprintf("https://github.com/%s/pull/%d#pullrequestreview-%d", g.repo, r.GetPullNumber(), id),
		Repository: g.repo,
	}, nil
}

func (h githubSvc) PublishStatus(_ context.Context, r *satellepb.PublishStatusRequest) (*satellepb.PublishStatusResponse, error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	if strings.TrimSpace(r.GetItemId()) == "" {
		return nil, errItemRequired
	}
	g, err := h.s.bound(r.GetProject())
	if err != nil {
		return nil, err
	}
	if g.refuse != "" {
		return nil, status.Error(codes.FailedPrecondition, g.refuse)
	}
	g.statuses = append(g.statuses, proto.Clone(r).(*satellepb.PublishStatusRequest))
	return &satellepb.PublishStatusResponse{StatusId: int64(len(g.statuses)), Repository: g.repo}, nil
}

func (h githubSvc) ListPullRequestEvents(_ context.Context, r *satellepb.ListPullRequestEventsRequest) (*satellepb.ListPullRequestEventsResponse, error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	g, err := h.s.bound(r.GetProject())
	if err != nil {
		return nil, err
	}
	from := 0
	if t := r.GetSinceToken(); t != "" {
		if from, err = strconv.Atoi(t); err != nil || from < 0 || from > len(g.events) {
			return nil, status.Errorf(codes.InvalidArgument, "bad since_token %q", t)
		}
	}
	size := int(r.GetPageSize())
	if size <= 0 {
		size = 100
	}
	to := min(from+size, len(g.events))
	out := &satellepb.ListPullRequestEventsResponse{NextToken: strconv.Itoa(to)}
	for _, e := range g.events[from:to] {
		out.Events = append(out.Events, proto.Clone(e).(*satellepb.PullRequestEvent))
	}
	return out, nil
}

// RepositoryBindings is the repositories the fake records bound to project,
// for a test to read what a bind or unbind changed.
func (s *Server) RepositoryBindings(project string) []*satellepb.RepositoryBinding {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*satellepb.RepositoryBinding
	if g := s.gh[s.project(project).GetId()]; g != nil {
		for _, b := range g.bindings {
			out = append(out, proto.Clone(b).(*satellepb.RepositoryBinding))
		}
	}
	return out
}

// holder is the id of the project holding repo, or "" when none does.
func (s *Server) holder(repo string) string {
	for id, g := range s.gh {
		for _, b := range g.bindings {
			if b.Repository == repo {
				return id
			}
		}
	}
	return ""
}

func (s *Server) slugOf(id string) string {
	for _, p := range s.projects {
		if p.Id == id {
			return p.Slug
		}
	}
	return ""
}

func (s *Server) unbindRepo(id, repo string) {
	g := s.gh[id]
	kept := g.bindings[:0]
	for _, b := range g.bindings {
		if b.Repository != repo {
			kept = append(kept, b)
		}
	}
	g.bindings = kept
	if g.repo == repo && len(kept) > 0 {
		g.repo = kept[0].Repository
	}
}

func errNotAdmin(ws string) error {
	return status.Errorf(codes.PermissionDenied, "only admins of workspace %s may bind its projects' repositories", ws)
}

func (h githubSvc) BindRepository(ctx context.Context, r *satellepb.BindRepositoryRequest) (*satellepb.BindRepositoryResponse, error) {
	tok := bearer(ctx)
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	target, err := h.s.projectOrNotFound(r.GetProject())
	if err != nil {
		return nil, err
	}
	repo := r.GetRepository()
	inst, ok := h.s.installs[repo]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "repository %s: the satelle GitHub app is not installed on it", repo)
	}
	ws := h.s.projectWS[target.Id]
	if !h.s.wsAdmins[ws][tok] {
		return nil, errNotAdmin(ws)
	}
	held := h.s.holder(repo)
	if held != "" && h.s.projectWS[held] != ws {
		return nil, status.Errorf(codes.FailedPrecondition, "repository %s is held by project %s of workspace %s; unbind it there", repo, h.s.slugOf(held), h.s.projectWS[held])
	}
	out := &satellepb.BindRepositoryResponse{Repository: repo, Project: target.Slug, PreviousProject: h.s.slugOf(held), InstallationId: inst}
	if held == target.Id {
		return out, nil
	}
	if held != "" {
		h.s.unbindRepo(held, repo)
	}
	g := h.s.gh[target.Id]
	if g == nil {
		g = &github{repo: repo}
		h.s.gh[target.Id] = g
	}
	if len(g.bindings) == 0 {
		g.repo = repo
	}
	g.bindings = append(g.bindings, &satellepb.RepositoryBinding{Repository: repo, InstallationId: inst})
	return out, nil
}

func (h githubSvc) UnbindRepository(ctx context.Context, r *satellepb.UnbindRepositoryRequest) (*satellepb.UnbindRepositoryResponse, error) {
	tok := bearer(ctx)
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	repo := r.GetRepository()
	inst, ok := h.s.installs[repo]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "repository %s: the satelle GitHub app is not installed on it", repo)
	}
	held := h.s.holder(repo)
	if held == "" {
		return nil, status.Errorf(codes.NotFound, "repository %s is bound to no project", repo)
	}
	if ws := h.s.projectWS[held]; !h.s.wsAdmins[ws][tok] {
		return nil, errNotAdmin(ws)
	}
	h.s.unbindRepo(held, repo)
	return &satellepb.UnbindRepositoryResponse{Repository: repo, PreviousProject: h.s.slugOf(held), InstallationId: inst}, nil
}
