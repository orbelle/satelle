package localanswer

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/wire/localpb"
)

func project(t *testing.T, withData bool) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if withData {
		if err := os.MkdirAll(filepath.Join(dir, config.DefaultDataDir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestHeldProject(t *testing.T) {
	held, bare, unlisted := project(t, true), project(t, false), project(t, true)
	gc := config.GlobalConfig{Projects: config.ProjectsConfig{Paths: []string{held, bare}}}
	if d, ok := heldProject(gc, held); !ok || filepath.Base(d) != config.DefaultDataDir {
		t.Errorf("a listed path with .satelle: %q, %v", d, ok)
	}
	for name, p := range map[string]string{"unlisted": unlisted, "listed without .satelle": bare, "empty": "", "blank": "  "} {
		if d, ok := heldProject(gc, p); ok {
			t.Errorf("%s (%q) is held at %q", name, p, d)
		}
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(held, link); err != nil {
			t.Fatal(err)
		}
		if _, ok := heldProject(gc, link); !ok {
			t.Error("a symlinked spelling of a listed path is not held")
		}
	}
}

func withKey(key string) context.Context {
	return metadata.NewIncomingContext(context.Background(), metadata.Pairs(KeyHeader, key))
}

func TestAnswerKeyRequired(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SATELLE_HOME", home)
	key, err := config.AnswerKey(home)
	if err != nil {
		t.Fatal(err)
	}
	s := New(home, key)
	req := &localpb.AnswerRequestRequest{ProjectPath: project(t, true), RequestId: "req_1", Option: "a"}
	for name, ctx := range map[string]context.Context{
		"no metadata": context.Background(),
		"wrong key":   withKey("0000"),
		"empty key":   withKey(""),
	} {
		_, err := s.AnswerRequest(ctx, req)
		if status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: %v, want PermissionDenied", name, err)
		}
	}
	if _, err := New(home, "").AnswerRequest(withKey(""), req); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a server with no key accepted an empty key: %v", err)
	}
	_, err = s.AnswerRequest(withKey(key), req)
	if got := reason(err); got != ReasonNeedsCLI {
		t.Fatalf("the right key on an unheld project: %v (reason %q), want %s", err, got, ReasonNeedsCLI)
	}
	st, _ := status.FromError(err)
	if st.Code() != codes.FailedPrecondition {
		t.Fatalf("code %v", st.Code())
	}
}

func reason(err error) string {
	st, ok := status.FromError(err)
	if !ok {
		return ""
	}
	for _, d := range st.Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok {
			return info.GetReason()
		}
	}
	return ""
}

func TestCommandNamesTheAnswer(t *testing.T) {
	v := int32(2)
	cases := map[string]*localpb.AnswerRequestRequest{
		"satelle request answer req_1 --option a":                       {RequestId: "req_1", Option: "a"},
		`satelle request answer req_1 --text "ship it" --comment "why"`: {RequestId: "req_1", Text: "ship it", Comment: "why"},
		"satelle request answer req_1 --option reject --version 2":      {RequestId: "req_1", Option: "reject", Version: &v},
		"satelle request answer - --option -":                           {},
	}
	for want, req := range cases {
		if got := (answer{req: req}).Command(); got != want {
			t.Errorf("Command() = %q, want %q", got, want)
		}
	}
}
