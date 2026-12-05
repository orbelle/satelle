package kernel

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
)

func answerKernel(t *testing.T) (*Kernel, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".satelle")
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, RequestsDir, "loose.toml"), "title = \"Loose\"\n")
	write(t, filepath.Join(root, RequestsDir, "strict.toml"), "title = \"Strict\"\nproof = \"terminal\"\n")
	k, err := Open(Options{Root: root})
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
	r, err := k.AnswerRequest(loose.ID, "a", "", "", nil, true, "me", nil)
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
	if _, err := k.AnswerRequest(strict.ID, "a", "", "", nil, false, "me", nil); err == nil || !strings.Contains(err.Error(), "terminal proof") {
		t.Errorf("a terminal class without a retype: %v", err)
	}
	if r, _ := k.Request(strict.ID); !r.Open() {
		t.Errorf("the refused answer changed the request: %+v", r)
	}
	if r, err := k.AnswerRequest(strict.ID, "b", "", "", nil, true, "me", nil); err != nil || r.AnsweredProof != item.AnswerProofTerminal {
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
	_, err = k.AnswerRequest(r.ID, "a", "", "", &zero, false, "me", nil)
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
	got, err := k.AnswerRequest(r.ID, "a", "", "", &zero, false, "me", nil)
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
	_, err = k.AnswerRequest(r.ID, "a", "", "", nil, false, "me", nil)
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
		if _, err := k.AnswerRequest(r.ID, "a", "", "", nil, false, "me", nil); err != nil {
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
	if _, err := k.AnswerRequest(strict.ID, item.Acknowledge, "", "", nil, false, "me", nil); err == nil || !strings.Contains(err.Error(), "terminal proof") {
		t.Errorf("ack under the terminal proof without a retype: %v", err)
	}
	if r, err := k.AnswerRequest(strict.ID, item.Acknowledge, "", "", nil, true, "me", nil); err != nil || r.AnswerOption != item.Acknowledge || r.AnsweredProof != item.AnswerProofTerminal {
		t.Errorf("ack under the terminal proof retyped: %+v %v", r, err)
	}
}
