package kernel

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func answerKernel(t *testing.T) (*Kernel, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".satelle")
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, RequestsDir, "loose.toml"), "title = \"Loose\"\n")
	write(t, filepath.Join(root, RequestsDir, "strict.toml"), "title = \"Strict\"\nproof = \"terminal\"\n")
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	k.Identity = "ada@example.com"
	it := mustCreate(t, k, item.Fields{Kind: ptr("story"), Title: ptr("needs a person")})
	return k, it.ID
}

func TestAnswerRequestMarksTheProof(t *testing.T) {
	k, id := answerKernel(t)
	body := `{"question":"q","options":["a","b"]}`
	loose, err := k.OpenRequest(id, "loose", body, []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	r, err := k.AnswerRequest(loose.ID, "a", "", "", "", nil, true, "me", nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.AnsweredProof != item.AnswerProofUnverified {
		t.Errorf("an unverified class retyped: proof %q, want unverified", r.AnsweredProof)
	}
	strict, err := k.OpenRequest(id, "strict", body, []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.AnswerRequest(strict.ID, "a", "", "", "", nil, false, "me", nil); err == nil || !strings.Contains(err.Error(), "terminal proof") {
		t.Errorf("a terminal class without a retype: %v", err)
	}
	if r, _ := k.Request(strict.ID); !r.Open() {
		t.Errorf("the refused answer changed the request: %+v", r)
	}
	if r, err := k.AnswerRequest(strict.ID, "b", "", "", "", nil, true, "me", nil); err != nil || r.AnsweredProof != item.AnswerProofTerminal {
		t.Errorf("a terminal class retyped: %+v %v", r, err)
	}
}

func chainCount(t *testing.T, k *Kernel, itemID, kind string) int {
	t.Helper()
	evs, err := k.Ledger.Read(itemID)
	if err != nil {
		t.Fatal(err)
	}
	return len(eventKinds(evs, kind))
}

func TestAnswerRacingAnAmendmentIsRefused(t *testing.T) {
	k, id := answerKernel(t)
	r, err := k.OpenRequest(id, "loose", `{"question":"q","options":["a","b"]}`, []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	amended := `{"question":"q2","options":["a","b"]}`
	once := false
	k.requestTailHook = func(string) {
		if once {
			return
		}
		once = true
		k.requestTailHook = nil
		if _, err := k.AmendRequest(r.ID, amended, "", "me"); err != nil {
			t.Fatal(err)
		}
	}
	zero := 0
	_, err = k.AnswerRequest(r.ID, "a", "", "", "", &zero, false, "me", nil)
	if err == nil || !strings.Contains(err.Error(), "body version 1") || !strings.Contains(err.Error(), "amended at") {
		t.Fatalf("an answer to version 0 after an amendment landed: %v", err)
	}
	if n := chainCount(t, k, id, item.KindRequestAnswered); n != 0 {
		t.Errorf("request.answered events: %d, want 0", n)
	}
	got, _ := k.Request(r.ID)
	if !got.Open() || got.Body != amended || got.BodyVersion != 1 {
		t.Errorf("row after the refused answer: %+v", got)
	}
}

func TestAnswerAfterAnUnrelatedEventIsRecorded(t *testing.T) {
	k, id := answerKernel(t)
	r, err := k.OpenRequest(id, "loose", `{"question":"q","options":["a","b"]}`, []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	k.requestTailHook = func(string) {
		k.requestTailHook = nil
		if _, err := k.NoteRequest(r.ID, "meanwhile", "", "me"); err != nil {
			t.Fatal(err)
		}
	}
	zero := 0
	got, err := k.AnswerRequest(r.ID, "a", "", "", "", &zero, false, "me", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.AnswerVersion == nil || *got.AnswerVersion != 0 || got.Status != item.RequestStatusAnswered {
		t.Errorf("answer after a moved tail: %+v", got)
	}
}

func TestRequestAppendStopsWhenTheChainKeepsMoving(t *testing.T) {
	k, id := answerKernel(t)
	r, err := k.OpenRequest(id, "loose", `{"question":"q","options":["a","b"]}`, []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	k.requestTailHook = func(itemID string) {
		if _, err := k.append(itemID, item.KindRequestNoted, "me", item.RequestNoted{Request: r.ID, Body: "again"}); err != nil {
			t.Fatal(err)
		}
	}
	_, err = k.AnswerRequest(r.ID, "a", "", "", "", nil, false, "me", nil)
	if err == nil || !strings.Contains(err.Error(), "kept moving") {
		t.Fatalf("a chain moving on every attempt: %v", err)
	}
	if n := chainCount(t, k, id, item.KindRequestAnswered); n != 0 {
		t.Errorf("request.answered events: %d, want 0", n)
	}
	if n := chainCount(t, k, id, item.KindRequestNoted); n != requestAppendAttempts {
		t.Errorf("attempts: %d, want %d", n, requestAppendAttempts)
	}
}

func TestAmendRacingAnAnswerIsRefused(t *testing.T) {
	k, id := answerKernel(t)
	opened := `{"question":"q","options":["a","b"]}`
	r, err := k.OpenRequest(id, "loose", opened, []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	k.requestTailHook = func(string) {
		k.requestTailHook = nil
		if _, err := k.AnswerRequest(r.ID, "a", "", "", "", nil, false, "me", nil); err != nil {
			t.Fatal(err)
		}
	}
	_, err = k.AmendRequest(r.ID, `{"question":"q2","options":["a"]}`, "", "me")
	if err == nil || !strings.Contains(err.Error(), "answered") {
		t.Fatalf("an amendment racing an answer: %v", err)
	}
	if n := chainCount(t, k, id, item.KindRequestAmended); n != 0 {
		t.Errorf("request.amended events: %d, want 0", n)
	}
	got, _ := k.Request(r.ID)
	if got.Body != opened || got.BodyVersion != 0 || got.Status != item.RequestStatusAnswered {
		t.Errorf("row after the refused amendment: %+v", got)
	}
}

func TestCheckAnswerAckOnARequestWithNoOptions(t *testing.T) {
	k, id := answerKernel(t)
	loose, err := k.OpenRequest(id, "loose", "Run scripts/break-glass.sh\n", []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := k.CheckAnswer(loose.ID, item.Acknowledge, "", "", nil); err != nil {
		t.Errorf("ack on a request with no options: %v", err)
	}
	if _, _, err := k.CheckAnswer(loose.ID, "a", "", "", nil); err == nil || !strings.Contains(err.Error(), "lists no options") {
		t.Errorf("an unlisted option on a request with no options: %v", err)
	}
	strict, err := k.OpenRequest(id, "strict", `{"question":"Did you run it?"}`, []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.AnswerRequest(strict.ID, item.Acknowledge, "", "", "", nil, false, "me", nil); err == nil || !strings.Contains(err.Error(), "terminal proof") {
		t.Errorf("ack under the terminal proof without a retype: %v", err)
	}
	if r, err := k.AnswerRequest(strict.ID, item.Acknowledge, "", "", "", nil, true, "me", nil); err != nil || r.AnswerOption != item.Acknowledge || r.AnsweredProof != item.AnswerProofTerminal {
		t.Errorf("ack under the terminal proof retyped: %+v %v", r, err)
	}
}

func acceptKernel(t *testing.T) (*Kernel, string, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".satelle")
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, RequestsDir, "agents-only.toml"), "title = \"Agents\"\naccept = [\"relayed\"]\n")
	write(t, filepath.Join(root, RequestsDir, "person-only.toml"), "title = \"Person\"\naccept = [\"person\"]\n")
	write(t, filepath.Join(root, RequestsDir, "default.toml"), "title = \"Default\"\n")
	write(t, filepath.Join(root, RequestsDir, "independent-only.toml"), "title = \"Independent\"\naccept = [\"independent\"]\n")
	k := openAcceptKernel(t, root)
	it := mustCreate(t, k, item.Fields{Kind: ptr("story"), Title: ptr("needs an answer")})
	return k, it.ID, root
}

func openAcceptKernel(t *testing.T, root string) *Kernel {
	t.Helper()
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	k.Identity = "ada@example.com"
	return k
}

const acceptBody = `{"question":"q","options":["a","b"]}`

func TestAnswerKindOutsideTheStampIsRefused(t *testing.T) {
	k, id, _ := acceptKernel(t)
	open := func(class string) string {
		r, err := k.OpenRequest(id, class, acceptBody, []string{"ada@example.com"}, "", "", "me")
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	agents, person, indep := open("agents-only"), open("person-only"), open("independent-only")
	if _, err := k.AnswerRequest(agents, "a", "", "", "", nil, false, "me", nil); err == nil ||
		!strings.Contains(err.Error(), "agents-only") || !strings.Contains(err.Error(), "accepts relayed;") {
		t.Errorf("a person's answer on agents-only: %v", err)
	}
	if _, err := k.RelayAnswer(person, "a", "", "", "chat", "", "s-1", nil, "me"); err == nil || !strings.Contains(err.Error(), "accepts person;") {
		t.Errorf("relay on person-only: %v", err)
	} else if want := "request " + person + " (class person-only) accepts person; a relayed answer is not one of them, and nothing was appended"; err.Error() != want || strings.Contains(err.Error(), "withdraw") {
		t.Errorf("relay on person-only = %q, want today's text %q", err, want)
	}
	if _, err := k.IndependentAnswer(agents, "a", "", "", "r.md", "s-1", nil, "me"); err == nil || !strings.Contains(err.Error(), "accepts relayed;") {
		t.Errorf("independent on agents-only: %v", err)
	}
	if _, err := k.RelayAnswer(indep, "a", "", "", "chat", "", "s-1", nil, "me"); err == nil || !strings.Contains(err.Error(), "accepts independent;") {
		t.Errorf("relay on independent-only: %v", err)
	}
	if n := chainCount(t, k, id, item.KindRequestAnswered); n != 0 {
		t.Errorf("%d request.answered appended", n)
	}
}

func openedAccept(t *testing.T, k *Kernel, itemID, req string) []string {
	t.Helper()
	evs, err := k.Ledger.Read(itemID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Kind != item.KindRequestOpened {
			continue
		}
		var p item.RequestOpened
		if err := e.Decode(&p); err != nil {
			t.Fatal(err)
		}
		if p.Request == req {
			return p.Accept
		}
	}
	t.Fatalf("no request.opened for %s", req)
	return nil
}

func TestAcceptStampOutlivesTheClassFile(t *testing.T) {
	k, id, root := acceptKernel(t)
	first, err := k.OpenRequest(id, "agents-only", acceptBody, []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	second, err := k.OpenRequest(id, "agents-only", acceptBody, []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	if got := openedAccept(t, k, id, first.ID); strings.Join(got, ",") != "relayed" {
		t.Errorf("agents-only stamped %v", got)
	}
	plain, err := k.OpenRequest(id, "default", acceptBody, []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	if got := openedAccept(t, k, id, plain.ID); strings.Join(got, ",") != "person,relayed" {
		t.Errorf("a class with no accept stamped %v, want person,relayed", got)
	}

	write(t, filepath.Join(root, RequestsDir, "agents-only.toml"), "title = \"Agents\"\n")
	k = openAcceptKernel(t, root)
	if r, err := k.RelayAnswer(first.ID, "a", "", "", "chat", "", "s-1", nil, "me"); err != nil || r.AnsweredProof != item.AnswerProofRelayed {
		t.Errorf("relay after the class dropped accept: %+v %v", r, err)
	}
	if _, err := k.AnswerRequest(second.ID, "a", "", "", "", nil, false, "me", nil); err == nil || !strings.Contains(err.Error(), "accepts relayed;") {
		t.Errorf("a person's answer after the class dropped accept: %v", err)
	}

	if _, err := k.append(id, item.KindRequestOpened, "me", map[string]any{
		"request": "req_unstamped", "class": "agents-only", "body": acceptBody, "addressee": []string{"ada@example.com"}, "state": "", "session": "",
	}); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, RequestsDir, "agents-only.toml"), "title = \"Agents\"\naccept = [\"relayed\"]\n")
	k = openAcceptKernel(t, root)
	if _, err := k.RelayAnswer("req_unstamped", "a", "", "", "chat", "", "s-1", nil, "me"); err == nil || !strings.Contains(err.Error(), "accepts person;") ||
		!strings.Contains(err.Error(), "class agents-only now accepts relayed") {
		t.Errorf("relay on an unstamped request: %v", err)
	}
}

func TestRelayOnADefaultClass(t *testing.T) {
	k, id, _ := acceptKernel(t)
	open := func() string {
		r, err := k.OpenRequest(id, "default", acceptBody, []string{"ada@example.com"}, "", "", "me")
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	relayed, indep := open(), open()
	r, err := k.RelayAnswer(relayed, "a", "", "", "chat", "", "s-1", nil, "me")
	if err != nil || r.AnsweredProof != item.AnswerProofRelayed || r.AnsweredSource != "chat" {
		t.Errorf("relay on a class with no accept: %+v %v", r, err)
	}
	if _, err := k.IndependentAnswer(indep, "a", "", "", "r.md", "s-1", nil, "me"); err == nil ||
		!strings.Contains(err.Error(), "accepts person, relayed;") || strings.Contains(err.Error(), "withdraw") {
		t.Errorf("independent on a class with no accept: %v", err)
	}
}

func TestRefusalHintsReopenWhenTheClassNowAccepts(t *testing.T) {
	k, id, root := acceptKernel(t)
	legacy := filepath.Join(root, RequestsDir, "legacy.toml")
	write(t, legacy, "title = \"Legacy\"\naccept = [\"person\"]\n")
	k = openAcceptKernel(t, root)
	r, err := k.OpenRequest(id, "legacy", acceptBody, []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	if got := openedAccept(t, k, id, r.ID); strings.Join(got, ",") != "person" {
		t.Fatalf("legacy stamped %v", got)
	}

	write(t, legacy, "title = \"Legacy\"\n")
	k = openAcceptKernel(t, root)
	_, err = k.RelayAnswer(r.ID, "a", "", "", "chat", "", "s-1", nil, "me")
	for _, want := range []string{"accepts person;", "class legacy now accepts relayed", "withdraw it (satelle request withdraw " + r.ID + ") and re-open it"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("relay on a person-stamped request of a class that now accepts relayed: %v, want %q", err, want)
		}
	}
	if _, err := k.IndependentAnswer(r.ID, "a", "", "", "r.md", "s-1", nil, "me"); err == nil || strings.Contains(err.Error(), "withdraw") {
		t.Errorf("independent when the class does not accept it: %v", err)
	}

	write(t, legacy, "title = \"Legacy\"\naccept = [\"person\", \"independent\"]\n")
	k = openAcceptKernel(t, root)
	if _, err := k.IndependentAnswer(r.ID, "a", "", "", "r.md", "s-1", nil, "me"); err == nil || !strings.Contains(err.Error(), "class legacy now accepts independent") {
		t.Errorf("independent when the class now accepts it: %v", err)
	}
	if n := chainCount(t, k, id, item.KindRequestAnswered); n != 0 {
		t.Errorf("%d request.answered appended", n)
	}
}

func TestCLIOnlyAnswer(t *testing.T) {
	k, _ := answerKernel(t)
	r := item.Request{ID: "req_1", Class: "c"}
	cases := []struct {
		class *workflow.RequestClass
		want  string
	}{
		{&workflow.RequestClass{Act: &workflow.RequestAct{Script: "acts/grant.sh"}}, "declares act .satelle/acts/grant.sh"},
		{&workflow.RequestClass{Review: &workflow.RequestGate{Skill: "s"}}, "declares [review]"},
		{&workflow.RequestClass{Proof: workflow.ProofTerminal}, "takes the terminal proof (it needs a controlling terminal)"},
		{&workflow.RequestClass{Title: "plain"}, ""},
		{nil, ""},
	}
	for _, c := range cases {
		if got := k.CLIOnlyAnswer(r, c.class); got != c.want {
			t.Errorf("CLIOnlyAnswer(%+v) = %q, want %q", c.class, got, c.want)
		}
	}
	if got := k.CLIOnlyAnswer(item.Request{ID: "req_2", Act: &item.RequestAct{Script: "acts/x.sh"}}, &workflow.RequestClass{}); got != "declares act acts/x.sh" {
		t.Errorf("a request's stamped act: %q", got)
	}
}
