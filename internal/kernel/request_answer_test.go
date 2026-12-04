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
	r, err := k.AnswerRequest(loose.ID, "a", "", "", true, "me")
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
	if _, err := k.AnswerRequest(strict.ID, "a", "", "", false, "me"); err == nil || !strings.Contains(err.Error(), "terminal proof") {
		t.Errorf("a terminal class without a retype: %v", err)
	}
	if r, _ := k.Request(strict.ID); !r.Open() {
		t.Errorf("the refused answer changed the request: %+v", r)
	}
	if r, err := k.AnswerRequest(strict.ID, "b", "", "", true, "me"); err != nil || r.AnsweredProof != item.AnswerProofTerminal {
		t.Errorf("a terminal class retyped: %+v %v", r, err)
	}
}

func TestCheckAnswerAckOnARequestWithNoOptions(t *testing.T) {
	k, id := answerKernel(t)
	loose, err := k.OpenRequest(id, "loose", "Run scripts/break-glass.sh\n", []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := k.CheckAnswer(loose.ID, item.Acknowledge, "", ""); err != nil {
		t.Errorf("ack on a request with no options: %v", err)
	}
	if _, _, err := k.CheckAnswer(loose.ID, "a", "", ""); err == nil || !strings.Contains(err.Error(), "lists no options") {
		t.Errorf("an unlisted option on a request with no options: %v", err)
	}
	strict, err := k.OpenRequest(id, "strict", `{"question":"Did you run it?"}`, []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.AnswerRequest(strict.ID, item.Acknowledge, "", "", false, "me"); err == nil || !strings.Contains(err.Error(), "terminal proof") {
		t.Errorf("ack under the terminal proof without a retype: %v", err)
	}
	if r, err := k.AnswerRequest(strict.ID, item.Acknowledge, "", "", true, "me"); err != nil || r.AnswerOption != item.Acknowledge || r.AnsweredProof != item.AnswerProofTerminal {
		t.Errorf("ack under the terminal proof retyped: %+v %v", r, err)
	}
}
