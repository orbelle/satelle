package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/integration"
	"github.com/bobmcallan/satelle/internal/integration/common"
	"github.com/bobmcallan/satelle/internal/ledger"
)

type (
	Request   = common.Request
	Result    = common.Result
	Adapter   = common.DispatchAdapter
	Diagnosis = common.Diagnosis
)

const PresetSession = "session"

func AdapterFor(b Binding) (Adapter, error) {
	bin, _, err := common.CommandFields(b)
	if err != nil {
		return nil, err
	}
	p := common.Preset(bin)
	if p == PresetSession {
		return session{}, nil
	}
	if a, ok := integration.Dispatch(p); ok {
		return a, nil
	}
	names := append(integration.Dispatches(), PresetSession)
	return nil, fmt.Errorf("command %q names no adapter (%s or %s)", b.Command, strings.Join(names[:len(names)-1], ", "), names[len(names)-1])
}

func Diagnose(b Binding, err error) (Diagnosis, bool) {
	if err == nil {
		return Diagnosis{}, false
	}
	a, aerr := AdapterFor(b)
	if aerr != nil {
		return Diagnosis{}, false
	}
	d, ok := a.(common.Diagnoser)
	if !ok {
		return Diagnosis{}, false
	}
	return d.Diagnose(err.Error())
}

func IsSession(b Binding) bool {
	bin, _, err := common.CommandFields(b)
	return err == nil && common.Preset(bin) == PresetSession
}

type Role string

const (
	Perform Role = "perform"
	Judge   Role = "judge"
)

var PerformerDenies = []string{"Bash(satelle story set:*)", "Bash(satelle task set:*)", "Bash(satelle execution set:*)"}

type Dispatcher interface {
	Dispatch(ctx context.Context, role Role, req Request) (Result, error)
}

func CheckJudge(b Binding) error {
	a, err := AdapterFor(b)
	if err != nil {
		return err
	}
	if !IsReadOnly(b.Tools) {
		return fmt.Errorf("agent %q may not judge: its grant %v is not read-only (%s)", b.Name, b.Tools, strings.Join(common.ReadOnlyTools, " "))
	}
	if !a.EnforcesGrants() {
		return fmt.Errorf("agent %q may not judge: the %s adapter does not enforce tool grants", b.Name, a.Name())
	}
	if _, err := a.Argv(Request{Binding: b}); err != nil {
		return fmt.Errorf("agent %q may not judge: %w", b.Name, err)
	}
	return nil
}

type Runner struct{}

func (Runner) Dispatch(ctx context.Context, role Role, req Request) (Result, error) {
	b := req.Binding
	a, err := AdapterFor(b)
	if err != nil {
		return Result{}, err
	}
	if p := b.Placement; p != "" && p != PlaceLocal {
		return Result{}, fmt.Errorf("agent %q is placed %q, which is not dispatched locally", b.Name, p)
	}
	var worker string
	switch role {
	case Judge:
		if err := CheckJudge(b); err != nil {
			return Result{}, err
		}
		worker = ledger.RoleJudge
	case Perform:
		req.Deny = append(append([]string{}, req.Deny...), PerformerDenies...)
		worker = ledger.RolePerformer
	default:
		return Result{}, fmt.Errorf("unknown role %q", role)
	}
	req.Env = append(append([]string{}, req.Env...), config.WorkerEnv+"="+worker)
	req.Trace = common.OpenLog(req.Log)
	defer closeLog(req.Trace, req.Log)
	target := req.Target != nil
	if target {
		if req, err = ConfineTarget(a, req); err != nil {
			return Result{}, err
		}
		req.Trace.Redacting(req.Redact)
		if !req.Target.Outside && common.GrantsBash(req.Binding.Tools) {
			launch, note := targetGitGuard(req.Target.Worktree)
			req.Launch = launch
			req.Trace.Line("satelle: ", []byte("target config guard: "+note))
		}
		locks, lerr := snapshotConfigLocks(req.Target.Worktree)
		var regErr *registryError
		switch {
		case errors.As(lerr, &regErr):
			return Result{}, fmt.Errorf("target config.lock registry: %w", lerr)
		case lerr != nil:
			req.Trace.Line("satelle: ", []byte("target config.lock: not tracked: "+lerr.Error()))
		}
		defer endConfigLocks(locks, req.Trace)
	}
	if role == Judge {
		var note string
		bin, _, _ := common.CommandFields(b)
		req.Launch, note = readBound(a, req, bin)
		req.Trace.Line("satelle: ", []byte("read bound: "+note))
	}
	start := time.Now()
	res, err := a.Run(ctx, req)
	res.Duration = time.Since(start)
	if target {
		res.Text = req.Clean(res.Text)
		if err != nil {
			err = errors.New(req.Clean(err.Error()))
		}
	}
	if res.Model == "" {
		res.Model = b.Model
	}
	if res.Command == "" {
		res.Command = b.Command
	}
	return res, err
}

type session struct{}

func (session) Name() string         { return PresetSession }
func (session) EnforcesGrants() bool { return false }
func (session) Confinement() common.Confinement {
	return common.Confinement{}
}
func (session) Argv(Request) ([]string, error) {
	return nil, errors.New("a session binding is performed by the interactive session, not dispatched")
}
func (s session) Run(context.Context, Request) (Result, error) {
	_, err := s.Argv(Request{})
	return Result{}, err
}
