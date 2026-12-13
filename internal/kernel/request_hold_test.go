package kernel

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
)

const holdBody = `{"question":"q","options":["a","b"]}`

func holdKernel(t *testing.T) (*Kernel, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".satelle")
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, RequestsDir, "hold.toml"), "title = \"Hold\"\nblocks = true\n[roles]\nops = [\"bob@example.com\"]\n")
	write(t, filepath.Join(root, RequestsDir, "note.toml"), "title = \"Note\"\n")
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	k.Identity = "ada@example.com"
	it := mustCreate(t, k, item.Fields{Kind: ptr("story"), Title: ptr("held")})
	return k, it.ID
}

func openHold(t *testing.T, k *Kernel, id, class string, to []string, role string) item.Request {
	t.Helper()
	r, err := k.OpenRequest(id, class, holdBody, to, role, "", "me")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func wantHold(t *testing.T, err error, verb string, wants ...string) {
	t.Helper()
	var he *RequestHoldError
	if !errors.As(err, &he) {
		t.Fatalf("%s: got %v, want a RequestHoldError", verb, err)
	}
	if he.Verb != verb {
		t.Errorf("hold verb %q, want %q", he.Verb, verb)
	}
	for _, w := range wants {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("%s refusal lacks %q: %v", verb, w, err)
		}
	}
}

func TestBlockingRequestHoldsTransitionAndPerform(t *testing.T) {
	k, id := holdKernel(t)
	r := openHold(t, k, id, "hold", []string{"ada@example.com"}, "")
	if !r.Blocks {
		t.Fatalf("a blocking class's request folds Blocks false: %+v", r)
	}
	before := chainCount(t, k, id, item.KindTransitioned)
	_, err := k.Transition(context.Background(), id, "done", "me")
	wantHold(t, err, HoldTransition, r.ID, "ada@example.com", "--for request:"+r.ID)
	if got := chainCount(t, k, id, item.KindTransitioned); got != before {
		t.Errorf("a held transition appended %d transitioned events", got-before)
	}
	_, err = k.Perform(context.Background(), id, "me")
	wantHold(t, err, HoldPerform, r.ID, "ada@example.com")
	if mv, err := k.NextMove(id, "s-1"); err != nil || mv.Owed() {
		t.Errorf("a held item owes a move: %+v %v", mv, err)
	}
}

func TestNonBlockingRequestDoesNotHold(t *testing.T) {
	k, id := holdKernel(t)
	r := openHold(t, k, id, "note", []string{"ada@example.com"}, "")
	if r.Blocks {
		t.Fatalf("a class with no blocks key folds Blocks true: %+v", r)
	}
	if res, err := k.Transition(context.Background(), id, "done", "me"); err != nil || !res.Moved {
		t.Errorf("an item with a non-blocking request did not move: %+v %v", res, err)
	}
}

func TestRoleAddressedHoldNamesTheRole(t *testing.T) {
	k, id := holdKernel(t)
	openHold(t, k, id, "hold", nil, "ops")
	_, err := k.Transition(context.Background(), id, "done", "me")
	wantHold(t, err, HoldTransition, "role:ops")
}

func TestWithdrawReleasesTheHold(t *testing.T) {
	k, id := holdKernel(t)
	r := openHold(t, k, id, "hold", []string{"ada@example.com"}, "")
	if _, err := k.NoteRequest(r.ID, "still thinking", "", "me"); err != nil {
		t.Fatal(err)
	}
	_, err := k.Transition(context.Background(), id, "done", "me")
	wantHold(t, err, HoldTransition, r.ID)
	if _, err := k.WithdrawRequest(r.ID, "", "me"); err != nil {
		t.Fatal(err)
	}
	if res, err := k.Transition(context.Background(), id, "done", "me"); err != nil || !res.Moved {
		t.Errorf("a withdrawn request still holds: %+v %v", res, err)
	}
}

func TestAnswerReleasesOnlyItsHold(t *testing.T) {
	k, id := holdKernel(t)
	first := openHold(t, k, id, "hold", []string{"ada@example.com"}, "")
	second := openHold(t, k, id, "hold", []string{"bob@example.com"}, "")
	if _, err := k.AnswerRequest(first.ID, "a", "", "", "", nil, true, "me", nil); err != nil {
		t.Fatal(err)
	}
	_, err := k.Transition(context.Background(), id, "done", "me")
	wantHold(t, err, HoldTransition, second.ID, "bob@example.com")
	if strings.Contains(err.Error(), first.ID) {
		t.Errorf("the refusal names the answered request %s: %v", first.ID, err)
	}
	k.Identity = "bob@example.com"
	if _, err := k.AnswerRequest(second.ID, "b", "", "", "", nil, true, "me", nil); err != nil {
		t.Fatal(err)
	}
	if res, err := k.Transition(context.Background(), id, "done", "me"); err != nil || !res.Moved {
		t.Errorf("answered requests still hold: %+v %v", res, err)
	}
}
