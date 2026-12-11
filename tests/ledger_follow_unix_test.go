//go:build integration && unix

package tests

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/syncstate"
	"github.com/bobmcallan/satelle/internal/uipush"
	"github.com/bobmcallan/satelle/internal/wire/chainpb"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
	"golang.org/x/net/http2/hpack"
)

const (
	followStepTarget = 5 * time.Second
	followStepBound  = 30 * time.Second
)

type followLoc struct {
	s   *sandbox
	ui  string
	key string
}

func newFollowLoc(t *testing.T, bind func(s *sandbox)) *followLoc {
	t.Helper()
	s := newSandboxOutsideTemp(t)
	s.env["SATELLE_TOKEN"] = devToken
	ui := startSatelled(t, s)
	s.must("init")
	bind(s)
	s.must("project", "add")
	lines := strings.Split(strings.TrimSpace(s.must("project", "partitions")), "\n")
	if len(lines) != 2 {
		t.Fatalf("partitions:\n%s", strings.Join(lines, "\n"))
	}
	return &followLoc{s: s, ui: ui, key: strings.Fields(lines[1])[0]}
}

func (l *followLoc) stories(t *testing.T) string {
	t.Helper()
	resp, err := http.Get(l.ui + "/r/" + l.key + "/fragment/stories")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func (l *followLoc) story(id string) (item.Item, bool) {
	r := l.s.run("story", "get", id, "--json")
	if r.code != 0 {
		return item.Item{}, false
	}
	var it item.Item
	if json.Unmarshal([]byte(r.out), &it) != nil {
		return item.Item{}, false
	}
	return it, true
}

func (l *followLoc) describe(id string) string {
	it, ok := l.story(id)
	got := fmt.Sprintf("story %s get: not found", id)
	if ok {
		got = fmt.Sprintf("story %s get: title %q status %q", id, it.Title, it.Status)
	}
	resp, err := http.Get(l.ui + "/r/" + l.key + "/fragment/stories")
	if err != nil {
		return fmt.Sprintf("%s; satelled fragment: %v", got, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	frag := string(b)
	return fmt.Sprintf("%s; satelled fragment holds %s: %v, title %q: %v", got, id, strings.Contains(frag, id), it.Title, strings.Contains(frag, it.Title))
}

func (l *followLoc) shows(t *testing.T, id, title, status string) bool {
	t.Helper()
	it, ok := l.story(id)
	if !ok || it.Title != title || (status != "" && it.Status != status) {
		return false
	}
	frag := l.stories(t)
	if !strings.Contains(frag, id) || !strings.Contains(frag, title) {
		return false
	}
	return status == "" || strings.Contains(frag, `data-status="`+status+`"`)
}

type followProc struct {
	cmd  *exec.Cmd
	out  *syncBuf
	done chan struct{}
}

func startFollow(t *testing.T, l *followLoc) *followProc {
	t.Helper()
	p := launchFollow(t, l)
	p.await(t, "subscribed to", followStepBound)
	return p
}

func launchFollow(t *testing.T, l *followLoc) *followProc {
	t.Helper()
	cmd := exec.Command(satelleBin, "ledger", "follow")
	cmd.Dir = l.s.dir
	cmd.Env = l.s.environ()
	p := &followProc{cmd: cmd, out: &syncBuf{}, done: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = p.out, p.out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait(); close(p.done) }()
	t.Cleanup(func() {
		p.kill()
		t.Logf("follow on %s:\n%s", l.s.dir, p.out.String())
	})
	return p
}

func (p *followProc) kill() {
	_ = p.cmd.Process.Kill()
	<-p.done
}

func (p *followProc) signal(t *testing.T, sig syscall.Signal) {
	t.Helper()
	if err := syscall.Kill(p.cmd.Process.Pid, sig); err != nil {
		t.Fatalf("signal %v to follow: %v", sig, err)
	}
}

func (p *followProc) hold(t *testing.T) {
	t.Helper()
	p.signal(t, syscall.SIGSTOP)
	t.Cleanup(func() { _ = syscall.Kill(p.cmd.Process.Pid, syscall.SIGCONT) })
}

func (p *followProc) release(t *testing.T) {
	t.Helper()
	p.signal(t, syscall.SIGCONT)
}

func (p *followProc) quiet(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(followStepBound)
	last := p.out.String()
	for {
		time.Sleep(time.Second)
		now := p.out.String()
		if now == last {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("follow did not go quiet within %s:\n%s", followStepBound, now)
		}
		last = now
	}
}

func (p *followProc) await(t *testing.T, line string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !strings.Contains(p.out.String(), line) {
		if time.Now().After(deadline) {
			t.Fatalf("follow did not print %q within %s:\n%s", line, within, p.out.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func awaitStep(what string, since time.Time, target, bound time.Duration, ok func() bool, state func() string) (time.Duration, string, error) {
	for !ok() {
		if elapsed := time.Since(since); elapsed > bound {
			s := "(no state)"
			if state != nil {
				s = state()
			}
			return elapsed, "", fmt.Errorf("%s: not seen within %s; B shows: %s", what, bound, s)
		}
		time.Sleep(100 * time.Millisecond)
	}
	elapsed := time.Since(since)
	if elapsed > target {
		return elapsed, fmt.Sprintf("%s: seen after %s, slower than the %s target", what, elapsed.Round(time.Millisecond), target), nil
	}
	return elapsed, "", nil
}

func within(t *testing.T, what string, ok func() bool, state func() string) {
	t.Helper()
	elapsed, warn, err := awaitStep(what, time.Now(), followStepTarget, followStepBound, ok, state)
	switch {
	case err != nil:
		t.Fatalf("%v", err)
	case warn != "":
		t.Logf("warning: %s", warn)
	default:
		t.Logf("%s: seen after %s", what, elapsed.Round(time.Millisecond))
	}
}

func storeHolds(srv *fakeserver.Server, id string) func() string {
	return func() string { return fmt.Sprintf("store holds %d event(s) of %s", len(srv.Events("shared", id)), id) }
}

func followPair(t *testing.T, srv *fakeserver.Server, bServer string) (a, b *followLoc) {
	t.Helper()
	a = newFollowLoc(t, func(s *sandbox) { s.must("project", "create", "shared", "--bind", "--server", srv.URL) })
	b = newFollowLoc(t, func(s *sandbox) { s.must("project", "bind", "shared", "--server", bServer) })
	return a, b
}

func TestFollowCarriesCreateUpdateMoveWithinFiveSeconds(t *testing.T) {
	t.Parallel()
	srv := fakeserver.Start(t, devToken)
	a, b := followPair(t, srv, srv.URL)
	startFollow(t, a)
	startFollow(t, b)

	id := a.s.create("story", "--title", "made on a", "--criteria", "travels").ID
	onB := func() string { return b.describe(id) }
	within(t, "create on B", func() bool { return b.shows(t, id, "made on a", "") }, onB)
	a.s.must("story", "set", id, "--title", "renamed on a")
	within(t, "update on B", func() bool { return b.shows(t, id, "renamed on a", "") }, onB)
	a.s.must("story", "set", id, "--status", "done")
	within(t, "move on B", func() bool { return b.shows(t, id, "renamed on a", "done") }, onB)
}

func heldPair(t *testing.T) (b *followLoc, id string, since time.Time, fb *followProc) {
	t.Helper()
	srv := fakeserver.Start(t, devToken)
	a, b := followPair(t, srv, srv.URL)
	startFollow(t, a)
	fb = startFollow(t, b)

	id = a.s.create("story", "--title", "made on a", "--criteria", "travels").ID
	within(t, "create on B", func() bool { return b.shows(t, id, "made on a", "") }, func() string { return b.describe(id) })
	fb.quiet(t)
	fb.hold(t)

	n0 := len(srv.Events("shared", id))
	a.s.must("story", "set", id, "--title", "renamed on a")
	since = time.Now()
	within(t, "A pushes the update of "+id, func() bool { return len(srv.Events("shared", id)) > n0 }, storeHolds(srv, id))
	return b, id, since, fb
}

func TestFollowStepSlowerThanTargetPassesAndWarns(t *testing.T) {
	t.Parallel()
	b, id, since, fb := heldPair(t)

	time.Sleep(time.Until(since.Add(followStepTarget + 2*time.Second)))
	if b.shows(t, id, "renamed on a", "") {
		t.Fatalf("B shows the update of %s while its follow is held", id)
	}
	fb.release(t)

	elapsed, warn, err := awaitStep("update on B", since, followStepTarget, followStepBound,
		func() bool { return b.shows(t, id, "renamed on a", "") }, func() string { return b.describe(id) })
	if err != nil {
		t.Fatalf("the step failed after its follow was let go: %v", err)
	}
	if elapsed <= followStepTarget {
		t.Fatalf("the step took %s, not slower than the %s target the hold forced", elapsed, followStepTarget)
	}
	for _, want := range []string{"update on B", "slower than the 5s target"} {
		if !strings.Contains(warn, want) {
			t.Fatalf("the warning %q lacks %q", warn, want)
		}
	}
	t.Logf("warning: %s", warn)
}

func TestFollowStepFailsNamingTheMissingUpdate(t *testing.T) {
	t.Parallel()
	b, id, since, _ := heldPair(t)

	const bound = 3 * time.Second
	elapsed, _, err := awaitStep("update on B", since, followStepTarget, bound,
		func() bool { return b.shows(t, id, "renamed on a", "") }, func() string { return b.describe(id) })
	if err == nil {
		t.Fatalf("the step passed though B's follow never delivered the update of %s", id)
	}
	for _, want := range []string{"update on B", "not seen within 3s", id, "made on a"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the failure %q lacks %q", err.Error(), want)
		}
	}
	if elapsed < bound {
		t.Errorf("the step failed after %s, before its %s bound", elapsed, bound)
	}
	t.Logf("failure: %v", err)
}

type cutProxy struct {
	t        *testing.T
	addr     string
	target   string
	mu       sync.Mutex
	ln       net.Listener
	conns    map[net.Conn]bool
	holdPath string
	held     chan struct{}
	heldAt   time.Time
	release  chan struct{}
	once     sync.Once
}

func newCutProxy(t *testing.T, target string) *cutProxy {
	t.Helper()
	p := &cutProxy{t: t, target: target, conns: map[net.Conn]bool{}, held: make(chan struct{}), release: make(chan struct{})}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p.addr = ln.Addr().String()
	p.serve(ln)
	t.Cleanup(func() {
		p.ReleaseCalls()
		p.Cut()
	})
	return p
}

func (p *cutProxy) HoldCalls(path string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.holdPath = path
}

func (p *cutProxy) Held() <-chan struct{} { return p.held }

func (p *cutProxy) HeldAt() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.heldAt
}

func (p *cutProxy) ReleaseCalls() { p.once.Do(func() { close(p.release) }) }

func (p *cutProxy) holdCall() {
	p.mu.Lock()
	if p.heldAt.IsZero() {
		p.heldAt = time.Now()
		close(p.held)
	}
	p.mu.Unlock()
	<-p.release
}

func (p *cutProxy) copyHolding(up io.Writer, c io.Reader, path string) error {
	r := bufio.NewReader(c)
	preface := make([]byte, 24)
	if _, err := io.ReadFull(r, preface); err != nil {
		return err
	}
	if _, err := up.Write(preface); err != nil {
		return err
	}
	dec := hpack.NewDecoder(4096, nil)
	var block, pending []byte
	for {
		head := make([]byte, 9)
		if _, err := io.ReadFull(r, head); err != nil {
			return err
		}
		payload := make([]byte, int(head[0])<<16|int(head[1])<<8|int(head[2]))
		if _, err := io.ReadFull(r, payload); err != nil {
			return err
		}
		typ, flags := head[3], head[4]
		if typ != 0x1 && typ != 0x9 {
			if _, err := up.Write(append(head, payload...)); err != nil {
				return err
			}
			continue
		}
		frag := payload
		if typ == 0x1 {
			if flags&0x8 != 0 {
				if len(frag) == 0 || int(frag[0]) >= len(frag) {
					return fmt.Errorf("bad padded HEADERS frame")
				}
				frag = frag[1 : len(frag)-int(frag[0])]
			}
			if flags&0x20 != 0 {
				if len(frag) < 5 {
					return fmt.Errorf("bad HEADERS frame priority")
				}
				frag = frag[5:]
			}
			block = block[:0]
		}
		block = append(block, frag...)
		pending = append(append(pending, head...), payload...)
		if flags&0x4 == 0 {
			continue
		}
		fields, err := dec.DecodeFull(block)
		if err != nil {
			return err
		}
		for _, f := range fields {
			if f.Name == ":path" && f.Value == path {
				p.holdCall()
			}
		}
		if _, err := up.Write(pending); err != nil {
			return err
		}
		pending = pending[:0]
	}
}

func (p *cutProxy) URL() string { return "http://" + p.addr }

func (p *cutProxy) serve(ln net.Listener) {
	p.mu.Lock()
	p.ln = ln
	p.mu.Unlock()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.pipe(c)
		}
	}()
}

func (p *cutProxy) pipe(c net.Conn) {
	up, err := net.Dial("tcp", p.target)
	if err != nil {
		c.Close()
		return
	}
	p.mu.Lock()
	if p.ln == nil {
		p.mu.Unlock()
		c.Close()
		up.Close()
		return
	}
	p.conns[c], p.conns[up] = true, true
	hold := p.holdPath
	p.mu.Unlock()
	go func() {
		if hold != "" {
			_ = p.copyHolding(up, c, hold)
		} else {
			_, _ = io.Copy(up, c)
		}
		up.Close()
		c.Close()
	}()
	_, _ = io.Copy(c, up)
	c.Close()
	up.Close()
}

func (p *cutProxy) Cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln != nil {
		p.ln.Close()
		p.ln = nil
	}
	for c := range p.conns {
		c.Close()
		delete(p.conns, c)
	}
}

func (p *cutProxy) Restore() {
	p.t.Helper()
	var ln net.Listener
	var err error
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		ln, err = net.Listen("tcp", p.addr)
		if err == nil || ctx.Err() != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		p.t.Fatalf("proxy cannot listen again on %s: %v", p.addr, err)
	}
	p.serve(ln)
}

type holdProxy struct {
	srv       *httptest.Server
	target    string
	held      chan struct{}
	release   chan struct{}
	forwarded chan struct{}
	once      sync.Once
	mu        sync.Mutex
	first     bool
	at        time.Time
	status    int
	err       error
}

func newHoldProxy(t *testing.T, target string) *holdProxy {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	p := &holdProxy{
		target:    strings.TrimRight(target, "/"),
		held:      make(chan struct{}, 1),
		release:   make(chan struct{}),
		forwarded: make(chan struct{}),
	}
	rp := httputil.NewSingleHostReverseProxy(u)
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/ingest/snapshot" {
			rp.ServeHTTP(w, r)
			return
		}
		p.hold(w, r)
	}))
	t.Cleanup(func() {
		p.Release()
		p.srv.Close()
	})
	return p
}

func (p *holdProxy) hold(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	p.mu.Lock()
	first := !p.first
	if first {
		p.first, p.at = true, time.Now()
	}
	p.mu.Unlock()
	if first {
		select {
		case p.held <- struct{}{}:
		default:
		}
	}
	<-p.release
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, p.target+"/ingest/snapshot", bytes.NewReader(body))
	status := 0
	if err == nil {
		req.Header.Set("Content-Type", r.Header.Get("Content-Type"))
		var resp *http.Response
		if resp, err = http.DefaultClient.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			status = resp.StatusCode
		}
	}
	if first {
		p.mu.Lock()
		p.status, p.err = status, err
		p.mu.Unlock()
		close(p.forwarded)
	}
	if status != 0 {
		w.WriteHeader(status)
	} else {
		w.WriteHeader(http.StatusBadGateway)
	}
}

func (p *holdProxy) URL() string { return p.srv.URL }

func (p *holdProxy) Release() { p.once.Do(func() { close(p.release) }) }

func (p *holdProxy) heldAt() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.at
}

func (p *holdProxy) forwardResult() (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status, p.err
}

func outageHeld(t *testing.T) (b *followLoc, id string, proxy *cutProxy) {
	t.Helper()
	srv := fakeserver.Start(t, devToken)
	proxy = newCutProxy(t, strings.TrimPrefix(srv.URL, "http://"))
	a, b := followPair(t, srv, proxy.URL())
	startFollow(t, a)
	fb := startFollow(t, b)

	proxy.Cut()
	fb.await(t, followBackingOff, 10*time.Second)

	id = a.s.create("story", "--title", "made while b was off", "--criteria", "catches up").ID
	a.s.must("story", "set", id, "--title", "renamed while b was off")
	a.s.must("story", "set", id, "--status", "done")
	localEvents := 0
	var evs []struct {
		Item string `json:"item"`
	}
	a.s.mustJSON(&evs, "ledger", "list")
	for _, e := range evs {
		if e.Item == id {
			localEvents++
		}
	}
	within(t, "A's follower pushes every event of "+id, func() bool { return len(srv.Events("shared", id)) == localEvents }, storeHolds(srv, id))

	time.Sleep(time.Second)
	if _, ok := b.story(id); ok {
		t.Fatalf("B holds %s while its link to the store is cut", id)
	}
	if strings.Contains(b.stories(t), id) {
		t.Fatalf("B's satelled shows %s while its link to the store is cut", id)
	}

	proxy.HoldCalls(chainpb.Chain_Read_FullMethodName)
	proxy.Restore()
	select {
	case <-proxy.Held():
	case <-time.After(2 * followStepBound):
		t.Fatalf("B's reconnect pull did not reach the proxy within %s:\n%s", 2*followStepBound, fb.out.String())
	}
	return b, id, proxy
}

func caughtUp(t *testing.T, b *followLoc, id string) (func() bool, func() string) {
	return func() bool { return b.shows(t, id, "renamed while b was off", "done") }, func() string { return b.describe(id) }
}

func TestFollowCatchesUpAfterOutage(t *testing.T) {
	t.Parallel()
	b, id, proxy := outageHeld(t)
	since := proxy.HeldAt()

	time.Sleep(time.Until(since.Add(followStepTarget + 2*time.Second)))
	ok, state := caughtUp(t, b, id)
	if ok() {
		t.Fatalf("B shows %s while its reconnect pull is held at the proxy", id)
	}
	proxy.ReleaseCalls()

	elapsed, warn, err := awaitStep("B catches up after the outage", since, followStepTarget, followStepBound, ok, state)
	if err != nil {
		t.Fatalf("the step failed after B's reconnect pull was released: %v", err)
	}
	if elapsed <= followStepTarget {
		t.Fatalf("the step took %s, not slower than the %s target the hold forced", elapsed, followStepTarget)
	}
	for _, want := range []string{"B catches up after the outage", "slower than the 5s target"} {
		if !strings.Contains(warn, want) {
			t.Fatalf("the warning %q lacks %q", warn, want)
		}
	}
	t.Logf("warning: %s", warn)
}

func TestFollowCatchUpFailsWhileThePullIsHeld(t *testing.T) {
	t.Parallel()
	b, id, proxy := outageHeld(t)

	ok, state := caughtUp(t, b, id)
	elapsed, _, err := awaitStep("B catches up after the outage", proxy.HeldAt(), followStepTarget, followStepBound, ok, state)
	if err == nil {
		t.Fatalf("the step passed though B's reconnect pull was never released")
	}
	for _, want := range []string{"B catches up after the outage", "not seen within 30s", id, "not found"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the failure %q lacks %q", err.Error(), want)
		}
	}
	if elapsed < followStepBound {
		t.Errorf("the step failed after %s, before its %s bound", elapsed, followStepBound)
	}
	t.Logf("failure: %v", err)
}

func TestTimerPassRecoversWhenFollowIsDown(t *testing.T) {
	t.Parallel()
	srv := fakeserver.Start(t, devToken)
	a, b := followPair(t, srv, srv.URL)
	startFollow(t, a)
	fb := startFollow(t, b)

	fb.kill()

	y := a.s.create("story", "--title", "made on a while b's follow is down", "--criteria", "pulled by the timer").ID
	within(t, "A's follower pushes "+y, func() bool { return len(srv.Events("shared", y)) > 0 }, storeHolds(srv, y))
	z := b.s.create("story", "--title", "made on b while its follow is down", "--criteria", "pushed by the timer").ID
	time.Sleep(time.Second)
	if n := len(srv.Events("shared", z)); n != 0 {
		t.Fatalf("satelle.dev holds %d event(s) of %s though nothing ran on B", n, z)
	}
	if _, ok := b.story(y); ok {
		t.Fatalf("B holds %s though its follow is down", y)
	}

	hp := newHoldProxy(t, b.ui)
	b.s.env["SATELLE_SERVER_ENDPOINT"] = hp.URL()
	r := b.s.run("ledger", "autosync", "--no-offset")
	b.s.env["SATELLE_SERVER_ENDPOINT"] = b.ui
	if r.code != 0 {
		t.Fatalf("ledger autosync on B: exit %d\n%s%s", r.code, r.out, r.err)
	}
	select {
	case <-hp.held:
	default:
		t.Fatalf("the timer pass sent no snapshot to B's satelled")
	}
	if d := uipush.Timeout - time.Since(hp.heldAt()); d > 0 {
		time.Sleep(d)
	}
	t.Logf("the timer pass returned; its snapshot to B's satelled was held %s (uipush.Timeout %s)", time.Since(hp.heldAt()).Round(time.Millisecond), uipush.Timeout)
	hp.Release()
	select {
	case <-hp.forwarded:
	case <-time.After(time.Minute):
		t.Fatalf("the held snapshot was not forwarded to B's satelled within %s", time.Minute)
	}
	if status, err := hp.forwardResult(); err != nil || status != http.StatusOK {
		t.Fatalf("the held snapshot to B's satelled: status %d, err %v", status, err)
	}
	var list []item.Item
	b.s.mustJSON(&list, "story", "list")
	found := false
	for _, it := range list {
		found = found || it.ID == y
	}
	if !found {
		t.Errorf("B's story list lacks %s after the timer pass", y)
	}
	if len(srv.Events("shared", z)) == 0 {
		t.Errorf("satelle.dev lacks %s after the timer pass", z)
	}
	var last string
	within(t, "B's satelled shows "+y+" after the timer pass", func() bool {
		last = b.stories(t)
		return strings.Contains(last, y)
	}, func() string { return "stories fragment:\n" + last })
}

const followConnected = "connected: satelle.dev answered"

const followTickRounds = 4

func followRecord(t *testing.T, l *followLoc) (home, root string) {
	t.Helper()
	home = l.s.env["SATELLE_HOME"]
	root = config.CanonicalRepoRootEnv(l.s.dir, l.s.environ())
	if key := config.RepoKey(root); key != l.key {
		t.Fatalf("the follow record of %s is keyed %s, but satelle project partitions names %s", root, key, l.key)
	}
	return home, root
}

func followState(t *testing.T, l *followLoc) syncstate.State {
	t.Helper()
	home, root := followRecord(t, l)
	st, _, err := syncstate.Load(home, root)
	if err != nil {
		t.Fatalf("read the follow record of %s: %v", root, err)
	}
	return st
}

func followBackoff(t *testing.T, l *followLoc, server string) (syncstate.ServerBackoff, bool) {
	t.Helper()
	home, _ := followRecord(t, l)
	rec, found, err := syncstate.LoadServerBackoff(home, server)
	if err != nil {
		t.Fatalf("read the follow backoff record of %s: %v", server, err)
	}
	return rec, found
}

func followStateNote(t *testing.T, l *followLoc, fp *followProc) func() string {
	return func() string {
		st := followState(t, l)
		home, _ := followRecord(t, l)
		backoffs, _ := os.ReadFile(filepath.Join(home, "follow-backoff.json"))
		return fmt.Sprintf("follow record: connected %v, beat %s, proven %s; backoff records: %s; follow output:\n%s",
			st.FollowConnected, st.FollowBeat.Format(time.RFC3339Nano), st.FollowProvenAt.Format(time.RFC3339Nano), strings.TrimSpace(string(backoffs)), fp.out.String())
	}
}

func awaitReport(what string, bound time.Duration, ok func() bool, state func() string) error {
	_, _, err := awaitStep(what, time.Now(), followStepTarget, bound, ok, state)
	return err
}

func awaitConnectedReport(t *testing.T, l *followLoc, fp *followProc, after time.Time, bound time.Duration) (syncstate.State, error) {
	t.Helper()
	var st syncstate.State
	err := awaitReport("follow reports connected", bound, func() bool {
		st = followState(t, l)
		return st.FollowConnected && st.FollowBeat.After(after)
	}, followStateNote(t, l, fp))
	return st, err
}

func awaitBackoffReport(t *testing.T, l *followLoc, fp *followProc, server string, after time.Time, bound time.Duration) (syncstate.ServerBackoff, error) {
	t.Helper()
	var rec syncstate.ServerBackoff
	err := awaitReport("follow reports backoff from "+server, bound, func() bool {
		var found bool
		rec, found = followBackoff(t, l, server)
		return found && rec.Until.After(after) && !followState(t, l).FollowConnected
	}, followStateNote(t, l, fp))
	return rec, err
}

func awaitFollowPass(t *testing.T, l *followLoc, fp *followProc) {
	t.Helper()
	if err := awaitReport("follow's first good pass", followStepBound, func() bool {
		st := followState(t, l)
		return st.FollowConnected && !st.FollowProvenAt.IsZero()
	}, followStateNote(t, l, fp)); err != nil {
		t.Fatalf("%v", err)
	}
}

func heldTick(t *testing.T, fp *followProc, l *followLoc) (result, time.Time) {
	t.Helper()
	fp.hold(t)
	r := l.s.run("ledger", "autosync", "--no-offset")
	return r, time.Now()
}

func TestTimerSkipsWhileFollowIsConnected(t *testing.T) {
	t.Parallel()
	srv := fakeserver.Start(t, devToken)
	a, _ := followPair(t, srv, srv.URL)
	fa := startFollow(t, a)
	awaitFollowPass(t, a, fa)

	last := followState(t, a).FollowBeat
	for round := 1; round <= followTickRounds; round++ {
		if _, err := awaitConnectedReport(t, a, fa, last, followStepBound); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		r, end := heldTick(t, fa, a)
		held := followState(t, a)
		if strings.Contains(r.out, "skipped sync: satelle ledger follow is connected") {
			doc := a.s.run("doctor")
			if !strings.Contains(doc.out, "last timer pass") || !strings.Contains(doc.out, "skipped: satelle ledger follow is connected") {
				t.Errorf("satelle doctor on A lacks the skipped timer pass note:\n%s%s", doc.out, doc.err)
			}
			fa.release(t)
			return
		}
		if held.FollowConnected && end.Sub(held.FollowBeat) <= mirror.FollowStale() {
			t.Fatalf("round %d: the timer pass on A ended %s after the connected beat its held follow recorded at %s, within %s, and did not skip:\n%s%s",
				round, end.Sub(held.FollowBeat).Round(time.Millisecond), held.FollowBeat.Format(time.RFC3339Nano), mirror.FollowStale(), r.out, r.err)
		}
		t.Logf("round %d: the held follow record (connected %v, beat %s) no longer covered the timer pass that ended at %s; follow is let go to record its next beat",
			round, held.FollowConnected, held.FollowBeat.Format(time.RFC3339Nano), end.Format(time.RFC3339Nano))
		last = held.FollowBeat
		fa.release(t)
	}
	t.Fatalf("the timer pass on A did not skip in %d rounds, each delivered after follow reported connected", followTickRounds)
}

func TestTimerTickWaitsForFollowConnectedReport(t *testing.T) {
	t.Parallel()
	srv := fakeserver.Start(t, devToken)
	proxy := newCutProxy(t, strings.TrimPrefix(srv.URL, "http://"))
	_, b := followPair(t, srv, proxy.URL())
	proxy.Cut()
	fb := launchFollow(t, b)

	_, err := awaitConnectedReport(t, b, fb, time.Time{}, 3*time.Second)
	if err == nil {
		t.Fatalf("the wait for a connected report passed though B's follow cannot reach satelle.dev")
	}
	if !strings.Contains(err.Error(), "follow reports connected") {
		t.Errorf("the failure %q does not name the missing connected report", err.Error())
	}
	if at := followState(t, b).TimerPassAt; !at.IsZero() {
		t.Errorf("a timer pass ran on B at %s though follow never reported connected", at.Format(time.RFC3339Nano))
	}
	t.Logf("failure: %v", err)
}

func TestTimerSyncsWhileFollowIsDisconnected(t *testing.T) {
	t.Parallel()
	srv := fakeserver.Start(t, devToken)
	proxy := newCutProxy(t, strings.TrimPrefix(srv.URL, "http://"))
	_, b := followPair(t, srv, proxy.URL())
	fb := startFollow(t, b)
	fb.await(t, followConnected, 15*time.Second)

	fb.kill()
	proxy.Cut()

	r := b.s.run("ledger", "autosync", "--no-offset")
	if strings.Contains(r.out, "skipped sync") || !strings.Contains(r.out, "sync failing") {
		t.Fatalf("the timer pass on B with follow disconnected did not go to the store:\n%s%s", r.out, r.err)
	}
}

const followBackingOff = "backing off until"

func TestTimerSkipsWhileFollowBacksOff(t *testing.T) {
	t.Parallel()
	srv := fakeserver.Start(t, devToken)
	proxy := newCutProxy(t, strings.TrimPrefix(srv.URL, "http://"))
	_, b := followPair(t, srv, proxy.URL())
	fb := startFollow(t, b)
	awaitFollowPass(t, b, fb)

	proxy.Cut()
	var last time.Time
	for round := 1; round <= followTickRounds; round++ {
		if _, err := awaitBackoffReport(t, b, fb, proxy.URL(), last, followStepBound); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		r, end := heldTick(t, fb, b)
		held, _ := followBackoff(t, b, proxy.URL())
		want := "skipped sync: satelle ledger follow backs off from a failing satelle.dev until " + held.Until.Format(time.TimeOnly)
		if strings.Contains(r.out, want) && !strings.Contains(r.out, "sync failing") {
			doc := b.s.run("doctor")
			if !strings.Contains(doc.out, "skipped: satelle ledger follow backs off from a failing satelle.dev") {
				t.Errorf("satelle doctor on B lacks the backoff skip note:\n%s%s", doc.out, doc.err)
			}
			fb.release(t)
			return
		}
		if end.Before(held.Until) {
			t.Fatalf("round %d: the timer pass on B ended at %s, inside the backoff its held follow recorded until %s, and did not skip it:\n%s%s",
				round, end.Format(time.RFC3339Nano), held.Until.Format(time.RFC3339Nano), r.out, r.err)
		}
		t.Logf("round %d: the backoff the held follow recorded ended at %s, before the timer pass ended at %s; follow is let go to record its next period",
			round, held.Until.Format(time.RFC3339Nano), end.Format(time.RFC3339Nano))
		last = held.Until
		fb.release(t)
	}
	t.Fatalf("the timer pass on B did not skip in %d rounds, each delivered after follow reported backoff", followTickRounds)
}

func TestTimerTickWaitsForFollowBackoffReport(t *testing.T) {
	t.Parallel()
	srv := fakeserver.Start(t, devToken)
	proxy := newCutProxy(t, strings.TrimPrefix(srv.URL, "http://"))
	_, b := followPair(t, srv, proxy.URL())
	fb := startFollow(t, b)
	awaitFollowPass(t, b, fb)
	fb.hold(t)
	proxy.Cut()

	_, err := awaitBackoffReport(t, b, fb, proxy.URL(), time.Time{}, 3*time.Second)
	if err == nil {
		t.Fatalf("the wait for a backoff report passed though B's follow is held and cannot record one")
	}
	if !strings.Contains(err.Error(), "follow reports backoff from") {
		t.Errorf("the failure %q does not name the missing backoff report", err.Error())
	}
	if at := followState(t, b).TimerPassAt; !at.IsZero() {
		t.Errorf("a timer pass ran on B at %s though follow never reported backoff", at.Format(time.RFC3339Nano))
	}
	if rec, found := followBackoff(t, b, proxy.URL()); found {
		t.Errorf("B holds a backoff record until %s though its follow was held before the cut", rec.Until.Format(time.RFC3339Nano))
	}
	t.Logf("failure: %v", err)
}
