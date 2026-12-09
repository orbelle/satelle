//go:build integration && unix

package tests

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/localanswer"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
	"github.com/bobmcallan/satelle/internal/wire/localpb"
)

const (
	answerPerson  = "ada@example.com"
	answerOptions = `{"question":"q","options":[{"id":"a"},{"id":"b"}]}`
)

// signInPerson stores a satelle login for each server.
func signInPerson(t *testing.T, s *sandbox, email string, servers ...string) {
	t.Helper()
	store := hosted.FileStore{Path: filepath.Join(s.env["XDG_CONFIG_HOME"], "satelle", "credentials.toml")}
	for _, server := range servers {
		c := hosted.Credential{ServerURL: server, AccessToken: devToken, RefreshToken: "r", Email: email, DisplayName: "Ada"}
		if err := store.Save(c); err != nil {
			t.Fatal(err)
		}
	}
}

func declareRequestClass(s *sandbox, name, body string) {
	s.write(filepath.Join(".satelle", "requests", name+".toml"), body)
}

func openRequestTo(s *sandbox, id, class, body, to string) string {
	s.t.Helper()
	s.write("body.md", body)
	return strings.TrimSpace(s.must("request", "open", id, "--class", class, "--file", "body.md", "--to", to))
}

// answerHost is a sandbox holding its project's chain, listed in [projects],
// signed in as the person, with satelled running.
type answerHost struct {
	s    *sandbox
	item string
	conn *grpc.ClientConn
	key  string
}

// newAnswerHost signs the person in to a fake satelle.dev, so nothing here
// reaches the real one; prepare writes files the classes need before the
// configuration is first read.
func newAnswerHost(t *testing.T, classes map[string]string, prepare ...func(s *sandbox)) *answerHost {
	t.Helper()
	srv := fakeserver.Start(t, devToken)
	s := newSandbox(t)
	s.must("init")
	s.must("settings", "set", "server", srv.URL)
	signInPerson(t, s, answerPerson, srv.URL)
	for _, p := range prepare {
		p(s)
	}
	for name, body := range classes {
		declareRequestClass(s, name, body)
	}
	s.must("project", "add")
	h := &answerHost{s: s, item: s.create("story", "--title", "needs a person", "--criteria", "c").ID}
	h.dial(t, startSatelled(t, s))
	return h
}

func (h *answerHost) dial(t *testing.T, base string) {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(u.Host, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	key, ok := config.ReadAnswerKey(h.s.env["SATELLE_HOME"])
	if !ok {
		t.Fatalf("satelled made no answer key under %s", h.s.env["SATELLE_HOME"])
	}
	h.conn, h.key = conn, key
}

func (h *answerHost) answerWith(key string, req *localpb.AnswerRequestRequest) (*localpb.AnswerRequestResponse, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if key != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, localanswer.KeyHeader, key)
	}
	if req.ProjectPath == "" {
		req.ProjectPath = h.s.dir
	}
	return localpb.NewAnswerServiceClient(h.conn).AnswerRequest(ctx, req)
}

func (h *answerHost) answer(req *localpb.AnswerRequestRequest) (*localpb.AnswerRequestResponse, error) {
	return h.answerWith(h.key, req)
}

type chainState struct {
	count int
	last  string
}

func (h *answerHost) chain(id string) chainState {
	h.s.t.Helper()
	var evs []ledger.Event
	h.s.mustJSON(&evs, "ledger", "list", id)
	if len(evs) == 0 {
		return chainState{}
	}
	return chainState{len(evs), evs[len(evs)-1].ID}
}

func (h *answerHost) lastEvent(id string) ledger.Event {
	h.s.t.Helper()
	var evs []ledger.Event
	h.s.mustJSON(&evs, "ledger", "list", id)
	return evs[len(evs)-1]
}

func errorInfo(err error) *errdetails.ErrorInfo {
	st, _ := status.FromError(err)
	for _, d := range st.Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok {
			return info
		}
	}
	return nil
}

func cliRefusal(r result) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(r.err), "satelle:"))
}

func TestSatelledAcceptsAnAnswerWithinHalfASecond(t *testing.T) {
	h := newAnswerHost(t, map[string]string{"decision": "title = \"Decision\"\n"})
	warm := openRequestTo(h.s, h.item, "decision", answerOptions, answerPerson)
	timed := openRequestTo(h.s, h.item, "decision", answerOptions, answerPerson)
	if _, err := h.answer(&localpb.AnswerRequestRequest{RequestId: warm, Option: "b"}); err != nil {
		t.Fatalf("warm-up answer: %v", err)
	}
	start := time.Now()
	resp, err := h.answer(&localpb.AnswerRequestRequest{RequestId: timed, Option: "a"})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("answer: %v", err)
	}
	if resp.GetRequestId() != timed || resp.GetStatus() != item.RequestStatusAnswered || resp.GetAnswerOption() != "a" ||
		resp.GetAnsweredProof() != item.AnswerProofUnverified || resp.GetAnsweredBy() != answerPerson || resp.GetAnsweredEvent() == "" {
		t.Fatalf("reply %+v", resp)
	}
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("satelled replied after %s, want under 0.5 s", elapsed)
	}
	t.Logf("accepted after %s", elapsed.Round(time.Millisecond))
}

func TestSatelledRefusesAnAnswerWithoutTheKey(t *testing.T) {
	h := newAnswerHost(t, map[string]string{"decision": "title = \"Decision\"\n"})
	req := openRequestTo(h.s, h.item, "decision", answerOptions, answerPerson)
	before := h.chain(h.item)
	for name, key := range map[string]string{"no key": "", "wrong key": strings.Repeat("0", 64)} {
		_, err := h.answerWith(key, &localpb.AnswerRequestRequest{RequestId: req, Option: "a"})
		if status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: %v, want PermissionDenied", name, err)
		}
	}
	if after := h.chain(h.item); after != before {
		t.Fatalf("the chain moved: %+v -> %+v", before, after)
	}
	var r item.RequestDetail
	h.s.mustJSON(&r, "request", "get", req)
	if r.Status != item.RequestStatusOpen {
		t.Fatalf("request %s is %s", req, r.Status)
	}
}

// The refusal satelled gives is the CLI's own: each row is refused over gRPC
// first (appending nothing), then by satelle request answer on the same
// unchanged chain, and the two texts are compared.
func TestSatelledRefusesWhatTheCLIRefuses(t *testing.T) {
	h := newAnswerHost(t, map[string]string{"decision": "title = \"Decision\"\n"})
	s := h.s
	v0 := int32(0)
	type row struct {
		name   string
		setup  func() (req string)
		option string
		ver    *int32
		host   *answerHost
	}
	open := func() string { return openRequestTo(s, h.item, "decision", answerOptions, answerPerson) }
	rows := []row{
		{name: "addressed to another", setup: func() string { return openRequestTo(s, h.item, "decision", answerOptions, "bob@example.com") }, option: "a"},
		{name: "an option not offered", setup: open, option: "zz"},
		{name: "an older body version", setup: func() string {
			req := open()
			s.write("amend.md", answerOptions)
			s.must("request", "amend", req, "--file", "amend.md")
			return req
		}, option: "a", ver: &v0},
		{name: "withdrawn", setup: func() string {
			req := open()
			s.must("request", "withdraw", req)
			return req
		}, option: "a"},
		{name: "actioned", setup: func() string {
			req := open()
			s.must("request", "answer", req, "--option", "a")
			var r item.RequestDetail
			s.mustJSON(&r, "request", "get", req)
			s.must("request", "actioned", req, "--answer", r.AnsweredEvent, "--session", "s1")
			return req
		}, option: "b"},
	}
	for _, c := range rows {
		t.Run(c.name, func(t *testing.T) {
			req := c.setup()
			before := h.chain(h.item)
			_, err := h.answer(&localpb.AnswerRequestRequest{RequestId: req, Option: c.option, Version: c.ver})
			assertCLIRefusal(t, h, req, c.option, c.ver, err, before)
		})
	}

	t.Run("no satelle login", func(t *testing.T) {
		req := open()
		if err := os.Remove(filepath.Join(s.env["XDG_CONFIG_HOME"], "satelle", "credentials.toml")); err != nil {
			t.Fatal(err)
		}
		before := h.chain(h.item)
		_, err := h.answer(&localpb.AnswerRequestRequest{RequestId: req, Option: "a"})
		assertCLIRefusal(t, h, req, "a", nil, err, before)
	})
}

func assertCLIRefusal(t *testing.T, h *answerHost, req, option string, ver *int32, err error, before chainState) {
	t.Helper()
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("%v, want FailedPrecondition", err)
	}
	if info := errorInfo(err); info == nil || info.GetReason() != localanswer.ReasonRefused || info.GetDomain() != localanswer.Domain {
		t.Fatalf("error info %+v", info)
	}
	if after := h.chain(h.item); after != before {
		t.Fatalf("satelled's refusal moved the chain: %+v -> %+v", before, after)
	}
	args := []string{"request", "answer", req, "--option", option}
	if ver != nil {
		args = append(args, "--version", "0")
	}
	r := h.s.run(args...)
	if r.code == 0 {
		t.Fatalf("the CLI accepted what satelled refused: %s", r.out)
	}
	if got, want := status.Convert(err).Message(), cliRefusal(r); strings.TrimPrefix(got, "satelle: ") != want {
		t.Fatalf("satelled refused with\n  %q\nthe CLI with\n  %q", got, want)
	}
}

// The [review] class is declared after its request opens (opening under a
// [review] class runs the review), as an operator may add it later: satelled
// reads the class fresh on every call.
func TestSatelledRefusesCLIOnlyAnswers(t *testing.T) {
	const reviewed = "title = \"Reviewed\"\n"
	h := newAnswerHost(t, map[string]string{
		"acted":    "title = \"Acted\"\n[act]\nscript = \"acts/grant.sh\"\n",
		"reviewed": reviewed,
		"terminal": "title = \"Terminal\"\nproof = \"terminal\"\n",
	}, func(s *sandbox) {
		writeFile(t, filepath.Join(s.dir, ".satelle", "acts", "grant.sh"), "#!/bin/sh\necho 'identity: x'\necho 'result: y'\n", 0o755)
	})
	reqs := map[string]string{}
	for _, class := range []string{"acted", "reviewed", "terminal"} {
		reqs[class] = openRequestTo(h.s, h.item, class, answerOptions, answerPerson)
	}
	h.s.write(filepath.Join(".satelle", "skills", "answer-review.md"), "Review the request.\n")
	agents, _ := os.ReadFile(filepath.Join(h.s.dir, ".satelle", "agents.toml"))
	h.s.write(filepath.Join(".satelle", "agents.toml"), string(agents)+"\n[agents.answer-reviewer]\ncommand = \"claude\"\nmodel = \"rv-1\"\ntools = [\"Read\"]\n")
	declareRequestClass(h.s, "reviewed", reviewed+"[review]\nskill = \"answer-review\"\nagent = \"answer-reviewer\"\n")
	h.s.mustConfigValid()

	other := newSandbox(t)
	other.must("init")
	cases := []struct {
		name, project, request, why string
	}{
		{name: "act", request: reqs["acted"], why: "(class acted) declares act"},
		{name: "review", request: reqs["reviewed"], why: "(class reviewed) declares [review]"},
		{name: "terminal proof", request: reqs["terminal"], why: "(class terminal) takes the terminal proof"},
		{name: "not held", project: other.dir, request: reqs["acted"], why: other.dir + " is not a project whose chain is held on this machine"},
		{name: "unknown request", request: "req_unknown", why: "request req_unknown is not on this machine's ledger"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := h.chain(h.item)
			_, err := h.answer(&localpb.AnswerRequestRequest{ProjectPath: c.project, RequestId: c.request, Option: "a"})
			if status.Code(err) != codes.FailedPrecondition {
				t.Fatalf("%v, want FailedPrecondition", err)
			}
			info := errorInfo(err)
			if info == nil || info.GetReason() != localanswer.ReasonNeedsCLI {
				t.Fatalf("error info %+v", info)
			}
			msg := status.Convert(err).Message()
			want := "satelle request answer " + c.request + " --option a"
			if !strings.Contains(msg, c.why) || !strings.Contains(msg, want+" on a machine holding its chain") ||
				!strings.Contains(msg, "nothing was appended") || info.GetMetadata()["command"] != want {
				t.Fatalf("refusal %q, metadata %v", msg, info.GetMetadata())
			}
			if after := h.chain(h.item); after != before {
				t.Fatalf("the chain moved: %+v -> %+v", before, after)
			}
		})
	}
}

type answeredPayload struct {
	item.RequestAnswered
	Origin ledger.Origin `json:"origin"`
}

func decodeAnswered(t *testing.T, e ledger.Event) answeredPayload {
	t.Helper()
	if e.Kind != item.KindRequestAnswered {
		t.Fatalf("last event %s, want %s", e.Kind, item.KindRequestAnswered)
	}
	var p answeredPayload
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSatelledAnswerMatchesTheCLIAnswer(t *testing.T) {
	h := newAnswerHost(t, map[string]string{"decision": "title = \"Decision\"\n"})
	viaCLI := openRequestTo(h.s, h.item, "decision", answerOptions, answerPerson)
	h.s.must("request", "answer", viaCLI, "--option", "a", "--comment", "why")
	cliEv := h.lastEvent(h.item)
	viaRPC := openRequestTo(h.s, h.item, "decision", answerOptions, answerPerson)
	if _, err := h.answer(&localpb.AnswerRequestRequest{RequestId: viaRPC, Option: "a", Comment: "why"}); err != nil {
		t.Fatal(err)
	}
	rpcEv := h.lastEvent(h.item)
	c, r := decodeAnswered(t, cliEv), decodeAnswered(t, rpcEv)
	if c.Request != viaCLI || r.Request != viaRPC {
		t.Fatalf("answered requests %s, %s", c.Request, r.Request)
	}
	c.Request, r.Request = "", ""
	if cj, rj := mustMarshal(t, c), mustMarshal(t, r); cj != rj {
		t.Fatalf("payloads differ:\n  cli %s\n  rpc %s", cj, rj)
	}
	if r.Proof != item.AnswerProofUnverified || r.Session != "" || r.Origin.Identity != answerPerson || r.Origin.Worktree == "" {
		t.Fatalf("satelled's answer %+v", r)
	}
	if cliEv.Actor != rpcEv.Actor {
		t.Fatalf("actor %q via the CLI, %q via satelled", cliEv.Actor, rpcEv.Actor)
	}
}

func mustMarshal(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFollowPushesASatelledAnswer(t *testing.T) {
	srv := fakeserver.Start(t, devToken)
	a, b := followPair(t, srv, srv.URL)
	a.s.must("settings", "set", "server", srv.URL)
	signInPerson(t, a.s, answerPerson, srv.URL)
	declareRequestClass(a.s, "decision", "title = \"Decision\"\n")
	id := a.s.create("story", "--title", "answered on a", "--criteria", "c").ID
	req := openRequestTo(a.s, id, "decision", answerOptions, answerPerson)
	h := &answerHost{s: a.s, item: id}
	h.dial(t, a.ui)
	if _, err := h.answer(&localpb.AnswerRequestRequest{RequestId: req, Option: "a"}); err != nil {
		t.Fatal(err)
	}
	answeredOnServer := func() bool {
		for _, e := range srv.Events("shared", id) {
			if e.GetKind() == item.KindRequestAnswered {
				return true
			}
		}
		return false
	}
	time.Sleep(3 * time.Second)
	if answeredOnServer() {
		t.Fatal("satelle.dev holds the answer with no follow running: satelled pushed it")
	}
	startFollow(t, a)
	startFollow(t, b)
	within(t, "the answer on satelle.dev", answeredOnServer, storeHolds(srv, id))
	within(t, "the answer on B", func() bool {
		r := b.s.run("request", "get", req, "--json")
		var got item.RequestDetail
		return r.code == 0 && json.Unmarshal([]byte(r.out), &got) == nil && got.Status == item.RequestStatusAnswered && got.AnswerOption == "a"
	}, func() string { return b.s.run("request", "get", req).out })
}
