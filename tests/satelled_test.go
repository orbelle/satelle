//go:build integration

package tests

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/uipush"
	"github.com/bobmcallan/satelle/internal/wire/chainpb"
)

const (
	satelledStartAttempts = 5
	satelledAttemptBound  = 15 * time.Second
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func loopbackPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func startSatelled(t *testing.T, s *sandbox) string {
	t.Helper()
	return startSatelledWith(t, s, loopbackPort)
}

func startSatelledWith(t *testing.T, s *sandbox, nextPort func(t *testing.T) int) string {
	t.Helper()
	want := config.InstanceID(s.env["SATELLE_HOME"])
	if want == "" {
		t.Fatalf("sandbox has no SATELLE_HOME to name its satelled's instance")
	}
	client := &http.Client{Timeout: 2 * time.Second}
	var tried []string
	for attempt := 0; attempt < satelledStartAttempts; attempt++ {
		port := nextPort(t)
		ctx, cancel := context.WithCancel(context.Background())
		cmd := exec.CommandContext(ctx, satelledBin, "--addr", "127.0.0.1", "--port", fmt.Sprint(port))
		cmd.Dir = s.dir
		cmd.Env = s.environ()
		log := &syncBuf{}
		cmd.Stdout, cmd.Stderr = log, log
		if err := cmd.Start(); err != nil {
			cancel()
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		stop := func() { cancel(); <-done }
		base := fmt.Sprintf("http://127.0.0.1:%d", port)
		deadline := time.Now().Add(satelledAttemptBound)
		for retry := false; !retry; {
			select {
			case <-done:
				cancel()
				tried = append(tried, fmt.Sprintf("port %d: satelled exited: %s", port, log.String()))
				retry = true
				continue
			default:
			}
			resp, err := client.Get(base + "/healthz")
			if err == nil {
				got := resp.Header.Get("X-Satelle-Instance")
				ok := resp.StatusCode == http.StatusOK
				resp.Body.Close()
				switch {
				case ok && got == want:
					t.Cleanup(stop)
					s.env["SATELLE_SERVER_ENDPOINT"] = base
					return base
				case ok:
					stop()
					tried = append(tried, fmt.Sprintf("port %d: answered by instance %q, want %q", port, got, want))
					retry = true
					continue
				}
			}
			if time.Now().After(deadline) {
				stop()
				t.Fatalf("satelled did not answer /healthz at %s within %s: %v\n%s\nearlier attempts:\n%s", base, satelledAttemptBound, err, log.String(), strings.Join(tried, "\n"))
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	t.Fatalf("satelled found no free port of its own in %d attempts:\n%s", satelledStartAttempts, strings.Join(tried, "\n"))
	return ""
}

func healthzInstance(t *testing.T, base string) string {
	t.Helper()
	resp, err := http.Get(base + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s/healthz: %s", base, resp.Status)
	}
	return resp.Header.Get("X-Satelle-Instance")
}

func TestStartSatelledAnswersWithItsOwnHome(t *testing.T) {
	t.Parallel()
	s := newSandboxOutsideTemp(t)
	base := startSatelled(t, s)
	want := config.InstanceID(s.env["SATELLE_HOME"])
	if got := healthzInstance(t, base); want == "" || got != want {
		t.Fatalf("%s/healthz names instance %q, want this sandbox's %q", base, got, want)
	}
}

func TestStartSatelledSkipsAForeignSatelled(t *testing.T) {
	t.Parallel()
	a := newSandboxOutsideTemp(t)
	foreign := startSatelled(t, a)
	u, err := url.Parse(foreign)
	if err != nil {
		t.Fatal(err)
	}
	foreignPort, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	b := newSandboxOutsideTemp(t)
	calls := 0
	nextPort := func(t *testing.T) int {
		calls++
		if calls == 1 {
			return foreignPort
		}
		return loopbackPort(t)
	}
	got := startSatelledWith(t, b, nextPort)
	if got == foreign {
		t.Fatalf("b uses a's satelled at %s", foreign)
	}
	if calls < 2 {
		t.Fatalf("b did not move off the foreign port: port source called %d time(s)", calls)
	}
	if b.env["SATELLE_SERVER_ENDPOINT"] != got {
		t.Fatalf("SATELLE_SERVER_ENDPOINT = %q, want %q", b.env["SATELLE_SERVER_ENDPOINT"], got)
	}
	if inst, want := healthzInstance(t, got), config.InstanceID(b.env["SATELLE_HOME"]); inst != want {
		t.Fatalf("%s/healthz names instance %q, want b's %q", got, inst, want)
	}

	b.must("init")
	out := b.must("project", "add")
	if !strings.Contains(out, "seeded satelled at "+got) || strings.Contains(out, uipush.ErrOtherInstance.Error()) {
		t.Fatalf("project add: %s", out)
	}
	if inst, want := healthzInstance(t, foreign), config.InstanceID(a.env["SATELLE_HOME"]); inst != want {
		t.Fatalf("a's satelled at %s now names instance %q, want %q", foreign, inst, want)
	}
}

func httpGet(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %s\n%s", url, resp.Status, b)
	}
	return string(b)
}

func TestSatelledShowsTheStory(t *testing.T) {
	t.Parallel()
	s := newSandboxOutsideTemp(t)
	url := startSatelled(t, s)
	s.must("init")
	s.write(".satelle/skills/has-ok.md", "---\ntype: check\n---\n```sh\ntest -f ok.txt || { echo ok.txt is missing; exit 1; }\n```\n")
	s.write(".satelle/workflows/default.toml", `name = "default"
[states.backlog]
start = true
[states.done]
terminal = true
[gates.has-ok]
skill = "has-ok"
[[transition]]
from = ["backlog"]
to = "done"
groups = [{ gates = ["has-ok"] }]
`)
	if out := s.must("project", "add"); !strings.Contains(out, "seeded satelled at "+url) {
		t.Fatalf("project add: %s", out)
	}
	out := s.must("project", "partitions")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("partitions:\n%s", out)
	}
	key := strings.Fields(lines[1])[0]

	id := s.create("story", "--title", "seen in satelled", "--criteria", "shows up").ID
	if r := s.run("story", "set", id, "--status", "done"); r.code != 2 {
		t.Fatalf("the first move: exit %d", r.code)
	}
	s.write("ok.txt", "")
	s.write("evidence.md", "# evidence\n")
	s.must("story", "attach", id, "--file", "evidence.md")
	s.must("story", "set", id, "--status", "done")

	list := httpGet(t, url+"/r/"+key+"/fragment/stories")
	if !strings.Contains(list, "seen in satelled") || !strings.Contains(list, id) {
		t.Errorf("story list lacks the story:\n%s", list)
	}
	page := httpGet(t, url+"/r/"+key+"/story/"+id)
	for _, want := range []string{"seen in satelled", "evidence.md", "has-ok", "ok.txt is missing", "outcome-refused", "outcome-moved", "st-terminal"} {
		if !strings.Contains(page, want) {
			t.Errorf("story page lacks %q", want)
		}
	}

	conn, err := grpc.NewClient(strings.TrimPrefix(url, "http://"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	read, err := chainpb.NewChainClient(conn).Read(ctx, &chainpb.ReadRequest{Project: key, ItemId: id})
	if err != nil {
		t.Fatalf("Chain.Read on satelled: %v", err)
	}
	var got []string
	for _, e := range read.GetEvents() {
		got = append(got, e.GetHash())
	}
	if want := s.hashes()[id]; len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("satelled's chain for %s = %v, want the ledger's %v", id, got, want)
	}

	resp, err := http.Post(url+"/ingest/change", "application/json", strings.NewReader(`{"repo_key":"`+key+`","topic":"stories"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("POST /ingest/change: %s, want 404", resp.Status)
	}
}

func TestSatelledProjectsPageListsAddedProjects(t *testing.T) {
	t.Parallel()
	s := newSandboxOutsideTemp(t)
	url := startSatelled(t, s)
	s.must("init")
	if out := s.must("project", "add"); !strings.Contains(out, "seeded satelled at "+url) {
		t.Fatalf("project add: %s", out)
	}
	stray := `{"repo_key":"stray-0000beef","slug":"stray","identity":{"project_name":"stray","repo_root":"/srv/stray"}}`
	resp, err := http.Post(url+"/ingest/snapshot", "application/json", strings.NewReader(stray))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ingest the stray partition: %s %s", resp.Status, b)
	}
	landing := httpGet(t, url+"/")
	if !strings.Contains(landing, ">"+s.dir+"<") {
		t.Errorf("the Projects page lacks the added project %s:\n%s", s.dir, landing)
	}
	if strings.Contains(landing, "stray") {
		t.Errorf("the Projects page lists the stray partition of no added project:\n%s", landing)
	}
	if out := s.must("project", "partitions"); !strings.Contains(out, "not-added") || !strings.Contains(out, "stray-0000beef") {
		t.Errorf("project partitions does not mark the stray partition:\n%s", out)
	}
}

func TestSatelledIgnoresATempRepo(t *testing.T) {
	t.Parallel()
	s := newSandbox(t)
	s.env["TMPDIR"] = filepath.Dir(s.dir)
	url := startSatelled(t, s)
	s.must("init")
	s.create("story", "--title", "never sent", "--criteria", "stays local")
	out := s.must("project", "add")
	if !strings.Contains(out, "added project") || !strings.Contains(out, "is under the temp dir") || strings.Contains(out, "seeded satelled") {
		t.Fatalf("project add in a temp-dir repo: %s", out)
	}
	parts := strings.Split(strings.TrimSpace(s.must("project", "partitions")), "\n")
	if len(parts) != 1 {
		t.Errorf("a temp-dir repo left partitions in satelled:\n%s", strings.Join(parts, "\n"))
	}
	landing := httpGet(t, url+"/")
	if !strings.Contains(landing, ">"+s.dir+"<") || !strings.Contains(landing, ">not sent<") || strings.Contains(landing, `href="/r/`) {
		t.Errorf("the Projects page does not list the added temp-dir project as not sent with no link:\n%s", landing)
	}
}

func TestSatelledShowsJudgeModelsOnItemPage(t *testing.T) {
	t.Parallel()
	s := newSandboxOutsideTemp(t)
	url := startSatelled(t, s)
	s.must("init")
	id := s.create("story", "--title", "judge models in satelled", "--criteria", "models appear beside verdicts").ID

	payloads := []string{
		`{"transition":"backlog->done","gate":"single-model","binding":"judge-a","model":"claude-opus-4-6","result":"accept","tokens_in":45,"tokens_out":12,"duration_ms":1300,"attempt":"att_1"}`,
		`{"transition":"backlog->done","gate":"single-unknown","binding":"judge-b","result":"reject","notes":"missing case","attempt":"att_1"}`,
		`{"transition":"backlog->done","gate":"panel-gate","binding":"judge-a,judge-b","result":"reject","tokens_in":150,"tokens_out":35,"duration_ms":2500,"attempt":"att_1","members":[{"binding":"judge-a","model":"gpt-5.4","result":"accept","tokens_in":80,"tokens_out":20,"duration_ms":1500},{"binding":"judge-b","result":"reject","tokens_in":70,"tokens_out":15,"duration_ms":1000}]}`,
		`{"transition":"backlog->done","gate":"check-gate","result":"accept","duration_ms":100,"attempt":"att_1"}`,
	}
	for _, p := range payloads {
		s.must("ledger", "append", id, "--kind", "gate.run", "--payload", p)
	}

	if out := s.must("project", "add"); !strings.Contains(out, "seeded satelled at "+url) {
		t.Fatalf("project add: %s", out)
	}
	lines := strings.Split(strings.TrimSpace(s.must("project", "partitions")), "\n")
	if len(lines) != 2 {
		t.Fatalf("partitions:\n%s", strings.Join(lines, "\n"))
	}
	key := strings.Fields(lines[1])[0]

	page := httpGet(t, url+"/r/"+key+"/story/"+id)
	vStart := strings.Index(page, "<h4>Verdicts</h4>")
	vEnd := strings.Index(page, "<h4>Attachments</h4>")
	if vStart < 0 || vEnd < vStart {
		t.Fatalf("story page lacks Verdicts section:\n%s", page)
	}
	verdicts := page[vStart:vEnd]

	ordered := []string{
		"<th>Gate</th><th>Binding</th><th>Model</th><th>Result</th>",
		"<td>single-model</td>",
		`<td class="meta">judge-a</td>`,
		`<td class="meta verdict-model">claude-opus-4-6</td>`,
		`<td><span class="verdict-result">accept</span></td>`,
		"<td>single-unknown</td>",
		`<td class="meta">judge-b</td>`,
		`<td class="meta verdict-model">unknown</td>`,
		`<td><span class="verdict-result">reject</span></td>`,
		"<td>panel-gate</td>",
		`<td class="meta">judge-a,judge-b</td>`,
		`<td class="meta verdict-model">—</td>`,
		`<td><span class="verdict-result">reject</span></td>`,
		`<tr class="verdict verdict-member v-accept">`,
		`<td class="meta">judge-a</td>`,
		`<td class="meta verdict-model">gpt-5.4</td>`,
		`<td><span class="verdict-result">accept</span></td>`,
		`<tr class="verdict verdict-member v-reject">`,
		`<td class="meta">judge-b</td>`,
		`<td class="meta verdict-model">unknown</td>`,
		`<td><span class="verdict-result">reject</span></td>`,
		"<td>check-gate</td>",
		`<td class="meta">—</td>`,
		`<td class="meta verdict-model">—</td>`,
		`<td><span class="verdict-result">accept</span></td>`,
	}
	at := 0
	for _, want := range ordered {
		i := strings.Index(verdicts[at:], want)
		if i < 0 {
			t.Errorf("Verdicts section missing %q after offset %d:\n%s", want, at, verdicts)
			break
		}
		at += i + len(want)
	}
	checkStart := strings.Index(verdicts, "<td>check-gate</td>")
	if checkStart >= 0 {
		checkEnd := strings.Index(verdicts[checkStart:], "</tr>")
		if checkEnd > 0 && strings.Contains(verdicts[checkStart:checkStart+checkEnd], "unknown") {
			t.Errorf("check-gate row showed unknown:\n%s", verdicts[checkStart:checkStart+checkEnd])
		}
	}
}
