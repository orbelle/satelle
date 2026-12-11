package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

func waitStore(t *testing.T) *ledger.Store {
	t.Helper()
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	s, err := ledger.OpenExisting(r.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func storeChain(t *testing.T, s *ledger.Store, id string) []ledger.Event {
	t.Helper()
	events, err := s.Read(id)
	if err != nil || len(events) == 0 {
		t.Fatalf("read %s: %v (%d events)", id, err, len(events))
	}
	return events
}

func lastOfKind(t *testing.T, events []ledger.Event, kind string) ledger.Event {
	t.Helper()
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Kind == kind {
			return events[i]
		}
	}
	t.Fatalf("no %s event", kind)
	return ledger.Event{}
}

func runtimeFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil {
			out = append(out, p)
		}
		return nil
	})
	slices.Sort(out)
	return out
}

func TestWaitAttachmentSinceEventReturnsAtOnce(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	id := createID(t, "story", "create", "--title", "parked", "--criteria", "answered")
	created := storeChain(t, waitStore(t), id)[0]
	if err := os.WriteFile(filepath.Join(dir, "answer.md"), []byte("yes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	must(t, "story", "attach", id, "--name", "decision-answer", "--file", "answer.md")
	att := lastOfKind(t, storeChain(t, waitStore(t), id), item.KindAttachmentAdd)

	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	before := runtimeFiles(t, r.Runtime)
	out := must(t, "story", "wait", id, "--for", "attachment:decision-answer", "--since", created.ID, "--timeout", "5s")
	if !strings.Contains(out, att.ID) || !strings.Contains(out, "attachment=decision-answer") {
		t.Fatalf("wait since the created event:\n%s", out)
	}
	if after := runtimeFiles(t, r.Runtime); !slices.Equal(before, after) {
		t.Errorf("the wait wrote to the runtime folder:\nbefore %v\nafter  %v", before, after)
	}

	at := created.At.Add(-time.Second).Format(time.RFC3339)
	out = must(t, "story", "wait", id, "--for", "attachment:decision-answer", "--since", at, "--timeout", "5s")
	if !strings.Contains(out, att.ID) {
		t.Fatalf("wait since an RFC3339 time:\n%s", out)
	}
}

func TestWaitDefaultSinceIsHead(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	id := createID(t, "story", "create", "--title", "parked", "--criteria", "answered")
	if err := os.WriteFile(filepath.Join(dir, "answer.md"), []byte("yes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	must(t, "story", "attach", id, "--name", "decision-answer", "--file", "answer.md")
	out, err := run(t, "", "story", "wait", id, "--for", "attachment:decision-answer", "--timeout", "1s")
	if ExitCodeOf(err) != ExitTimeout {
		t.Fatalf("an attachment before the head counted: exit %d, %v\n%s", ExitCodeOf(err), err, out)
	}
}

func TestWaitStatus(t *testing.T) {
	isolate(t)
	must(t, "init")
	id := createID(t, "story", "create", "--title", "parked", "--criteria", "answered")
	created := storeChain(t, waitStore(t), id)[0]
	must(t, "story", "set", id, "--status", "done")
	out := must(t, "story", "wait", id, "--for", "status:done", "--since", created.ID, "--timeout", "5s")
	if !strings.Contains(out, item.KindTransitioned) || !strings.Contains(out, "status=done") {
		t.Fatalf("wait for status:done:\n%s", out)
	}
	_, err := run(t, "", "story", "wait", id, "--for", "status:nowhere", "--since", created.ID, "--timeout", "1s")
	if ExitCodeOf(err) != ExitTimeout {
		t.Fatalf("a state never reached returned: exit %d, %v", ExitCodeOf(err), err)
	}
}

func TestWaitRefusesBadFor(t *testing.T) {
	isolate(t)
	must(t, "init")
	id := createID(t, "story", "create", "--title", "parked", "--criteria", "answered")
	for _, args := range [][]string{
		{"--for", "nonsense"}, {"--for", "attachment:"}, {"--for", "status:"}, {"--for", "request:"}, {},
	} {
		_, err := run(t, "", append([]string{"story", "wait", id, "--timeout", "1s"}, args...)...)
		if err == nil || ExitCodeOf(err) != ExitError || !strings.Contains(err.Error(), waitForms) {
			t.Errorf("%v: %v", args, err)
		}
	}
	if _, err := run(t, "", "story", "wait", id, "--for", "event", "--since", "evt_nope", "--timeout", "1s"); err == nil || !strings.Contains(err.Error(), "--since") {
		t.Errorf("an unknown --since: %v", err)
	}
	if _, err := run(t, "", "story", "wait", id, "--for", "request:req_nope", "--timeout", "1s"); ExitCodeOf(err) != ExitError || !strings.Contains(err.Error(), "request req_nope is not on "+id+"'s chain") {
		t.Errorf("an unknown request: %v", err)
	}
	if _, err := run(t, "", "story", "wait", "sto_missing", "--for", "event", "--timeout", "1s"); err == nil || !strings.Contains(err.Error(), "not in the local runtime ledger") {
		t.Errorf("an unknown item: %v", err)
	}
	if _, err := run(t, "", "task", "wait", id, "--for", "event", "--timeout", "1s"); err == nil || !strings.Contains(err.Error(), "not a task") {
		t.Errorf("a kind mismatch: %v", err)
	}
}

func TestWaitTimeoutExits3(t *testing.T) {
	isolate(t)
	must(t, "init")
	id := createID(t, "story", "create", "--title", "parked", "--criteria", "answered")
	start := time.Now()
	_, err := run(t, "", "story", "wait", id, "--for", "attachment:never", "--timeout", "1s")
	if ExitCodeOf(err) != ExitTimeout || ExitTimeout != 3 {
		t.Fatalf("exit %d, want 3: %v", ExitCodeOf(err), err)
	}
	if msg := err.Error(); !strings.Contains(msg, "1s") || !strings.Contains(msg, "timeout") {
		t.Errorf("the message does not name the timeout: %s", msg)
	}
	if took := time.Since(start); took < time.Second {
		t.Errorf("returned after %s, before the timeout", took)
	}
}

func testChain(t *testing.T) (*ledger.Store, ledger.Event) {
	t.Helper()
	s, err := ledger.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e, err := s.Append("sto_w", item.KindCreated, "me", map[string]string{"kind": "story"})
	if err != nil {
		t.Fatal(err)
	}
	return s, e
}

func attachmentMatch(name string) func(ledger.Event) bool {
	return waitTarget{kind: "attachment", value: name}.match
}

func TestWaitForEventAttachmentLands(t *testing.T) {
	s, head := testChain(t)
	go func() {
		time.Sleep(50 * time.Millisecond)
		s.Append("sto_w", item.KindAttachmentAdd, "me", item.Attachment{Name: "other"})
		time.Sleep(50 * time.Millisecond)
		s.Append("sto_w", item.KindAttachmentAdd, "me", item.Attachment{Name: "decision-answer"})
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	e, err := waitForEvent(ctx, s, "sto_w", attachmentMatch("decision-answer"), waitCursor{ID: head.ID, At: head.At}, 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	var a item.Attachment
	if e.Decode(&a); a.Name != "decision-answer" {
		t.Fatalf("returned %s %+v", e.Kind, a)
	}
}

func TestWaitForAnyEvent(t *testing.T) {
	s, head := testChain(t)
	var want ledger.Event
	done := make(chan struct{})
	go func() {
		time.Sleep(50 * time.Millisecond)
		want, _ = s.Append("sto_w", item.KindUpdated, "me", map[string]string{"title": "t"})
		close(done)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	e, err := waitForEvent(ctx, s, "sto_w", waitTarget{kind: "event"}.match, waitCursor{ID: head.ID, At: head.At}, 10*time.Millisecond)
	<-done
	if err != nil || e.ID != want.ID {
		t.Fatalf("got %s (%v), want %s", e.ID, err, want.ID)
	}
}

func runNoTimeoutWait(t *testing.T, beforeWait func(ctx context.Context)) {
	t.Helper()
	s, head := testChain(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var fired atomic.Bool
	time.AfterFunc(300*time.Millisecond, func() {
		fired.Store(true)
		cancel()
	})
	if beforeWait != nil {
		beforeWait(ctx)
	}
	_, err := waitForEvent(ctx, s, "sto_w", attachmentMatch("never"), waitCursor{ID: head.ID, At: head.At}, 10*time.Millisecond)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v, want context.Canceled", err)
	}
	if !fired.Load() {
		t.Fatal("returned before the interrupt")
	}
}

func TestWaitNoTimeoutRunsUntilCancelled(t *testing.T) {
	runNoTimeoutWait(t, nil)
}

func TestWaitNoTimeoutStartDelayedPastCancel(t *testing.T) {
	runNoTimeoutWait(t, func(ctx context.Context) { <-ctx.Done() })
}

func TestWaitSeesImportedEvent(t *testing.T) {
	local, head := testChain(t)
	other, err := ledger.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Import(storeChain(t, local, "sto_w")); err != nil {
		t.Fatal(err)
	}
	remote, err := other.Append("sto_w", item.KindAttachmentAdd, "elsewhere", item.Attachment{Name: "decision-answer"})
	if err != nil {
		t.Fatal(err)
	}
	pulled := make(chan time.Time, 1)
	go func() {
		time.Sleep(100 * time.Millisecond)
		events, _ := other.Read("sto_w")
		if _, err := local.Import(events); err != nil {
			t.Error(err)
		}
		pulled <- time.Now()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	e, err := waitForEvent(ctx, local, "sto_w", attachmentMatch("decision-answer"), waitCursor{ID: head.ID, At: head.At}, waitPoll())
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != remote.ID {
		t.Fatalf("returned %s, want the imported %s", e.ID, remote.ID)
	}
	if lag := time.Since(<-pulled); lag > 2*followPoll+time.Second {
		t.Errorf("returned %s after the pull", lag)
	}
}

func TestWaitUsesFollowPoll(t *testing.T) {
	if waitPoll() != followPoll || followPoll != 500*time.Millisecond {
		t.Fatalf("wait polls at %s, ledger following at %s", waitPoll(), followPoll)
	}
}

func TestWaitHelpDescribesBackgroundWait(t *testing.T) {
	isolate(t)
	must(t, "init")
	for _, out := range []string{must(t, "story", "wait", "--help"), must(t, "help", "workflows")} {
		flat := strings.Join(strings.Fields(out), " ")
		for _, want := range []string{"story wait", "background command", "sends no message"} {
			if !strings.Contains(flat, want) {
				t.Errorf("help lacks %q:\n%s", want, out)
			}
		}
	}
}

func TestWaitRequestOutcomes(t *testing.T) {
	id := answerSetup(t, map[string]string{"hold": "title = \"Hold\"\nblocks = true\n", "relayed": relayClass})
	noted := openWithBody(t, id, "hold", optionsBody, "--to", "ada@example.com")
	withdrawn := openWithBody(t, id, "hold", optionsBody, "--to", "ada@example.com")
	answered := openWithBody(t, id, "relayed", optionsBody, "--to", "ada@example.com")
	since := requestRow(t, noted).OpenedEvent
	must(t, "request", "withdraw", withdrawn)
	if _, err := run(t, "", "story", "wait", id, "--for", "request:"+noted, "--since", since, "--timeout", "200ms"); ExitCodeOf(err) != ExitTimeout {
		t.Fatalf("another request's outcome satisfied the wait: exit %d, want 3: %v", ExitCodeOf(err), err)
	}
	must(t, "request", "note", noted, "--body", "still thinking")
	must(t, "request", "relay", answered, "--option", "a", "--source", "chat", "--session", "s-1")
	for req, want := range map[string]string{
		noted:     item.KindRequestNoted + " request=" + noted + " noted",
		withdrawn: item.KindRequestWithdrawn + " request=" + withdrawn + " withdrawn",
		answered:  item.KindRequestAnswered + " request=" + answered + " answered=a",
	} {
		out := must(t, "story", "wait", id, "--for", "request:"+req, "--since", since, "--timeout", "5s")
		if !strings.HasSuffix(strings.TrimSpace(out), " "+id+" "+want) {
			t.Errorf("wait for %s printed %q, want the line to end %q", req, out, id+" "+want)
		}
	}
}

func TestWaitRequestLandsLater(t *testing.T) {
	s, head := testChain(t)
	target, err := parseWaitFor("request:req_1")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		s.Append("sto_w", item.KindRequestWithdrawn, "me", item.RequestWithdrawn{Request: "req_2"})
		time.Sleep(50 * time.Millisecond)
		s.Append("sto_w", item.KindRequestAnswered, "me", item.RequestAnswered{Request: "req_1", Option: "b"})
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	e, err := waitForEvent(ctx, s, "sto_w", target.match, waitCursor{ID: head.ID, At: head.At}, 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if got := target.detail(e); e.Kind != item.KindRequestAnswered || got != "request=req_1 answered=b" {
		t.Fatalf("returned %s %q", e.Kind, got)
	}
	if got := target.detail(ledger.Event{Kind: item.KindRequestAnswered, Payload: []byte(`{"request":"req_1","body":"free text"}`)}); got != "request=req_1 answered" {
		t.Errorf("a text answer's detail %q, want request=req_1 answered", got)
	}
}
