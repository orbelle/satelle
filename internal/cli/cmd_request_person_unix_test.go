//go:build !windows

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
)

func countingJudge(t *testing.T) (bin string, reply func(verdict string), runs func() int) {
	t.Helper()
	bin = filepath.Join(t.TempDir(), "claude")
	script := "#!/bin/sh\ncat > /dev/null\necho run >> \"$0.runs\"\ncat \"$0.reply\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	reply = func(verdict string) {
		answer, _ := json.Marshal(map[string]string{"verdict": verdict, "notes": "judged " + verdict})
		result, _ := json.Marshal(map[string]any{"result": "judged\n" + string(answer), "usage": map[string]int{"input_tokens": 1, "output_tokens": 1}})
		if err := os.WriteFile(bin+".reply", append(result, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runs = func() int {
		b, err := os.ReadFile(bin + ".runs")
		if os.IsNotExist(err) {
			return 0
		}
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(b), "run\n")
	}
	return bin, reply, runs
}

func TestRequestNotePersonFlag(t *testing.T) {
	isolate(t)
	must(t, "init")
	signInWithPrincipal(t, "ada@example.com", "Ada", "usr_1")
	bin, reply, runs := countingJudge(t)
	agents, err := os.ReadFile(filepath.Join(".satelle", "agents.toml"))
	if err != nil {
		t.Fatal(err)
	}
	agents = append(agents, []byte("\n[agents.note-judge]\ncommand = \""+bin+"\"\nmodel = \"fake\"\ntools = [\"Read\"]\n")...)
	if err := os.WriteFile(filepath.Join(".satelle", "agents.toml"), agents, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(".satelle", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(".satelle", "skills", "review-request.md"), []byte("Review the request.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	declareClass(t, "guarded", "title = \"Guarded\"\n[review]\nskill = \"review-request\"\nagent = \"note-judge\"\n")
	id := createID(t, "story", "create", "--title", "x", "--criteria", "c")
	reply("accept")
	mine := openRequest(t, id, "guarded", "--to", "ada@example.com")
	bobs := openRequest(t, id, "guarded", "--to", "bob@example.com")
	reply("reject")
	noted := func() int {
		n := 0
		for _, e := range chainKinds(t, id) {
			if e.Kind == item.KindRequestNoted {
				n++
			}
		}
		return n
	}

	before := runs()
	if out := must(t, "request", "note", mine, "--body", "withdraw it, I changed my mind", "--person"); strings.TrimSpace(out) != mine+" noted" {
		t.Errorf("the person's note printed %q", out)
	}
	if got := runs(); got != before {
		t.Errorf("the review gate ran %d time(s) for the person's note, want 0", got-before)
	}
	evs := chainKinds(t, id)
	last := evs[len(evs)-1]
	var p struct {
		Request, Body, Session string
		Origin                 struct{ Identity string }
	}
	if err := json.Unmarshal(last.Payload, &p); err != nil || last.Kind != item.KindRequestNoted {
		t.Fatalf("last event %s %s", last.Kind, last.Payload)
	}
	if p.Request != mine || p.Body != "withdraw it, I changed my mind" || p.Session != "" || p.Origin.Identity != "ada@example.com" {
		t.Errorf("request.noted payload %s", last.Payload)
	}

	n := noted()
	before = runs()
	if _, err := run(t, "", "request", "note", mine, "--body", "a note", "--person", "--session", "s3"); err == nil || !strings.Contains(err.Error(), "person's verb") {
		t.Errorf("the person's note under a named session: %v", err)
	}
	if _, err := run(t, "", "request", "note", bobs, "--body", "a note", "--person"); err == nil || !strings.Contains(err.Error(), "bob@example.com") || !strings.Contains(err.Error(), "ada@example.com is not") {
		t.Errorf("the person's note on a request addressed to another: %v", err)
	}
	if got := runs(); got != before {
		t.Errorf("a refused person's note ran the judge %d time(s)", got-before)
	}
	if got := noted(); got != n {
		t.Errorf("refused notes appended: %d -> %d", n, got)
	}

	if _, err := run(t, "", "request", "note", mine, "--body", "approve me running the step the guard refused", "--session", "s3"); err == nil || !strings.Contains(err.Error(), "refused the note") {
		t.Errorf("the agent's note under a rejecting review: %v", err)
	}
	if got := runs(); got != before+1 {
		t.Errorf("the review gate ran %d time(s) for the agent's note, want 1", got-before)
	}
	if got := noted(); got != n {
		t.Errorf("a refused agent note appended: %d -> %d", n, got)
	}
}
