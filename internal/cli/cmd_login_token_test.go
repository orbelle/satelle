package cli

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

const agentToken = "agent-tok-1"

func adaServer(t *testing.T, tokens ...string) *fakeserver.Server {
	t.Helper()
	srv := fakeserver.Start(t, tokens...)
	srv.SetMe(&satellepb.GetMeResponse{Id: "usr_571bea4e2792c4da", Email: "ada@example.com", DisplayName: "Ada", Role: "member"})
	return srv
}

func tokenLoginOn(t *testing.T, srv *fakeserver.Server) string {
	t.Helper()
	stubLogins(t, nil, nil)
	out, err := run(t, agentToken+"\n", "login", "--token", "--server", srv.URL)
	if err != nil {
		t.Fatalf("login --token: %v\n%s", err, out)
	}
	return out
}

func wantOnlyAgentToken(t *testing.T, srv *fakeserver.Server, from int) {
	t.Helper()
	calls := srv.Calls()[from:]
	if len(calls) == 0 {
		t.Fatal("no satelle.dev call was made")
	}
	for _, c := range calls {
		if c.Auth != agentToken {
			t.Errorf("%s authenticated with %q, want the stored agent token", c.Method, c.Auth)
		}
	}
}

func TestLoginTokenStoresAndPrintsIdentity(t *testing.T) {
	isolate(t)
	srv := adaServer(t, agentToken)
	out := tokenLoginOn(t, srv)
	if !strings.Contains(out, "Signed in to") || !strings.Contains(out, "Ada <ada@example.com>") {
		t.Errorf("login --token output does not print the identity:\n%s", out)
	}
	if strings.Contains(out, agentToken) {
		t.Errorf("login --token echoes the token:\n%s", out)
	}
	cred, err := (hosted.FileStore{}).Load(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if cred.AccessToken != agentToken || cred.TokenType != "agent" || cred.RefreshToken != "" || cred.PrincipalID != "usr_571bea4e2792c4da" || cred.Email != "ada@example.com" {
		t.Errorf("stored credential = %+v", cred)
	}
	cfg, err := os.ReadFile(os.Getenv("SATELLE_HOME") + "/config.toml")
	if err != nil || !strings.Contains(string(cfg), srv.URL) {
		t.Errorf("config.toml does not record the server: %s, %v", cfg, err)
	}
}

func TestLoginTokenRejectedStoresNothing(t *testing.T) {
	isolate(t)
	srv := adaServer(t, "some-other-token")
	stubLogins(t, nil, nil)
	out, err := run(t, agentToken+"\n", "login", "--token", "--server", srv.URL)
	if err == nil || !strings.Contains(err.Error(), "rejected") || !strings.Contains(err.Error(), "sign in again") {
		t.Fatalf("login --token with a rejected token = %v, want the rejection", err)
	}
	if strings.Contains(err.Error(), agentToken) || strings.Contains(out, agentToken) {
		t.Errorf("the rejection echoes the token: %v\n%s", err, out)
	}
	if _, err := (hosted.FileStore{}).Load(srv.URL); !errors.Is(err, hosted.ErrNoCredential) {
		t.Errorf("credential load = %v, want ErrNoCredential", err)
	}
	cfg, err := os.ReadFile(os.Getenv("SATELLE_HOME") + "/config.toml")
	if err == nil && strings.Contains(string(cfg), srv.URL) {
		t.Errorf("config.toml records the server after a rejected token: %s", cfg)
	}
}

func TestLoginTokenEmptyStdin(t *testing.T) {
	isolate(t)
	stubLogins(t, nil, nil)
	for _, stdin := range []string{"", "\n", "  \n"} {
		_, err := run(t, stdin, "login", "--token", "--server", "http://127.0.0.1:1")
		if err == nil || !strings.Contains(err.Error(), "no token on stdin") {
			t.Errorf("login --token with stdin %q = %v, want no token on stdin", stdin, err)
		}
	}
}

func TestLoginTokenRefusesBrowserFlags(t *testing.T) {
	isolate(t)
	stubLogins(t, nil, nil)
	for _, flag := range [][]string{{"--remote"}, {"--no-browser"}, {"--callback-port", "0"}, {"--timeout", "1s"}} {
		args := append([]string{"login", "--token", "--server", "http://127.0.0.1:1"}, flag...)
		_, err := run(t, agentToken+"\n", args...)
		if err == nil || !strings.Contains(err.Error(), "--token reads a token from stdin") {
			t.Errorf("login %v = %v, want the --token refusal", flag, err)
		}
	}
}

func TestLoginTokenHelp(t *testing.T) {
	isolate(t)
	out := must(t, "login", "--help")
	for _, want := range []string{"--token", "stdin", "SATELLE_TOKEN"} {
		if !strings.Contains(out, want) {
			t.Errorf("login --help does not name %q", want)
		}
	}
}

func TestStoredAgentTokenAuthenticatesCommands(t *testing.T) {
	newMachine(t)
	t.Setenv("SATELLE_TOKEN", "")
	srv := adaServer(t, agentToken)
	tokenLoginOn(t, srv)
	from := len(srv.Calls())
	if out := must(t, "whoami", "--server", srv.URL); !strings.Contains(out, "Ada <ada@example.com>") {
		t.Errorf("whoami:\n%s", out)
	}
	must(t, "project", "create", "shared", "--bind", "--server", srv.URL)
	id := createID(t, "story", "create", "--title", "pushed with the agent token", "--criteria", "c")
	must(t, "ledger", "push")
	if _, _, ok := serverItem(t, srv, id); !ok {
		t.Errorf("ledger push did not reach satelle.dev with the stored agent token")
	}
	wantOnlyAgentToken(t, srv, from)
}

func TestStoredAgentTokenAuthenticatesAutosync(t *testing.T) {
	m := newMachineWithUI(t)
	t.Setenv("SATELLE_TOKEN", "")
	srv := adaServer(t, agentToken)
	tokenLoginOn(t, srv)
	runOn(t, m, "project", "create", "shared", "--bind", "--server", srv.URL)
	id := createID(t, "story", "create", "--title", "synced with the agent token", "--criteria", "c")
	from := len(srv.Calls())
	autosync(t, m)
	if _, _, ok := serverItem(t, srv, id); !ok {
		t.Errorf("ledger autosync did not reach satelle.dev with the stored agent token")
	}
	wantOnlyAgentToken(t, srv, from)
}

func TestStoredAgentTokenAuthenticatesFollow(t *testing.T) {
	newMachine(t)
	t.Setenv("SATELLE_TOKEN", "")
	srv := adaServer(t, agentToken)
	tokenLoginOn(t, srv)
	must(t, "project", "create", "shared", "--bind", "--server", srv.URL)
	f, buf := followerHere(t, binding{})
	from := len(srv.Calls())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) && !strings.Contains(buf.String(), "subscribed to") {
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	_, _ = f.subscribeOnce(ctx)
	if !strings.Contains(buf.String(), "subscribed to") {
		t.Fatalf("follow never subscribed:\n%s", buf.String())
	}
	subscribed := false
	for _, c := range srv.Calls()[from:] {
		if strings.HasSuffix(c.Method, "/Subscribe") {
			subscribed = true
		}
	}
	if !subscribed {
		t.Errorf("no Chain/Subscribe call reached satelle.dev: %+v", srv.Calls()[from:])
	}
	wantOnlyAgentToken(t, srv, from)
}

func TestSessionTokenOverridesStoredAgentToken(t *testing.T) {
	newMachine(t)
	t.Setenv("SATELLE_TOKEN", "")
	srv := adaServer(t, agentToken, testToken)
	tokenLoginOn(t, srv)
	t.Setenv("SATELLE_TOKEN", testToken)
	from := len(srv.Calls())
	must(t, "whoami", "--server", srv.URL)
	must(t, "project", "create", "shared", "--bind", "--server", srv.URL)
	createID(t, "story", "create", "--title", "pushed with the session token", "--criteria", "c")
	must(t, "ledger", "push")
	calls := srv.Calls()[from:]
	if len(calls) == 0 {
		t.Fatal("no satelle.dev call was made")
	}
	for _, c := range calls {
		if c.Auth != testToken {
			t.Errorf("%s authenticated with %q, want SATELLE_TOKEN", c.Method, c.Auth)
		}
	}
}

func TestRevokedStoredAgentTokenNamesCredential(t *testing.T) {
	isolate(t)
	srv := adaServer(t, agentToken)
	tokenLoginOn(t, srv)
	srv.RevokeToken(agentToken)
	for _, args := range [][]string{{"whoami", "--server", srv.URL}, {"project", "list", "--hosted", "--server", srv.URL}} {
		out, err := run(t, "", args...)
		if err == nil {
			t.Fatalf("%v succeeded with a revoked token:\n%s", args, out)
		}
		for _, want := range []string{"the stored agent token for " + srv.URL + " was rejected", "sign in again"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%v = %v, want it to name %q", args, err, want)
			}
		}
	}
}
