package serve

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/bobmcallan/satelle/internal/buildinfo"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/readmodel"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
	"github.com/bobmcallan/satelle/internal/wire/localpb"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

var (
	errNoAnswer       = errors.New("healthz never answered before the test deadline")
	errRunExitedEarly = errors.New("serve.Run returned nil before healthz answered")
)

func runEnded(err error) error {
	if err == nil {
		return errRunExitedEarly
	}
	return fmt.Errorf("serve.Run returned before healthz answered: %w", err)
}

func waitServing(t *testing.T, port int, errc <-chan error, refused func()) error {
	t.Helper()
	url := fmt.Sprintf("http://127.0.0.1:%d/healthz", port)
	client := &http.Client{Timeout: 2 * time.Second}
	var deadline <-chan time.Time
	if d, ok := t.Deadline(); ok {
		timer := time.NewTimer(time.Until(d) - 5*time.Second)
		defer timer.Stop()
		deadline = timer.C
	}
	noAnswer := fmt.Errorf("healthz on :%d: %w", port, errNoAnswer)
	for {
		ctx, cancel := context.WithCancel(context.Background())
		answered := make(chan bool, 1)
		go func() { answered <- probeHealthz(ctx, client, url) }()
		select {
		case err := <-errc:
			cancel()
			return runEnded(err)
		case <-deadline:
			cancel()
			return noAnswer
		case ok := <-answered:
			cancel()
			if ok {
				return nil
			}
		}
		if refused != nil {
			refused()
		}
		select {
		case err := <-errc:
			return runEnded(err)
		case <-deadline:
			return noAnswer
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func probeHealthz(ctx context.Context, client *http.Client, url string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func startHeld(t *testing.T, opts Options) (errc <-chan error, release func(), stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	hold := make(chan struct{})
	ch := make(chan error, 1)
	done := make(chan struct{})
	var result error
	go func() {
		defer close(done)
		select {
		case <-hold:
			result = Run(ctx, opts)
		case <-ctx.Done():
			result = ctx.Err()
		}
		ch <- result
	}()
	release = sync.OnceFunc(func() { close(hold) })
	stop = sync.OnceValue(func() error {
		cancel()
		<-done
		return result
	})
	t.Cleanup(func() {
		_ = stop()
		if leaked := replicaGoroutines(); len(leaked) > 0 {
			t.Errorf("replica goroutine still running after serve.Run returned:\n%s", strings.Join(leaked, "\n\n"))
		}
	})
	return ch, release, stop
}

func replicaGoroutines() []string {
	buf := make([]byte, 1<<16)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	var leaked []string
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, "internal/readmodel.(*Replica).") {
			leaked = append(leaked, g)
		}
	}
	return leaked
}

func serveHeld(t *testing.T, port int, opts Options) func() {
	t.Helper()
	errc, release, stop := startHeld(t, opts)
	if err := waitServing(t, port, errc, release); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := stop(); err != nil {
			t.Fatalf("Run after cancel: %v", err)
		}
	}
}

func TestServePortIgnoresRepoConfig(t *testing.T) {
	isolateHome(t)
	port := freePort(t)
	if err := config.SaveGlobal(config.GlobalConfig{Service: config.ServiceConfig{Port: port, Addr: "127.0.0.1"}}); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	dataDir := filepath.Join(repo, config.DefaultDataDir)
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, config.ConfigName), []byte("web_port = 9000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stop := serveHeld(t, port, Options{})
	if ln, err := net.Listen("tcp", "127.0.0.1:9000"); err == nil {
		_ = ln.Close()
	}
	stop()
}

func TestZeroConfigRepoServes(t *testing.T) {
	isolateHome(t)
	port := freePort(t)
	stop := serveHeld(t, port, Options{Addr: "127.0.0.1", Port: port})
	stop()
}

func TestServeAddrUsesGlobalWhenEmpty(t *testing.T) {
	isolateHome(t)
	port := freePort(t)
	if err := config.SaveGlobal(config.GlobalConfig{Service: config.ServiceConfig{Port: port, Addr: "127.0.0.1"}}); err != nil {
		t.Fatal(err)
	}
	stop := serveHeld(t, port, Options{})
	stop()
}

func TestWaitServingReturnsRunError(t *testing.T) {
	isolateHome(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	port := ln.Addr().(*net.TCPAddr).Port
	errc, release, _ := startHeld(t, Options{Addr: "127.0.0.1", Port: port})
	release()
	err = waitServing(t, port, errc, nil)
	if err == nil {
		t.Fatal("waitServing = nil on a held port, want Run's listen error")
	}
	if errors.Is(err, errNoAnswer) || errors.Is(err, errRunExitedEarly) {
		t.Fatalf("waitServing = %v, want Run's error", err)
	}
	var opErr *net.OpError
	if !errors.As(err, &opErr) || opErr.Op != "listen" {
		t.Fatalf("waitServing = %v, want a wrapped listen *net.OpError", err)
	}
}

func replicaLoadingCredentials() bool {
	for _, g := range replicaGoroutines() {
		if strings.Contains(g, "internal/hosted.FileStore.read") {
			return true
		}
	}
	return false
}

func TestRunWaitsForReplicaOnListenError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("holds the replica in its credential load with a named pipe")
	}
	isolateHome(t)
	t.Setenv(hosted.SessionTokenEnv, "")
	fake := fakeserver.Start(t, "tok")
	credPath, err := hosted.CredentialsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(credPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("mkfifo", credPath).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo %s: %v %s", credPath, err, out)
	}
	release := sync.OnceFunc(func() {
		if w, err := os.OpenFile(credPath, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = w.Close()
		}
	})
	t.Cleanup(release)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	port := ln.Addr().(*net.TCPAddr).Port
	gc := config.GlobalConfig{Service: config.ServiceConfig{Port: port, Addr: "127.0.0.1"}}
	gc.Hosted.Server = fake.URL
	if err := config.SaveGlobal(gc); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	errc := make(chan error, 1)
	go func() { errc <- Run(ctx, Options{}) }()
	deadline := time.After(10 * time.Second)
	for !replicaLoadingCredentials() {
		select {
		case err := <-errc:
			t.Fatalf("Run returned %v before its replica loaded credentials", err)
		case <-deadline:
			t.Fatal("the replica never loaded credentials")
		case <-time.After(5 * time.Millisecond):
		}
	}
	select {
	case err := <-errc:
		t.Fatalf("Run returned %v while its replica was still loading credentials", err)
	case <-time.After(200 * time.Millisecond):
	}
	release()
	err = <-errc
	var opErr *net.OpError
	if !errors.As(err, &opErr) || opErr.Op != "listen" {
		t.Fatalf("Run on a held port = %v, want a listen *net.OpError", err)
	}
	if leaked := replicaGoroutines(); len(leaked) > 0 {
		t.Fatalf("replica goroutine still running after serve.Run returned:\n%s", strings.Join(leaked, "\n\n"))
	}
}

func TestInstalledBuilds(t *testing.T) {
	home := t.TempDir()
	dir := t.TempDir()
	daemon := filepath.Join(dir, "satelled")
	cliName := "satelle"
	if runtime.GOOS == "windows" {
		cliName += ".exe"
	}
	cli := filepath.Join(dir, cliName)
	for _, p := range []string{daemon, cli} {
		if err := os.WriteFile(p, []byte("bin"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	read := installedBuilds(home, daemon, nil, false)
	got := read()
	if got.Daemon != buildinfo.Resolve().String() {
		t.Errorf("Daemon = %q, want this build %q", got.Daemon, buildinfo.Resolve().String())
	}
	if !strings.Contains(got.CLI, "has not run since it was installed") {
		t.Errorf("CLI before it ran = %q", got.CLI)
	}
	line := "satelle 9.9.9 (commit c, built b)"
	if err := buildinfo.Record(home, cli, line); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.CLI != line {
		t.Errorf("CLI after it recorded = %q, want %q", got.CLI, line)
	}
	if err := os.WriteFile(daemon, []byte("a replaced binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := read(); !strings.Contains(got.Daemon, "changed since it last ran") {
		t.Errorf("Daemon after replacement = %q", got.Daemon)
	}
	if got.External {
		t.Errorf("External without an external supervisor: %+v", got)
	}
	if got := installedBuilds(home, daemon, nil, true)(); !got.External {
		t.Errorf("External not carried: %+v", got)
	}
	if got := installedBuilds(home, "", errors.New("no exe"), true)(); !strings.HasPrefix(got.CLI, "unknown (") || !strings.HasPrefix(got.Daemon, "unknown (") || !got.External {
		t.Errorf("no executable: %+v", got)
	}
}

func TestServeAnswersReadServiceOnServicePort(t *testing.T) {
	isolateHome(t)
	t.Setenv(hosted.SessionTokenEnv, "")
	fake := fakeserver.Start(t, "tok")
	if err := (hosted.FileStore{}).Save(hosted.Credential{ServerURL: fake.URL, AccessToken: "tok", RefreshToken: "r"}); err != nil {
		t.Fatal(err)
	}
	dev, err := hosted.Dial(fake.URL, hosted.FileStore{}, hosted.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	if _, err := dev.Projects.CreateProject(context.Background(), &satellepb.CreateProjectRequest{Slug: "elsewhere"}); err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	gc := config.GlobalConfig{Service: config.ServiceConfig{Port: port, Addr: "127.0.0.1"}}
	gc.Hosted.Server = fake.URL
	if err := config.SaveGlobal(gc); err != nil {
		t.Fatal(err)
	}
	stop := serveHeld(t, port, Options{})
	defer stop()

	conn, err := grpc.NewClient(fmt.Sprintf("127.0.0.1:%d", port), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := localpb.NewReadServiceClient(conn)
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := client.ListProjects(context.Background(), &localpb.ListProjectsRequest{})
		if err == nil && len(resp.GetProjects()) == 1 && resp.GetProjects()[0].GetSlug() == "elsewhere" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ListProjects over gRPC on the service port: %+v %v", resp, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ProtoMajor != 1 {
		t.Fatalf("GET / on the same port: %s (HTTP/%d)", resp.Status, resp.ProtoMajor)
	}
}

type stubAnswer struct {
	localpb.UnimplementedAnswerServiceServer
}

func (stubAnswer) AnswerRequest(context.Context, *localpb.AnswerRequestRequest) (*localpb.AnswerRequestResponse, error) {
	return &localpb.AnswerRequestResponse{RequestId: "req_stub", Status: "answered"}, nil
}

func TestAnswerCallRegisteredBehindLoopback(t *testing.T) {
	g := readmodel.NewGRPCServer(&readmodel.Service{})
	registerAnswer(g, nil)
	if _, ok := g.GetServiceInfo()[localpb.AnswerService_ServiceDesc.ServiceName]; ok {
		t.Fatal("the answer service is registered with no Answer")
	}
	registerAnswer(g, stubAnswer{})
	info := g.GetServiceInfo()
	for _, name := range []string{localpb.AnswerService_ServiceDesc.ServiceName, localpb.ReadService_ServiceDesc.ServiceName} {
		if _, ok := info[name]; !ok {
			t.Errorf("%s is not registered: %v", name, info)
		}
	}
	for name := range info {
		if strings.Contains(name, "reflection") {
			t.Errorf("a reflection service is registered: %s", name)
		}
	}

	isolateHome(t)
	t.Setenv(hosted.SessionTokenEnv, "")
	port := freePort(t)
	if err := config.SaveGlobal(config.GlobalConfig{Service: config.ServiceConfig{Port: port, Addr: "127.0.0.1"}}); err != nil {
		t.Fatal(err)
	}
	stop := serveHeld(t, port, Options{Answer: stubAnswer{}})
	defer stop()
	conn, err := grpc.NewClient(fmt.Sprintf("127.0.0.1:%d", port), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	resp, err := localpb.NewAnswerServiceClient(conn).AnswerRequest(context.Background(), &localpb.AnswerRequestRequest{RequestId: "req_1"})
	if err != nil || resp.GetRequestId() != "req_stub" {
		t.Fatalf("the answer call on the service port: %+v %v", resp, err)
	}
}
