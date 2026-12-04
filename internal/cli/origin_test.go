package cli

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

func eventOrigin(t *testing.T, e ledger.Event) (map[string]json.RawMessage, ledger.Origin) {
	t.Helper()
	var p map[string]json.RawMessage
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		t.Fatalf("%s payload %s: %v", e.Kind, e.Payload, err)
	}
	raw, ok := p[ledger.OriginKey]
	if !ok {
		t.Fatalf("%s carries no origin: %s", e.Kind, e.Payload)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatal(err)
	}
	if _, ok := keys["host"]; ok {
		t.Fatalf("%s origin names a host: %s", e.Kind, raw)
	}
	var o ledger.Origin
	if err := json.Unmarshal(raw, &o); err != nil {
		t.Fatal(err)
	}
	return keys, o
}

func readChain(t *testing.T, id string) (repo, []ledger.Event) {
	t.Helper()
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	st, err := ledger.OpenExisting(r.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := st.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	return r, evs
}

func TestCLIEventsCarryOrigin(t *testing.T) {
	cases := []struct{ worker, role string }{
		{"", ledger.RoleSession},
		{"performer", ledger.RolePerformer},
		{"judge", ledger.RoleJudge},
		{"sync", ledger.RoleSession},
	}
	for _, c := range cases {
		t.Run(c.role+"/"+c.worker, func(t *testing.T) {
			isolate(t)
			t.Setenv(config.WorkerEnv, c.worker)
			must(t, "init")
			id := createID(t, "story", "create", "--title", "traced", "--criteria", "c")
			must(t, "story", "set", id, "--title", "traced again")
			r, evs := readChain(t, id)
			machine, ok := config.ReadMachineID(config.GlobalDir())
			if !ok {
				t.Fatal("no machine id")
			}
			seen := 0
			for _, e := range evs {
				if e.Kind != item.KindCreated && e.Kind != item.KindUpdated {
					continue
				}
				seen++
				keys, o := eventOrigin(t, e)
				if o.Machine != machine || o.Role != c.role || o.Worktree != canonical(r.Tree) {
					t.Fatalf("%s origin %+v, want machine %s role %s worktree %s", e.Kind, o, machine, c.role, canonical(r.Tree))
				}
				if _, ok := keys["harness"]; ok {
					t.Fatalf("%s names a harness with every caller marker cleared: %+v", e.Kind, o)
				}
				if _, ok := keys["identity"]; ok {
					t.Fatalf("%s names an identity with no stored credential: %+v", e.Kind, o)
				}
				if _, ok := keys["principal"]; ok {
					t.Fatalf("%s names a principal with no stored credential: %+v", e.Kind, o)
				}
			}
			if seen < 2 {
				t.Fatalf("%d created/updated events", seen)
			}
		})
	}
}

func TestCLIEventsCarryDetectedHarness(t *testing.T) {
	isolate(t)
	names, _ := hook.CallerMarkers()
	if len(names) == 0 {
		t.Skip("no caller markers")
	}
	t.Setenv(names[0], "1")
	harness := hook.Caller()
	if harness == "" {
		t.Fatalf("marker %s detects no harness", names[0])
	}
	must(t, "init")
	id := createID(t, "story", "create", "--title", "traced", "--criteria", "c")
	_, evs := readChain(t, id)
	if _, o := eventOrigin(t, evs[0]); o.Harness != harness {
		t.Fatalf("origin harness %q, want %q", o.Harness, harness)
	}
}

func TestSyncServiceEventsCarrySyncOrigin(t *testing.T) {
	isolate(t)
	t.Setenv(config.WorkerEnv, "performer")
	must(t, "init")
	id := createID(t, "story", "create", "--title", "synced", "--criteria", "c")
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	var appended *ledger.Event
	fix := func(k *kernel.Kernel, _ string, _ func(string) bool) []string {
		if k == nil || appended != nil {
			return nil
		}
		e, err := k.Ledger.Append(id, "note", "satelle", map[string]string{"why": "sync"})
		if err != nil {
			t.Fatal(err)
		}
		appended = &e
		return nil
	}
	syncRepo(context.Background(), r, fix, nil)
	if appended == nil {
		t.Fatal("the sync pass opened no kernel")
	}
	machine, _ := config.ReadMachineID(config.GlobalDir())
	_, evs := readChain(t, id)
	last := evs[len(evs)-1]
	if last.ID != appended.ID {
		t.Fatalf("tail %s, want %s", last.ID, appended.ID)
	}
	if _, o := eventOrigin(t, last); o.Role != ledger.RoleSync || o.Machine != machine || o.Worktree != canonical(r.Tree) {
		t.Fatalf("sync origin %+v", o)
	}
}

func signInAs(t *testing.T, email, name string) {
	t.Helper()
	signInWithPrincipal(t, email, name, "")
}

func signInWithPrincipal(t *testing.T, email, name, principal string) {
	t.Helper()
	gc, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if err := (hosted.FileStore{}).Save(hosted.Credential{ServerURL: hosted.ConfiguredServer(gc), AccessToken: "t", RefreshToken: "r", Email: email, DisplayName: name, PrincipalID: principal}); err != nil {
		t.Fatal(err)
	}
}

func TestCLIEventsCarrySignedInPrincipal(t *testing.T) {
	cases := []struct{ worker, role string }{
		{"", ledger.RoleSession},
		{"performer", ledger.RolePerformer},
		{"judge", ledger.RoleJudge},
	}
	for _, c := range cases {
		t.Run(c.role, func(t *testing.T) {
			isolate(t)
			t.Setenv(config.WorkerEnv, c.worker)
			must(t, "init")
			signInWithPrincipal(t, "ada@example.com", "Ada", "usr_1")
			id := createID(t, "story", "create", "--title", "traced", "--criteria", "c")
			must(t, "story", "set", id, "--title", "traced again")
			if err := os.WriteFile("plan.md", []byte("p\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			must(t, "story", "attach", id, "--name", "plan", "--file", "plan.md")
			_, evs := readChain(t, id)
			seen := map[string]bool{}
			for _, e := range evs {
				if e.Kind != item.KindCreated && e.Kind != item.KindUpdated && e.Kind != item.KindAttachmentAdd {
					continue
				}
				seen[e.Kind] = true
				if _, o := eventOrigin(t, e); o.Principal != "usr_1" || o.Identity != "ada@example.com" || o.Role != c.role {
					t.Fatalf("%s origin %+v, want principal usr_1 identity ada@example.com role %s", e.Kind, o, c.role)
				}
			}
			if len(seen) != 3 {
				t.Fatalf("event kinds seen %v", seen)
			}
		})
	}
}

func TestCLIEventsCarrySignedInIdentity(t *testing.T) {
	cases := []struct{ worker, role string }{
		{"", ledger.RoleSession},
		{"performer", ledger.RolePerformer},
		{"judge", ledger.RoleJudge},
	}
	creds := []struct{ email, name, want string }{
		{"ada@example.com", "Ada", "ada@example.com"},
		{"", "Ada", "Ada"},
	}
	for _, c := range cases {
		for _, cr := range creds {
			for _, session := range []string{"", "s"} {
				t.Run(c.role+"/"+cr.want+"/session="+session, func(t *testing.T) {
					isolate(t)
					t.Setenv(config.WorkerEnv, c.worker)
					must(t, "init")
					signInAs(t, cr.email, cr.name)
					var flags []string
					if session != "" {
						flags = []string{"--session", session}
					}
					id := createID(t, append([]string{"story", "create", "--title", "traced", "--criteria", "c"}, flags...)...)
					must(t, append([]string{"story", "set", id, "--title", "traced again"}, flags...)...)
					if err := os.WriteFile("plan.md", []byte("p\n"), 0o644); err != nil {
						t.Fatal(err)
					}
					must(t, append([]string{"story", "attach", id, "--name", "plan", "--file", "plan.md"}, flags...)...)
					r, evs := readChain(t, id)
					machine, _ := config.ReadMachineID(config.GlobalDir())
					wantActor := session
					if wantActor == "" {
						wantActor = actor()
					}
					seen := map[string]bool{}
					for _, e := range evs {
						if e.Kind != item.KindCreated && e.Kind != item.KindUpdated && e.Kind != item.KindAttachmentAdd {
							continue
						}
						seen[e.Kind] = true
						_, o := eventOrigin(t, e)
						if o.Identity != cr.want {
							t.Fatalf("%s origin identity %q, want %q", e.Kind, o.Identity, cr.want)
						}
						if o.Machine != machine || o.Role != c.role || o.Worktree != canonical(r.Tree) || o.Harness != "" {
							t.Fatalf("%s origin %+v, want machine %s role %s worktree %s", e.Kind, o, machine, c.role, canonical(r.Tree))
						}
						if e.Actor != wantActor {
							t.Fatalf("%s actor %q, want %q", e.Kind, e.Actor, wantActor)
						}
					}
					if len(seen) != 3 {
						t.Fatalf("event kinds seen %v", seen)
					}
				})
			}
		}
	}
}

func TestSyncServiceEventsKeepSignedInIdentity(t *testing.T) {
	isolate(t)
	must(t, "init")
	signInWithPrincipal(t, "ada@example.com", "Ada", "usr_1")
	id := createID(t, "story", "create", "--title", "synced", "--criteria", "c")
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	var appended *ledger.Event
	fix := func(k *kernel.Kernel, _ string, _ func(string) bool) []string {
		if k == nil || appended != nil {
			return nil
		}
		e, err := k.Ledger.Append(id, "note", "satelle", map[string]string{"why": "sync"})
		if err != nil {
			t.Fatal(err)
		}
		appended = &e
		return nil
	}
	syncRepo(context.Background(), r, fix, nil)
	if appended == nil {
		t.Fatal("the sync pass opened no kernel")
	}
	_, evs := readChain(t, id)
	if _, o := eventOrigin(t, evs[len(evs)-1]); o.Role != ledger.RoleSync || o.Identity != "ada@example.com" || o.Principal != "usr_1" {
		t.Fatalf("sync origin %+v, want role sync identity ada@example.com principal usr_1", o)
	}
}

func staleSignIn(t *testing.T, server string) {
	t.Helper()
	if err := config.SaveGlobalHostedServer(server); err != nil {
		t.Fatal(err)
	}
	if err := (hosted.FileStore{}).Save(hosted.Credential{ServerURL: server, AccessToken: testToken, RefreshToken: "r", Email: "old@example.com", DisplayName: "Old", PrincipalID: "22009eec-a03d-43df-a7f0-0db515e07250"}); err != nil {
		t.Fatal(err)
	}
}

func storedPrincipal(t *testing.T, server string) string {
	t.Helper()
	c, err := hosted.FileStore{}.Load(server)
	if err != nil {
		t.Fatal(err)
	}
	return c.PrincipalID
}

func TestWhoamiStoresServerPrincipal(t *testing.T) {
	isolate(t)
	must(t, "init")
	srv := fakeserver.Start(t, testToken)
	staleSignIn(t, srv.URL)
	must(t, "whoami", "--server", srv.URL)
	if got := storedPrincipal(t, srv.URL); got != "usr_1" {
		t.Fatalf("stored principal %q, want usr_1", got)
	}
	id := createID(t, "story", "create", "--title", "after whoami", "--criteria", "c")
	_, evs := readChain(t, id)
	if _, o := eventOrigin(t, evs[0]); o.Principal != "usr_1" || o.Identity != "ada@example.com" {
		t.Fatalf("origin %+v, want principal usr_1 identity ada@example.com", o)
	}
}

func TestSyncPassStoresServerPrincipal(t *testing.T) {
	srv := fakeserver.Start(t, testToken)
	a, _ := boundPair(t, srv)
	a.use(t)
	t.Setenv("SATELLE_TOKEN", "")
	staleSignIn(t, srv.URL)
	id := createID(t, "story", "create", "--title", "synced", "--criteria", "c")
	srv.SetMe(&satellepb.GetMeResponse{Id: "usr_571bea4e2792c4da", Email: "ada@example.com", DisplayName: "Ada"})
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	var appended *ledger.Event
	fix := func(k *kernel.Kernel, _ string, _ func(string) bool) []string {
		if k == nil || appended != nil {
			return nil
		}
		e, err := k.Ledger.Append(id, "note", "satelle", map[string]string{"why": "sync"})
		if err != nil {
			t.Fatal(err)
		}
		appended = &e
		return nil
	}
	syncRepo(context.Background(), r, fix, nil)
	if appended == nil {
		t.Fatal("the sync pass appended nothing")
	}
	if got := storedPrincipal(t, srv.URL); got != "usr_571bea4e2792c4da" {
		t.Fatalf("stored principal %q, want usr_571bea4e2792c4da", got)
	}
	if _, o := eventOrigin(t, *appended); o.Principal != "usr_571bea4e2792c4da" || o.Role != ledger.RoleSync {
		t.Fatalf("in-pass origin %+v, want principal usr_571bea4e2792c4da role sync", o)
	}
	must(t, "story", "set", id, "--title", "synced again")
	_, evs := readChain(t, id)
	if _, o := eventOrigin(t, evs[len(evs)-1]); o.Principal != "usr_571bea4e2792c4da" {
		t.Fatalf("later origin %+v, want principal usr_571bea4e2792c4da", o)
	}
}

func TestAttachmentsJSONShowOrigin(t *testing.T) {
	isolate(t)
	names, _ := hook.CallerMarkers()
	if len(names) == 0 {
		t.Skip("no caller markers")
	}
	t.Setenv(names[0], "1")
	harness := hook.Caller()
	must(t, "init")
	signInAs(t, "ada@example.com", "Ada")
	id := createID(t, "story", "create", "--title", "attached", "--criteria", "c")
	if err := os.WriteFile("plan.md", []byte("p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	must(t, "story", "attach", id, "--name", "plan", "--file", "plan.md")
	var atts []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(must(t, "story", "attachments", id, "--json")), &atts); err != nil {
		t.Fatal(err)
	}
	if len(atts) != 1 {
		t.Fatalf("%d attachments", len(atts))
	}
	if _, ok := atts[0]["actor"]; !ok {
		t.Fatalf("attachment entry has no actor: %v", atts[0])
	}
	var o ledger.Origin
	if err := json.Unmarshal(atts[0]["origin"], &o); err != nil {
		t.Fatalf("attachment origin %s: %v", atts[0]["origin"], err)
	}
	machine, _ := config.ReadMachineID(config.GlobalDir())
	if o.Machine != machine || o.Role != ledger.RoleSession || o.Harness != harness || o.Identity != "ada@example.com" {
		t.Fatalf("attachment origin %+v, want machine %s role session harness %s identity ada@example.com", o, machine, harness)
	}
	var evs []ledger.Event
	if err := json.Unmarshal([]byte(must(t, "ledger", "list", id, "--json")), &evs); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range evs {
		if e.Kind != item.KindAttachmentAdd {
			continue
		}
		found = true
		if _, lo := eventOrigin(t, e); lo != o {
			t.Fatalf("ledger list origin %+v, want %+v", lo, o)
		}
	}
	if !found {
		t.Fatal("ledger list shows no attachment.added")
	}
}
