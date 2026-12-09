package hosted

import (
	"context"
	"time"

	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

func AgentCredential(server, token string) Credential {
	return Credential{
		ServerURL:   normalizeServerURL(server),
		AccessToken: token,
		TokenType:   agentTokenType,
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
	}
}

type verifyStore struct{ cred Credential }

func (s verifyStore) Load(serverURL string) (Credential, error) {
	if normalizeServerURL(serverURL) != s.cred.ServerURL {
		return Credential{}, ErrNoCredential
	}
	return s.cred, nil
}

func (verifyStore) Save(Credential) error { return nil }

func (verifyStore) Delete(string) error { return nil }

func VerifyAgentToken(ctx context.Context, server, token string) (Credential, *satellepb.GetMeResponse, error) {
	cred := AgentCredential(server, token)
	c, err := Dial(server, verifyStore{cred: cred}, Options{})
	if err != nil {
		return Credential{}, nil, err
	}
	defer c.Close()
	me, err := c.Account.GetMe(ctx, &satellepb.GetMeRequest{})
	if err != nil {
		return Credential{}, nil, Describe("AccountService.GetMe", err)
	}
	return withServerIdentity(cred, me), me, nil
}
