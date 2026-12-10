package cli

import (
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
)

func boundBinding(t *testing.T) binding {
	t.Helper()
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	b, ok, err := loadBinding(r)
	if err != nil || !ok {
		t.Fatalf("binding: %+v %v %v", b, ok, err)
	}
	return b
}

func teamServer(t *testing.T) *fakeserver.Server {
	t.Helper()
	srv := fakeserver.Start(t, testToken)
	srv.AddWorkspace("wsp_team", "team", "team")
	return srv
}

func TestBindRecordsWorkspaceKind(t *testing.T) {
	srv := teamServer(t)
	newMachine(t)
	signInAs(t, ownerA, "Ada")
	out := must(t, "project", "create", "p", "--workspace", "wsp_team", "--bind", "--server", srv.URL)
	if b := boundBinding(t); b.Workspace != "wsp_team" || b.WorkspaceKind != "team" || b.Identity != ownerA {
		t.Fatalf("team binding %+v\n%s", b, out)
	}
	must(t, "project", "create", "q", "--bind", "--server", srv.URL)
	if b := boundBinding(t); b.Workspace != "wsp_personal" || b.WorkspaceKind != "personal" || b.Identity != ownerA {
		t.Fatalf("personal binding %+v", b)
	}
}

func TestBindKeepsTeamKindOnServerError(t *testing.T) {
	srv := teamServer(t)
	newMachine(t)
	signInAs(t, ownerA, "Ada")
	id := newStory(t, "ada's")
	must(t, "project", "create", "p", "--workspace", "wsp_team", "--bind", "--server", srv.URL)

	srv.FailMethods("ListWorkspaces")
	out := must(t, "project", "bind", "p", "--server", srv.URL)
	if !strings.Contains(out, `kept "team"`) {
		t.Fatalf("bind on a failed lookup does not say it kept the kind:\n%s", out)
	}
	if b := boundBinding(t); b.WorkspaceKind != "team" || b.Workspace != "wsp_team" || b.Identity != ownerA {
		t.Fatalf("a failed lookup changed the binding: %+v", b)
	}
	srv.FailMethods()

	must(t, "project", "create", "lost", "--workspace", "wsp_none", "--server", srv.URL)
	must(t, "project", "bind", "lost", "--server", srv.URL)
	if b := boundBinding(t); b.WorkspaceKind != "team" || b.Identity != ownerA {
		t.Fatalf("a team_id matching no workspace changed the kind: %+v", b)
	}

	signOut(t)
	must(t, "project", "bind", "p", "--server", srv.URL)
	if b := boundBinding(t); b.WorkspaceKind != "team" || b.Identity != ownerA {
		t.Fatalf("a signed-out bind dropped the recorded identity: %+v", b)
	}

	signInAs(t, ownerB, "Bob")
	if out, err := run(t, "", "story", "seat", id, "--session", "s1"); err == nil || !strings.Contains(err.Error()+out, "owned by "+ownerA) {
		t.Fatalf("seat after a failed lookup = %v\n%s", err, out)
	}
}

func TestSeatRefusedAfterSignOutInTeamWorkspace(t *testing.T) {
	srv := teamServer(t)
	newMachine(t)
	signInAs(t, ownerA, "Ada")
	id := newStory(t, "ada's")
	signInAs(t, ownerB, "Bob")
	must(t, "project", "create", "p", "--workspace", "wsp_team", "--bind", "--server", srv.URL)
	if b := boundBinding(t); b.Identity != ownerB {
		t.Fatalf("binding identity %q, want %s", b.Identity, ownerB)
	}
	signOut(t)
	before := chainLength(t, id)
	out, err := run(t, "", "story", "seat", id, "--session", "s1")
	if err == nil || !strings.Contains(err.Error()+out, "owned by "+ownerA) || !strings.Contains(err.Error()+out, "no satelle login") {
		t.Fatalf("signed-out seat = %v\n%s", err, out)
	}
	if chainLength(t, id) != before {
		t.Fatal("a refused seat recorded something")
	}
}

func TestBindInSessionCannotLowerTeam(t *testing.T) {
	srv := teamServer(t)
	newMachine(t)
	signInAs(t, ownerA, "Ada")
	must(t, "project", "create", "p", "--workspace", "wsp_team", "--bind", "--server", srv.URL)
	must(t, "project", "create", "q", "--server", srv.URL)
	prev := boundBinding(t)

	t.Setenv("SATELLE_SESSION", "s1")
	out, err := run(t, "", "project", "bind", "q", "--server", srv.URL)
	if err == nil || !strings.Contains(err.Error()+out, "may not rebind it") {
		t.Fatalf("an agent session lowered a team binding: %v\n%s", err, out)
	}
	if b := boundBinding(t); b != prev {
		t.Fatalf("a refused rebind changed the binding: %+v", b)
	}
	t.Setenv("SATELLE_SESSION", "")
	must(t, "project", "bind", "q", "--server", srv.URL)
	if b := boundBinding(t); b.WorkspaceKind != "personal" {
		t.Fatalf("a person's rebind recorded %+v", b)
	}
}

func TestSyncPassRefreshesWorkspaceKind(t *testing.T) {
	srv := teamServer(t)
	m := newMachine(t)
	signInAs(t, ownerA, "Ada")
	id := newStory(t, "ada's")
	signInAs(t, ownerB, "Bob")
	must(t, "project", "create", "p", "--workspace", "wsp_team", "--bind", "--server", srv.URL)
	b := boundBinding(t)
	b.Workspace, b.WorkspaceKind, b.Identity = "", "", ""
	writeBinding(t, b)

	autosync(t, m)
	if got := boundBinding(t); got.Workspace != "wsp_team" || got.WorkspaceKind != "team" || got.Identity != ownerB {
		t.Fatalf("a sync pass did not record the kind: %+v", got)
	}

	srv.Stop()
	recorded := boundBinding(t)
	_, _ = run(t, "", "ledger", "autosync")
	if got := boundBinding(t); got != recorded {
		t.Fatalf("an unreached sync pass changed the binding: %+v", got)
	}
	if out, err := run(t, "", "story", "seat", id, "--session", "s1"); err == nil || !strings.Contains(err.Error()+out, "owned by "+ownerA) {
		t.Fatalf("seat with satelle.dev unreachable = %v\n%s", err, out)
	}
}
