package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
)

func agentSetup(t *testing.T, admin string) *fakeserver.Server {
	t.Helper()
	srv := fakeserver.Start(t, testToken)
	newMachine(t)
	must(t, "project", "create", "alpha", "--bind", "--server", srv.URL)
	srv.SetWorkspaceAdmins("wsp_personal", admin)
	return srv
}

func calledWith(t *testing.T, srv *fakeserver.Server, method string) {
	t.Helper()
	for _, c := range srv.Calls() {
		if c.Method == method && c.Auth == testToken {
			return
		}
	}
	t.Fatalf("no %s call signed with the login token in %v", method, srv.Calls())
}

func createReader(t *testing.T, extra ...string) string {
	t.Helper()
	return must(t, append([]string{"agent", "create", "ci-reader", "--workspace", "wsp_personal", "--project", "alpha", "--read-only", "--ttl-days", "7"}, extra...)...)
}

func TestAgentCreatePrintsTheIdAndNotTheToken(t *testing.T) {
	srv := agentSetup(t, testToken)
	out := createReader(t)
	calledWith(t, srv, "/satelle.v1.AgentService/CreateAgent")
	agents := srv.Agents()
	if len(agents) != 1 {
		t.Fatalf("agents = %v", agents)
	}
	a := agents[0]
	if a.GetName() != "ci-reader" || !a.GetReadOnly() || len(a.GetProjects()) != 1 || a.GetProjects()[0] != "alpha" {
		t.Fatalf("agent = %v", a)
	}
	if d := time.Until(a.GetExpiresAt().AsTime()); d < 6*24*time.Hour || d > 7*24*time.Hour {
		t.Fatalf("expiry %v from now, want 7 days", d)
	}
	if !strings.Contains(out, a.GetId()) {
		t.Fatalf("output does not name agent %s:\n%s", a.GetId(), out)
	}
	if strings.Contains(out, srv.AgentToken(a.GetId())) || strings.Contains(out, "token") {
		t.Fatalf("output prints the token:\n%s", out)
	}

	out = createReader(t, "--show-token")
	shown := srv.Agents()[1]
	if tok := srv.AgentToken(shown.GetId()); !strings.Contains(out, "token: "+tok) {
		t.Fatalf("--show-token output lacks token %s:\n%s", tok, out)
	}

	var plain, withToken map[string]any
	if err := json.Unmarshal([]byte(createReader(t, "--json")), &plain); err != nil {
		t.Fatal(err)
	}
	if _, ok := plain["token"]; ok {
		t.Fatalf("--json without --show-token has a token: %v", plain)
	}
	if plain["id"] != srv.Agents()[2].GetId() || plain["read_only"] != true {
		t.Fatalf("--json = %v", plain)
	}
	if err := json.Unmarshal([]byte(createReader(t, "--json", "--show-token")), &withToken); err != nil {
		t.Fatal(err)
	}
	if id, _ := withToken["id"].(string); withToken["token"] != srv.AgentToken(id) || id == "" {
		t.Fatalf("--json --show-token = %v", withToken)
	}
}

func TestAgentCreateRefusals(t *testing.T) {
	agentSetup(t, testToken)
	if _, err := run(t, "", "agent", "create", "ci", "--project", "alpha", "--read-only"); err == nil || !strings.Contains(err.Error(), "--workspace is required") {
		t.Fatalf("no --workspace: %v", err)
	}
	if _, err := run(t, "", "agent", "create", "ci", "--workspace", "wsp_personal", "--read-only", "--sync"); err == nil || !strings.Contains(err.Error(), "InvalidArgument") {
		t.Fatalf("--read-only --sync: %v", err)
	}
}

func TestAgentCreateRefusesANonAdmin(t *testing.T) {
	srv := agentSetup(t, "someone-else")
	_, err := run(t, "", "agent", "create", "ci", "--workspace", "wsp_personal", "--project", "alpha", "--read-only")
	if err == nil || !strings.Contains(err.Error(), "PermissionDenied") || !strings.Contains(err.Error(), "only admins of workspace wsp_personal") {
		t.Fatalf("non-admin: %v", err)
	}
	if len(srv.Agents()) != 0 {
		t.Fatalf("a refused create stored %v", srv.Agents())
	}
}

const (
	ghIssuer   = "https://token.actions.githubusercontent.com"
	ghSubject  = "repo:orbelle/acme:ref:refs/heads/main"
	ghAudience = "https://satelle.dev"
)

func trustArgs(agent string, extra ...string) []string {
	return append([]string{"agent", "trust", agent, "--workspace", "wsp_personal", "--issuer", ghIssuer, "--subject", ghSubject, "--audience", ghAudience}, extra...)
}

func TestAgentTrustNamesTheStoredTrust(t *testing.T) {
	srv := agentSetup(t, testToken)
	var created map[string]any
	if err := json.Unmarshal([]byte(createReader(t, "--json")), &created); err != nil {
		t.Fatal(err)
	}
	id, _ := created["id"].(string)
	out := must(t, trustArgs("ci-reader")...)
	calledWith(t, srv, "/satelle.v1.AgentService/TrustAgent")
	trusts := srv.AgentTrusts()
	if len(trusts) != 1 {
		t.Fatalf("trusts = %v", trusts)
	}
	tr := trusts[0]
	if tr.GetAgent() != id || tr.GetIssuer() != ghIssuer || tr.GetSubject() != ghSubject || tr.GetAudience() != ghAudience {
		t.Fatalf("stored trust = %v, want agent %s", tr, id)
	}
	want := "trusted agent " + id + ": issuer " + ghIssuer + ", subject " + ghSubject + ", audience " + ghAudience + " (trust " + tr.GetId() + ")\n"
	if out != want {
		t.Fatalf("output = %q, want %q", out, want)
	}

	var got map[string]any
	if err := json.Unmarshal([]byte(must(t, trustArgs(id, "--json")...)), &got); err != nil {
		t.Fatal(err)
	}
	second := srv.AgentTrusts()[1]
	for k, v := range map[string]string{"id": second.GetId(), "agent": id, "issuer": ghIssuer, "subject": ghSubject, "audience": ghAudience} {
		if got[k] != v {
			t.Fatalf("--json %s = %v, want %s (%v)", k, got[k], v, got)
		}
	}
}

func TestAgentTrustRefusals(t *testing.T) {
	agentSetup(t, testToken)
	createReader(t)
	must(t, "agent", "create", "box", "--workspace", "wsp_personal", "--project", "alpha", "--sync")
	full := map[string]string{"workspace": "wsp_personal", "issuer": ghIssuer, "subject": ghSubject, "audience": ghAudience}
	for _, missing := range []string{"workspace", "issuer", "subject", "audience"} {
		args := []string{"agent", "trust", "ci-reader"}
		for k, v := range full {
			if k != missing {
				args = append(args, "--"+k, v)
			}
		}
		if _, err := run(t, "", args...); err == nil || !strings.Contains(err.Error(), "--"+missing+" is required") {
			t.Fatalf("no --%s: %v", missing, err)
		}
	}
	for agent, code := range map[string]string{"nobody": "NotFound", "box": "FailedPrecondition"} {
		if _, err := run(t, "", trustArgs(agent)...); err == nil || !strings.Contains(err.Error(), code) {
			t.Fatalf("trust %s: %v, want %s", agent, err, code)
		}
	}
	args := trustArgs("ci-reader")
	args[6] = "http://token.example"
	if _, err := run(t, "", args...); err == nil || !strings.Contains(err.Error(), "InvalidArgument") {
		t.Fatalf("http issuer: %v", err)
	}
}

func TestAgentHelpNamesTheVerbsTheAdminAndTheToken(t *testing.T) {
	isolate(t)
	out := strings.Join(strings.Fields(must(t, "agent", "--help")), " ")
	for _, want := range []string{"create", "trust", "workspace admin", "--show-token", "prints no token unless --show-token is given"} {
		if !strings.Contains(out, want) {
			t.Errorf("agent --help lacks %q:\n%s", want, out)
		}
	}
}
