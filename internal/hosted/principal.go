package hosted

import (
	"context"
	"errors"
	"strings"

	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

func withServerIdentity(cred Credential, me *satellepb.GetMeResponse) Credential {
	if me == nil || strings.TrimSpace(me.GetId()) == "" {
		return cred
	}
	cred.DisplayName, cred.Email, cred.PrincipalID = me.GetDisplayName(), me.GetEmail(), strings.TrimSpace(me.GetId())
	return cred
}

func (c *Client) RecordIdentity(me *satellepb.GetMeResponse) error {
	cred, err := c.store.Load(c.server)
	if errors.Is(err, ErrNoCredential) {
		return nil
	}
	if err != nil {
		return err
	}
	if cred.IsSession() || cred.IsNode() {
		return nil
	}
	updated := withServerIdentity(cred, me)
	if updated == cred {
		return nil
	}
	return c.store.Save(updated)
}

func (c *Client) SyncIdentity(ctx context.Context) (*satellepb.GetMeResponse, error) {
	me, err := c.Account.GetMe(ctx, &satellepb.GetMeRequest{})
	if err != nil {
		return nil, err
	}
	if err := c.RecordIdentity(me); err != nil {
		return me, err
	}
	return me, nil
}
