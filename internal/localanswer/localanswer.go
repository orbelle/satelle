package localanswer

import (
	"context"
	"crypto/subtle"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/bobmcallan/satelle/internal/checkout"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/wire/localpb"
)

const (
	KeyHeader      = "x-satelle-answer-key"
	Domain         = "satelle.local.v1"
	ReasonRefused  = "ANSWER_REFUSED"
	ReasonNeedsCLI = "NEEDS_CLI"
)

type Server struct {
	localpb.UnimplementedAnswerServiceServer
	home, key string
}

func New(home, key string) *Server { return &Server{home: home, key: key} }

func (s *Server) AnswerRequest(ctx context.Context, req *localpb.AnswerRequestRequest) (*localpb.AnswerRequestResponse, error) {
	if !s.keyOK(ctx) {
		return nil, status.Errorf(codes.PermissionDenied,
			"satelled's answer call needs this machine's answer key (%s, from %s); nothing was appended", KeyHeader, config.AnswerKeyPath(s.home))
	}
	a := answer{req: req}
	gc, err := config.LoadGlobal()
	if err != nil {
		return nil, status.Errorf(codes.Internal, "read the global config: %v", err)
	}
	dataDir, ok := heldProject(gc, req.GetProjectPath())
	if !ok {
		return nil, a.needsCLI(fmt.Sprintf("%s is not a project whose chain is held on this machine", orDash(req.GetProjectPath())))
	}
	gitEnv := config.GitLookupEnv(os.Environ(), config.WithheldNames(os.Environ()))
	k, err := checkout.Open(checkout.Locate(dataDir, gitEnv), checkout.Options{Harness: hook.Caller()})
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	defer k.Close()
	id := req.GetRequestId()
	if _, err := k.Request(id); err != nil {
		return nil, a.needsCLI(fmt.Sprintf("request %s is not on this machine's ledger", orDash(id)))
	}
	version := a.version()
	r, c, err := k.CheckAnswer(id, req.GetOption(), req.GetText(), "", version)
	if err != nil {
		return nil, refused(err)
	}
	if why := k.CLIOnlyAnswer(r, c); why != "" {
		return nil, a.needsCLI(fmt.Sprintf("request %s (class %s) %s", r.ID, r.Class, why))
	}
	r, err = k.AnswerRequest(id, req.GetOption(), req.GetText(), req.GetComment(), "", version, false, actor(), nil)
	if err != nil {
		return nil, refused(err)
	}
	return response(r), nil
}

func (s *Server) keyOK(ctx context.Context) bool {
	if s.key == "" {
		return false
	}
	md, _ := metadata.FromIncomingContext(ctx)
	for _, v := range md.Get(KeyHeader) {
		if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(v)), []byte(s.key)) == 1 {
			return true
		}
	}
	return false
}

func heldProject(gc config.GlobalConfig, path string) (string, bool) {
	if strings.TrimSpace(path) == "" {
		return "", false
	}
	want := checkout.Canonical(path)
	for _, p := range gc.Projects.Paths {
		if strings.TrimSpace(p) == "" || !samePath(checkout.Canonical(p), want) {
			continue
		}
		dataDir, ok := config.FindDataDir(want)
		if ok && samePath(checkout.Canonical(dataDir), filepath.Join(want, config.DefaultDataDir)) {
			return dataDir, true
		}
	}
	return "", false
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func actor() string {
	if u := config.OSUser(); u != "" {
		return u
	}
	return "cli"
}

type answer struct{ req *localpb.AnswerRequestRequest }

func (a answer) version() *int {
	if a.req.Version == nil {
		return nil
	}
	v := int(a.req.GetVersion())
	return &v
}

func (a answer) Command() string {
	q := a.req
	line := "satelle request answer " + orDash(q.GetRequestId())
	if q.GetText() != "" && q.GetOption() == "" {
		line += fmt.Sprintf(" --text %q", q.GetText())
	} else {
		line += " --option " + orDash(q.GetOption())
	}
	if q.GetComment() != "" {
		line += fmt.Sprintf(" --comment %q", q.GetComment())
	}
	if q.Version != nil {
		line += fmt.Sprintf(" --version %d", q.GetVersion())
	}
	return line
}

func (a answer) needsCLI(why string) error {
	cmd := a.Command()
	msg := fmt.Sprintf("%s; satelled does not accept it: answer with %s on a machine holding its chain; nothing was appended", why, cmd)
	return withInfo(status.New(codes.FailedPrecondition, msg), ReasonNeedsCLI,
		map[string]string{"command": cmd, "project_path": a.req.GetProjectPath()})
}

func refused(err error) error {
	return withInfo(status.New(codes.FailedPrecondition, err.Error()), ReasonRefused, nil)
}

func withInfo(st *status.Status, reason string, md map[string]string) error {
	d, err := st.WithDetails(&errdetails.ErrorInfo{Reason: reason, Domain: Domain, Metadata: md})
	if err != nil {
		return st.Err()
	}
	return d.Err()
}

func response(r item.Request) *localpb.AnswerRequestResponse {
	out := &localpb.AnswerRequestResponse{
		RequestId:     r.ID,
		Status:        r.Status,
		AnswerOption:  r.AnswerOption,
		AnsweredProof: r.AnsweredProof,
		AnsweredEvent: r.AnsweredEvent,
		BodyVersion:   int32(r.BodyVersion),
	}
	if r.AnsweredAt != nil {
		out.AnsweredAt = timestamppb.New(*r.AnsweredAt)
	}
	if r.AnsweredBy != nil {
		out.AnsweredBy = *r.AnsweredBy
	}
	return out
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}
