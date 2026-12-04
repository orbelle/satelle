package hosted

import (
	"context"
	"testing"

	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

const stalePrincipal = "22009eec-a03d-43df-a7f0-0db515e07250"

func staleCredential(server string) Credential {
	return Credential{ServerURL: server, AccessToken: "access-1", RefreshToken: "refresh-1", PrincipalID: stalePrincipal, Email: "old@example.com", DisplayName: "Old"}
}

func currentMe() *satellepb.GetMeResponse {
	return &satellepb.GetMeResponse{Id: "usr_571bea4e2792c4da", Email: "ada@example.com", DisplayName: "Ada"}
}

func TestRecordIdentityStoresServerAnswer(t *testing.T) {
	isolateHome(t)
	t.Setenv(SessionTokenEnv, "")
	srv := fakeserver.Start(t, "access-1")
	store := (&memStore{}).with(staleCredential(srv.URL))
	c := dialT(t, srv.URL, store)
	if err := c.RecordIdentity(currentMe()); err != nil {
		t.Fatal(err)
	}
	got := store.cred
	if got.PrincipalID != "usr_571bea4e2792c4da" || got.Email != "ada@example.com" || got.DisplayName != "Ada" {
		t.Fatalf("stored %+v, want the server's identity", got)
	}
	if got.AccessToken != "access-1" || got.RefreshToken != "refresh-1" {
		t.Fatalf("tokens changed: %+v", got)
	}
}

func TestRecordIdentityUnchangedDoesNotSave(t *testing.T) {
	isolateHome(t)
	t.Setenv(SessionTokenEnv, "")
	srv := fakeserver.Start(t, "access-1")
	cred := staleCredential(srv.URL)
	cred.PrincipalID, cred.Email, cred.DisplayName = "usr_571bea4e2792c4da", "ada@example.com", "Ada"
	store := (&memStore{}).with(cred)
	c := dialT(t, srv.URL, store)
	if err := c.RecordIdentity(currentMe()); err != nil {
		t.Fatal(err)
	}
	if store.saves != 0 {
		t.Fatalf("saves = %d, want 0 for a matching identity", store.saves)
	}
}

func TestRecordIdentityEmptyIDKeepsStored(t *testing.T) {
	isolateHome(t)
	t.Setenv(SessionTokenEnv, "")
	srv := fakeserver.Start(t, "access-1")
	store := (&memStore{}).with(staleCredential(srv.URL))
	c := dialT(t, srv.URL, store)
	if err := c.RecordIdentity(&satellepb.GetMeResponse{Email: "x@example.com"}); err != nil {
		t.Fatal(err)
	}
	if store.saves != 0 || store.cred.PrincipalID != stalePrincipal {
		t.Fatalf("an answer with no id changed the credential: saves %d, %+v", store.saves, store.cred)
	}
}

func TestRecordIdentitySkipsSessionAndNode(t *testing.T) {
	isolateHome(t)
	t.Setenv(SessionTokenEnv, "")
	srv := fakeserver.Start(t, "access-1")
	for _, typ := range []string{sessionTokenType, nodeTokenType} {
		cred := staleCredential(srv.URL)
		cred.TokenType = typ
		store := (&memStore{}).with(cred)
		c := dialT(t, srv.URL, store)
		if err := c.RecordIdentity(currentMe()); err != nil {
			t.Fatal(err)
		}
		if store.saves != 0 {
			t.Fatalf("%s credential saved %d time(s)", typ, store.saves)
		}
	}
}

func TestSyncIdentityAgainstServer(t *testing.T) {
	isolateHome(t)
	t.Setenv(SessionTokenEnv, "")
	srv := fakeserver.Start(t, "access-1")
	srv.SetMe(currentMe())
	store := (&memStore{}).with(staleCredential(srv.URL))
	c := dialT(t, srv.URL, store)
	me, err := c.SyncIdentity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if me.GetId() != "usr_571bea4e2792c4da" || store.cred.PrincipalID != "usr_571bea4e2792c4da" {
		t.Fatalf("answer %v, stored %+v; want usr_571bea4e2792c4da", me, store.cred)
	}
}
