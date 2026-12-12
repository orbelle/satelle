package fakeserver_test

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

func agentSetup(t *testing.T) (*fakeserver.Server, satellepb.AgentServiceClient, func(tok string) context.Context) {
	t.Helper()
	srv := fakeserver.Start(t, "tok", "other")
	conn, err := grpc.NewClient(srv.URL[len("http://"):], grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	as := func(tok string) context.Context {
		return metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+tok)
	}
	if _, err := satellepb.NewProjectServiceClient(conn).CreateProject(as("tok"), &satellepb.CreateProjectRequest{Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}
	srv.SetWorkspaceAdmins("wsp_personal", "tok")
	return srv, satellepb.NewAgentServiceClient(conn), as
}

func wantCode(t *testing.T, err error, code codes.Code) {
	t.Helper()
	if status.Code(err) != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
}

func TestCreateAgent(t *testing.T) {
	srv, c, as := agentSetup(t)
	r, err := c.CreateAgent(as("tok"), &satellepb.CreateAgentRequest{Workspace: "wsp_personal", Name: "ci", Projects: []string{"alpha"}, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	ag := r.GetAgent()
	if !ag.GetReadOnly() || ag.GetName() != "ci" || len(ag.GetProjects()) != 1 || ag.GetProjects()[0] != "alpha" {
		t.Fatalf("agent = %v", ag)
	}
	if d := time.Until(ag.GetExpiresAt().AsTime()); d < 29*24*time.Hour || d > 30*24*time.Hour {
		t.Fatalf("default expiry %v from now, want 30 days", d)
	}
	if r.GetToken() == "" || r.GetToken() != srv.AgentToken(ag.GetId()) {
		t.Fatalf("token %q is not the stored token", r.GetToken())
	}
	for _, bad := range []*satellepb.CreateAgentRequest{
		{Workspace: "wsp_personal", Name: "x", ReadOnly: true, Sync: true},
		{Workspace: "wsp_personal", Name: "x", ReadOnly: true, StoryList: true},
		{Workspace: "wsp_personal", Name: "x", TtlDays: 91},
		{Workspace: "wsp_personal", Name: "x", TtlDays: -1},
		{Workspace: "wsp_other", Name: "x", Projects: []string{"alpha"}},
	} {
		if bad.Workspace == "wsp_other" {
			srv.SetWorkspaceAdmins("wsp_other", "tok")
		}
		_, err := c.CreateAgent(as("tok"), bad)
		wantCode(t, err, codes.InvalidArgument)
	}
	_, err = c.CreateAgent(as("tok"), &satellepb.CreateAgentRequest{Workspace: "wsp_personal", Name: "x", Projects: []string{"nope"}})
	wantCode(t, err, codes.NotFound)
	_, err = c.CreateAgent(as("other"), &satellepb.CreateAgentRequest{Workspace: "wsp_personal", Name: "x"})
	wantCode(t, err, codes.PermissionDenied)
	if n := len(srv.Agents()); n != 1 {
		t.Fatalf("%d agents stored, want 1", n)
	}
}

func TestTrustAgentAndListTrusts(t *testing.T) {
	srv, c, as := agentSetup(t)
	ro, err := c.CreateAgent(as("tok"), &satellepb.CreateAgentRequest{Workspace: "wsp_personal", Name: "ci", ReadOnly: true, TtlDays: 7})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateAgent(as("tok"), &satellepb.CreateAgentRequest{Workspace: "wsp_personal", Name: "box", Sync: true}); err != nil {
		t.Fatal(err)
	}
	req := func(agent string) *satellepb.TrustAgentRequest {
		return &satellepb.TrustAgentRequest{Workspace: "wsp_personal", Agent: agent, Issuer: "https://issuer.example", Subject: "repo:o/r:ref:refs/heads/main", Audience: "https://satelle.dev"}
	}
	byName, err := c.TrustAgent(as("tok"), req("ci"))
	if err != nil {
		t.Fatal(err)
	}
	byID, err := c.TrustAgent(as("tok"), req(ro.GetAgent().GetId()))
	if err != nil {
		t.Fatal(err)
	}
	if byName.GetAgent() != ro.GetAgent().GetId() || byID.GetAgent() != ro.GetAgent().GetId() {
		t.Fatalf("trusts name agents %s and %s, want %s", byName.GetAgent(), byID.GetAgent(), ro.GetAgent().GetId())
	}
	_, err = c.TrustAgent(as("tok"), req("box"))
	wantCode(t, err, codes.FailedPrecondition)
	_, err = c.TrustAgent(as("tok"), req("nobody"))
	wantCode(t, err, codes.NotFound)
	bad := req("ci")
	bad.Issuer = "http://issuer.example"
	_, err = c.TrustAgent(as("tok"), bad)
	wantCode(t, err, codes.InvalidArgument)
	_, err = c.TrustAgent(as("other"), req("ci"))
	wantCode(t, err, codes.PermissionDenied)

	list, err := c.ListAgentTrusts(as("tok"), &satellepb.ListAgentTrustsRequest{Workspace: "wsp_personal"})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.GetTrusts()) != 2 || list.GetTrusts()[0].GetId() != byName.GetId() || list.GetTrusts()[1].GetId() != byID.GetId() {
		t.Fatalf("trusts = %v", list.GetTrusts())
	}
	if len(srv.AgentTrusts()) != 2 {
		t.Fatalf("stored trusts = %v", srv.AgentTrusts())
	}
	_, err = c.ListAgentTrusts(as("other"), &satellepb.ListAgentTrustsRequest{Workspace: "wsp_personal"})
	wantCode(t, err, codes.PermissionDenied)
}
