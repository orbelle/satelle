package serve

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc"

	"github.com/bobmcallan/satelle/internal/buildinfo"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/localchain"
	"github.com/bobmcallan/satelle/internal/logfile"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/readmodel"
	"github.com/bobmcallan/satelle/internal/web"
	"github.com/bobmcallan/satelle/internal/wire/localpb"
)

type Options struct {
	Addr   string
	Port   int
	Answer localpb.AnswerServiceServer
	Creds  hosted.Store
}

func Run(ctx context.Context, opts Options) error {
	gc, _ := config.LoadGlobal()
	port := opts.Port
	if port == 0 {
		port = gc.Service.ResolvePort()
	}
	addr := opts.Addr
	if addr == "" {
		addr = gc.Service.ResolveAddr()
	}
	listenAddr := fmt.Sprintf("%s:%d", addr, port)

	mirrorPath := mirror.DefaultPath(config.GlobalDir())
	ms, err := mirror.Open(mirrorPath)
	if err != nil {
		return fmt.Errorf("open mirror store: %w", err)
	}
	defer ms.Close()

	serverLog := mirror.ServerLogPath(config.GlobalDir())
	var publishLogs func()
	logLine := newLogLine(serverLog, func() {
		if publishLogs != nil {
			publishLogs()
		}
	})
	exe, exeErr := os.Executable()
	web.SetInstalledBuilds(installedBuilds(config.GlobalDir(), exe, exeErr, gc.Service.External()))
	webSrv := web.NewMirrorHooks(ms, config.SafeCurrentInstanceID(), nil)
	webSrv.Ingest.Log = logLine
	publishLogs = func() { webSrv.Publish("logs") }
	handler := pprofLocal(web.RequestLog(webSrv.Handler, serverLog, serverLogConfig, publishLogs))

	creds := opts.Creds
	if creds == nil {
		creds = hosted.DefaultStore()
	}
	replica := &readmodel.Replica{Store: ms, Creds: creds, Log: logLine}
	grpcSrv := readmodel.NewGRPCServer(&readmodel.Service{Store: ms, Replica: replica})
	registerAnswer(grpcSrv, opts.Answer)
	localchain.Register(grpcSrv, &localchain.Service{Store: ms, OnChange: webSrv.Publish, Log: logLine})
	rctx, stopReplica := context.WithCancel(ctx)
	replicaDone := make(chan struct{})
	go func() {
		defer close(replicaDone)
		replica.Run(rctx)
	}()
	defer func() {
		stopReplica()
		<-replicaDone
	}()

	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	srv := &http.Server{Addr: listenAddr, Handler: localchain.Dispatch(grpcSrv, handler), Protocols: protocols}
	go func() {
		<-ctx.Done()
		stopGRPC(grpcSrv)
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return err
	}

	services := "ReadService, Chain, ItemService and AttachmentService"
	if opts.Answer != nil {
		services = "ReadService, Chain, ItemService, AttachmentService and AnswerService"
	}
	fmt.Printf("satelled (push-fed mirror; request answers over gRPC) http://%s  mirror=%s  grpc %s on the same address (loopback only)  (Ctrl-C to stop)\n", listenAddr, mirrorPath, services)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

var serverLogConfig = logfile.Config{MaxSizeBytes: config.DefaultLogsMaxSizeKB * 1024, MaxFiles: config.DefaultLogsMaxFiles}

func newLogLine(serverLog string, publish func()) func(format string, args ...any) {
	return func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		fmt.Fprintln(os.Stderr, "satelled: "+line)
		_ = logfile.Append(time.Now(), serverLog, serverLogConfig, line)
		if publish != nil {
			publish()
		}
	}
}

func pprofLocal(next http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/debug/pprof/") {
			next.ServeHTTP(w, r)
			return
		}
		if !mirror.LoopbackRemote(r.RemoteAddr) {
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func registerAnswer(g *grpc.Server, answer localpb.AnswerServiceServer) {
	if answer != nil {
		localpb.RegisterAnswerServiceServer(g, answer)
	}
}

func stopGRPC(g *grpc.Server) {
	done := make(chan struct{})
	go func() { g.GracefulStop(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		g.Stop()
	}
}

func installedBuilds(home, exe string, exeErr error, external bool) func() web.InstalledBuilds {
	if exeErr != nil {
		u := fmt.Sprintf("unknown (%v)", exeErr)
		return func() web.InstalledBuilds { return web.InstalledBuilds{CLI: u, Daemon: u, External: external} }
	}
	_ = buildinfo.Record(home, exe, buildinfo.Resolve().String())
	cli := buildinfo.CLIBeside(exe)
	return func() web.InstalledBuilds {
		return web.InstalledBuilds{CLI: buildinfo.Lookup(home, cli), Daemon: buildinfo.Lookup(home, exe), External: external}
	}
}
