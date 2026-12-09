package hosted

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/wire/chainpb"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

const agentTok = "agent-tok-1"

func wantAgentRefusal(t *testing.T, what string, err error, server string) {
	t.Helper()
	var refused *AgentTokenRefusedError
	if !errors.As(err, &refused) || !errors.Is(err, ErrLoginRequired) {
		t.Fatalf("%s = %v, want an AgentTokenRefusedError that is ErrLoginRequired", what, err)
	}
	msg := err.Error()
	for _, want := range []string{server, "rejected", "sign in again", "satelle login"} {
		if !strings.Contains(msg, want) {
			t.Errorf("%s message %q does not name %q", what, msg, want)
		}
	}
	if strings.Contains(msg, agentTok) {
		t.Errorf("%s message echoes the token: %q", what, msg)
	}
}

func TestVerifyAgentTokenReturnsIdentity(t *testing.T) {
	isolateHome(t)
	t.Setenv(SessionTokenEnv, "")
	srv := fakeserver.Start(t, agentTok)
	srv.SetMe(&satellepb.GetMeResponse{Id: "usr_1", Email: "ada@example.com", DisplayName: "Ada"})
	cred, me, err := VerifyAgentToken(context.Background(), srv.URL, agentTok)
	if err != nil {
		t.Fatal(err)
	}
	if me.GetEmail() != "ada@example.com" || cred.PrincipalID != "usr_1" || cred.AccessToken != agentTok || !cred.IsAgent() {
		t.Errorf("verify = %+v, %v", cred, me)
	}
	srv.RevokeToken(agentTok)
	_, _, err = VerifyAgentToken(context.Background(), srv.URL, agentTok)
	wantAgentRefusal(t, "verify of a revoked token", err, srv.URL)
}

func TestRevokedStoredAgentTokenIsNamed(t *testing.T) {
	isolateHome(t)
	t.Setenv(SessionTokenEnv, "")
	p := newFakeProvider(t)
	srv := fakeserver.Start(t, agentTok)
	stored := AgentCredential(srv.URL, agentTok)
	if err := (FileStore{}).Save(stored); err != nil {
		t.Fatal(err)
	}
	c := dialT(t, srv.URL, DefaultStore())
	if _, err := c.Account.GetMe(context.Background(), &satellepb.GetMeRequest{}); err != nil {
		t.Fatalf("GetMe with the stored agent token: %v", err)
	}
	srv.RevokeToken(agentTok)

	_, err := c.Account.GetMe(context.Background(), &satellepb.GetMeRequest{})
	wantAgentRefusal(t, "unary GetMe", err, srv.URL)
	if d := Describe("whoami", err); d != err {
		t.Errorf("Describe rewrote the refusal: %v", d)
	}

	err = c.WithBearer(context.Background(), func(context.Context, string) (int, []byte, error) {
		return http.StatusUnauthorized, nil, nil
	})
	wantAgentRefusal(t, "WithBearer", err, srv.URL)

	stream, err := c.Chain.Subscribe(context.Background(), &chainpb.SubscribeRequest{Project: "shared"})
	if err == nil {
		_, err = stream.Recv()
	}
	wantAgentRefusal(t, "Chain.Subscribe", err, srv.URL)

	if n := len(p.refreshes()); n != 0 {
		t.Errorf("an agent token was refreshed %d time(s)", n)
	}
	got, err := (FileStore{}).Load(srv.URL)
	if err != nil || got != stored {
		t.Errorf("stored credential changed: %+v, %v; want %+v", got, err, stored)
	}
}
