package fakeserver

import (
	"context"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

type agentsSvc struct {
	satellepb.UnimplementedAgentServiceServer
	s *Server
}

func (s *Server) agentAdmin(ctx context.Context, ws string) error {
	if strings.TrimSpace(ws) == "" {
		return status.Error(codes.InvalidArgument, "a workspace is required")
	}
	if !s.wsAdmins[ws][bearer(ctx)] {
		return status.Errorf(codes.PermissionDenied, "only admins of workspace %s may manage its agents", ws)
	}
	return nil
}

func (a agentsSvc) CreateAgent(ctx context.Context, r *satellepb.CreateAgentRequest) (*satellepb.CreateAgentResponse, error) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	ws := r.GetWorkspace()
	if err := a.s.agentAdmin(ctx, ws); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(r.GetName())
	if name == "" {
		return nil, status.Error(codes.InvalidArgument, "an agent needs a name")
	}
	if r.GetReadOnly() && (r.GetSync() || r.GetStoryList()) {
		return nil, status.Error(codes.InvalidArgument, "read_only is not with sync or story_list")
	}
	ttl := r.GetTtlDays()
	if ttl == 0 {
		ttl = 30
	}
	if ttl < 1 || ttl > 90 {
		return nil, status.Errorf(codes.InvalidArgument, "ttl_days %d is outside 1 to 90", ttl)
	}
	var projects []string
	for _, ref := range r.GetProjects() {
		p, err := a.s.projectOrNotFound(ref)
		if err != nil {
			return nil, err
		}
		if a.s.projectWS[p.Id] != ws {
			return nil, status.Errorf(codes.InvalidArgument, "project %s is not in workspace %s", ref, ws)
		}
		projects = append(projects, p.Slug)
	}
	ag := &satellepb.Agent{
		Id: a.s.newID("agt"), Workspace: ws, Name: name, Projects: projects,
		Sync: r.GetSync(), StoryList: r.GetStoryList(), ReadOnly: r.GetReadOnly(),
		ExpiresAt: timestamppb.New(time.Now().Add(time.Duration(ttl) * 24 * time.Hour)),
	}
	tok := "sat_agent_" + randHex(16)
	a.s.agents = append(a.s.agents, ag)
	if a.s.agentToks == nil {
		a.s.agentToks = map[string]string{}
	}
	a.s.agentToks[ag.Id] = tok
	return &satellepb.CreateAgentResponse{Agent: proto.Clone(ag).(*satellepb.Agent), Token: tok}, nil
}

func (s *Server) resolveAgent(ws, ref string) (*satellepb.Agent, error) {
	var named []*satellepb.Agent
	for _, ag := range s.agents {
		if ag.Workspace != ws {
			continue
		}
		if ag.Id == ref {
			return ag, nil
		}
		if ag.Name == ref {
			named = append(named, ag)
		}
	}
	switch len(named) {
	case 0:
		return nil, status.Errorf(codes.NotFound, "agent %q not found in workspace %s", ref, ws)
	case 1:
		return named[0], nil
	}
	return nil, status.Errorf(codes.FailedPrecondition, "%d agents are named %q; name it by id", len(named), ref)
}

func (a agentsSvc) TrustAgent(ctx context.Context, r *satellepb.TrustAgentRequest) (*satellepb.AgentTrust, error) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	ws := r.GetWorkspace()
	if err := a.s.agentAdmin(ctx, ws); err != nil {
		return nil, err
	}
	ag, err := a.s.resolveAgent(ws, strings.TrimSpace(r.GetAgent()))
	if err != nil {
		return nil, err
	}
	if !ag.ReadOnly {
		return nil, status.Errorf(codes.FailedPrecondition, "agent %s is not read-only; only a read-only agent is trusted", ag.Id)
	}
	if !strings.HasPrefix(r.GetIssuer(), "https://") {
		return nil, status.Errorf(codes.InvalidArgument, "issuer %q is not an https issuer", r.GetIssuer())
	}
	if strings.TrimSpace(r.GetSubject()) == "" || strings.TrimSpace(r.GetAudience()) == "" {
		return nil, status.Error(codes.InvalidArgument, "a trust needs a subject and an audience")
	}
	tr := &satellepb.AgentTrust{
		Id: a.s.newID("atr"), Workspace: ws, Agent: ag.Id,
		Issuer: r.GetIssuer(), Subject: r.GetSubject(), Audience: r.GetAudience(),
		CreatedAt: timestamppb.Now(),
	}
	a.s.trusts = append(a.s.trusts, tr)
	return proto.Clone(tr).(*satellepb.AgentTrust), nil
}

func (a agentsSvc) ListAgentTrusts(ctx context.Context, r *satellepb.ListAgentTrustsRequest) (*satellepb.ListAgentTrustsResponse, error) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	ws := r.GetWorkspace()
	if err := a.s.agentAdmin(ctx, ws); err != nil {
		return nil, err
	}
	out := &satellepb.ListAgentTrustsResponse{}
	for _, tr := range a.s.trusts {
		if tr.Workspace == ws {
			out.Trusts = append(out.Trusts, proto.Clone(tr).(*satellepb.AgentTrust))
		}
	}
	return out, nil
}

func (s *Server) Agents() []*satellepb.Agent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*satellepb.Agent, len(s.agents))
	for i, ag := range s.agents {
		out[i] = proto.Clone(ag).(*satellepb.Agent)
	}
	return out
}

func (s *Server) AgentToken(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.agentToks[id]
}

func (s *Server) AgentTrusts() []*satellepb.AgentTrust {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*satellepb.AgentTrust, len(s.trusts))
	for i, tr := range s.trusts {
		out[i] = proto.Clone(tr).(*satellepb.AgentTrust)
	}
	return out
}
