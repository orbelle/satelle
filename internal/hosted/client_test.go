package hosted

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

type memStore struct {
	cred  Credential
	set   bool
	saves int
}

func (m *memStore) Load(string) (Credential, error) {
	if !m.set {
		return Credential{}, ErrNoCredential
	}
	return m.cred, nil
}
func (m *memStore) Save(c Credential) error     { m.cred, m.set = c, true; m.saves++; return nil }
func (m *memStore) Delete(string) error         { m.set = false; return nil }
func (m *memStore) with(c Credential) *memStore { m.cred, m.set = c, true; return m }

func dialT(t *testing.T, server string, store Store) *Client {
	t.Helper()
	c, err := Dial(server, store, Options{HTTP: guardedClient(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func authsOf(srv *fakeserver.Server) []string {
	var out []string
	for _, c := range srv.Calls() {
		out = append(out, c.Auth)
	}
	return out
}

func TestStoredTokenIsTheBearer(t *testing.T) {
	isolateHome(t)
	t.Setenv(SessionTokenEnv, "")
	srv := fakeserver.Start(t, "access-1")
	c := dialT(t, srv.URL, (&memStore{}).with(Credential{ServerURL: srv.URL, AccessToken: "access-1"}))
	me, err := c.Account.GetMe(context.Background(), &satellepb.GetMeRequest{})
	if err != nil || me.GetEmail() != "ada@example.com" {
		t.Fatalf("GetMe = %v, %v", me, err)
	}
	if got := authsOf(srv); len(got) != 1 || got[0] != "access-1" {
		t.Errorf("bearers = %v, want [access-1]", got)
	}
}

func TestSessionTokenWinsAndIsNotRefreshed(t *testing.T) {
	isolateHome(t)
	p := newFakeProvider(t)
	srv := fakeserver.Start(t, "session-tok")
	if err := (FileStore{}).Save(p.credential(srv.URL)); err != nil {
		t.Fatal(err)
	}
	t.Setenv(SessionTokenEnv, "session-tok")
	c := dialT(t, srv.URL, DefaultStore())
	if _, err := c.Account.GetMe(context.Background(), &satellepb.GetMeRequest{}); err != nil {
		t.Fatal(err)
	}
	if got := authsOf(srv); got[0] != "session-tok" {
		t.Errorf("bearer = %q, want the session token", got[0])
	}
	srv.RevokeToken("session-tok")
	_, err := c.Account.GetMe(context.Background(), &satellepb.GetMeRequest{})
	if !errors.Is(err, ErrSessionTokenRefused) {
		t.Errorf("refused session token = %v, want ErrSessionTokenRefused", err)
	}
	if n := len(p.refreshes()); n != 0 {
		t.Errorf("a session token was refreshed %d time(s)", n)
	}
}

func TestUnauthenticatedRefreshesOnceAndRetries(t *testing.T) {
	isolateHome(t)
	t.Setenv(SessionTokenEnv, "")
	p := newFakeProvider(t)
	srv := fakeserver.Start(t, "access-2")
	store := (&memStore{}).with(p.credential(srv.URL))
	c := dialT(t, srv.URL, store)
	if _, err := c.Projects.ListProjects(context.Background(), &satellepb.ListProjectsRequest{}); err != nil {
		t.Fatalf("ListProjects after refresh: %v", err)
	}
	p.wantRefresh(t, 0, "refresh-1")
	if store.cred.AccessToken != "access-2" || store.cred.RefreshToken != "refresh-2" || store.cred.TokenEndpoint != p.tokenURL() {
		t.Errorf("persisted %+v, want the rotated pair with the token endpoint kept", store.cred)
	}
	if got := authsOf(srv); len(got) != 3 || got[0] != "access-1" || got[1] != "access-2" || got[2] != "access-2" {
		t.Errorf("bearers = %v, want the refused token, then the rotated one for the identity and the retry", got)
	}

	srv.RevokeToken("access-2")
	_, err := c.Projects.ListProjects(context.Background(), &satellepb.ListProjectsRequest{})
	if !errors.Is(err, ErrLoginRequired) {
		t.Errorf("err = %v, want ErrLoginRequired", err)
	}
	if n := len(p.refreshes()); n != 2 {
		t.Errorf("refreshes = %d, want one per refused call", n)
	}
}

func TestRefreshTakesIdentityFromServer(t *testing.T) {
	isolateHome(t)
	t.Setenv(SessionTokenEnv, "")
	p := newFakeProvider(t)
	srv := fakeserver.Start(t, "access-2")
	srv.SetMe(&satellepb.GetMeResponse{Id: "usr_571bea4e2792c4da", Email: "ada@example.com", DisplayName: "Ada"})
	cred := p.credential(srv.URL)
	cred.PrincipalID, cred.Email, cred.DisplayName = "22009eec-a03d-43df-a7f0-0db515e07250", "old@example.com", "Old"
	store := (&memStore{}).with(cred)
	c := dialT(t, srv.URL, store)
	if _, err := c.Projects.ListProjects(context.Background(), &satellepb.ListProjectsRequest{}); err != nil {
		t.Fatalf("ListProjects after refresh: %v", err)
	}
	got := store.cred
	if got.AccessToken != "access-2" || got.RefreshToken != "refresh-2" {
		t.Errorf("persisted tokens %+v, want the rotated pair", got)
	}
	if got.PrincipalID != "usr_571bea4e2792c4da" || got.Email != "ada@example.com" || got.DisplayName != "Ada" {
		t.Errorf("persisted identity %q %q %q, want the server's current answer", got.PrincipalID, got.Email, got.DisplayName)
	}
	if n := len(p.refreshes()); n != 1 {
		t.Errorf("refreshes = %d, want 1", n)
	}
	var meAuth string
	for _, call := range srv.Calls() {
		if strings.Contains(call.Method, "GetMe") {
			meAuth = call.Auth
		}
	}
	if meAuth != "access-2" {
		t.Errorf("GetMe bearer = %q, want the rotated token", meAuth)
	}
}

func TestRefreshKeepsIdentityWhenServerUnanswered(t *testing.T) {
	isolateHome(t)
	t.Setenv(SessionTokenEnv, "")
	p := newFakeProvider(t)
	srv := fakeserver.Start(t, "access-2")
	srv.FailMethods("GetMe")
	cred := p.credential(srv.URL)
	cred.PrincipalID, cred.Email, cred.DisplayName = "usr_old", "old@example.com", "Old"
	store := (&memStore{}).with(cred)
	c := dialT(t, srv.URL, store)
	if _, err := c.Projects.ListProjects(context.Background(), &satellepb.ListProjectsRequest{}); err != nil {
		t.Fatalf("ListProjects after refresh: %v", err)
	}
	got := store.cred
	if got.AccessToken != "access-2" || got.RefreshToken != "refresh-2" {
		t.Errorf("persisted tokens %+v, want the rotated pair", got)
	}
	if got.PrincipalID != "usr_old" || got.Email != "old@example.com" || got.DisplayName != "Old" {
		t.Errorf("persisted identity %+v, want the previous one kept", got)
	}
}

func TestNoCredentialSendsNothing(t *testing.T) {
	isolateHome(t)
	t.Setenv(SessionTokenEnv, "")
	srv := fakeserver.Start(t)
	c := dialT(t, srv.URL, &memStore{})
	if _, err := c.Account.GetMe(context.Background(), &satellepb.GetMeRequest{}); !errors.Is(err, ErrLoginRequired) {
		t.Fatalf("err = %v, want ErrLoginRequired", err)
	}
	if n := len(srv.Calls()); n != 0 {
		t.Errorf("%d call(s) sent without a credential", n)
	}
}

func TestAnonymousDialSendsNoBearerAndNeedsNoCredential(t *testing.T) {
	isolateHome(t)
	t.Setenv(SessionTokenEnv, "session-token")
	srv := fakeserver.Start(t, "access-1")
	c, err := Dial(srv.URL, nil, Options{HTTP: guardedClient(t), Anonymous: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_, err = c.Account.GetMe(context.Background(), &satellepb.GetMeRequest{})
	if errors.Is(err, ErrLoginRequired) {
		t.Fatalf("an anonymous call looked for a stored credential: %v", err)
	}
	if got := authsOf(srv); len(got) != 1 || got[0] != "" {
		t.Errorf("bearers = %q, want one call with none", got)
	}
}

func TestGRPCTarget(t *testing.T) {
	for in, want := range map[string]struct {
		addr   string
		secure bool
	}{
		"https://satelle.dev":   {"satelle.dev:443", true},
		"https://x.test:8443":   {"x.test:8443", true},
		"http://127.0.0.1:9000": {"127.0.0.1:9000", false},
		"127.0.0.1:9000":        {"127.0.0.1:9000", false},
		"localhost:9000":        {"localhost:9000", false},
		"grpc.example.test:443": {"grpc.example.test:443", true},
	} {
		addr, secure, err := grpcTarget(in)
		if err != nil || addr != want.addr || secure != want.secure {
			t.Errorf("grpcTarget(%q) = %q, %v, %v; want %q, %v", in, addr, secure, err, want.addr, want.secure)
		}
	}
}
