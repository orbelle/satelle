package pi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/integration/common"
	"github.com/bobmcallan/satelle/internal/procgroup"
)

const (
	Name = "pi"
	CLI  = "pi"
)

type Dispatch struct{}

func (Dispatch) Name() string         { return CLI }
func (Dispatch) EnforcesGrants() bool { return true }

func (Dispatch) Confinement() common.Confinement {
	return common.Confinement{
		ProjectFiles: []string{".pi"},
		AuthEnv:      piAuthEnv,
		Context:      true,
		HomeDirs:     []string{".pi"},
	}
}

var piAuthEnv = []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY", "OPENROUTER_API_KEY"}

var piProviderAuth = map[string]string{
	"anthropic":  "ANTHROPIC_API_KEY",
	"openai":     "OPENAI_API_KEY",
	"google":     "GEMINI_API_KEY",
	"openrouter": "OPENROUTER_API_KEY",
}

const (
	codemodeTool      = "codemode"
	codemodeExtension = "builtin:codemode"
	codemodeTempDir   = "satelle-pi-codemode-"
)

var piColdFlags = []string{"--no-session", "--no-extensions", "--no-skills", "--no-prompt-templates", "--no-context-files", "--no-mcp", "--no-themes"}

var piTools = map[string][]string{
	common.ToolRead:     {"read"},
	common.ToolGrep:     {"grep"},
	common.ToolGlob:     {"find", "ls"},
	common.ToolEdit:     {"edit"},
	common.ToolWrite:    {"write"},
	common.ToolBash:     {"bash"},
	common.ToolCodemode: {codemodeTool},
}

const piGrace = 2 * time.Second

func (Dispatch) Argv(req common.Request) ([]string, error) {
	argv, _, err := buildArgv(req, guardPlaceholder)
	return argv, err
}

func buildArgv(req common.Request, guard string) (argv, scoped []string, err error) {
	b := req.Binding
	bin, extra, err := common.CommandFields(b)
	if err != nil {
		return nil, nil, err
	}
	plain, scoped := common.SplitDenies(b.Tools, req.Denies())
	var unguarded []string
	for _, d := range scoped {
		if _, _, ok := common.SatelleCommandDeny(d); !ok {
			unguarded = append(unguarded, d)
		}
	}
	if len(unguarded) > 0 {
		return nil, nil, fmt.Errorf("pi adapter cannot express the scoped deny %s on a grant that runs a shell", strings.Join(unguarded, ", "))
	}
	tools, err := common.TranslateTools(CLI, piTools, common.Granted(b, plain))
	if err != nil {
		return nil, nil, err
	}
	argv = append([]string{bin}, extra...)
	argv = append(argv, "--mode", "rpc")
	argv = append(argv, piColdFlags...)
	if len(scoped) > 0 {
		argv = append(argv, "--extension", guard)
	}
	if slices.Contains(tools, codemodeTool) {
		argv = append(argv, "--extension", codemodeExtension)
	}
	argv = append(argv, "--system-prompt", req.System, "--tools", strings.Join(tools, ","))
	if b.Model != "" {
		argv = append(argv, "--model", b.Model)
	}
	if b.Effort != "" {
		argv = append(argv, "--thinking", b.Effort)
	}
	return argv, scoped, nil
}

func guardedArgv(req common.Request) (argv []string, cleanup func(), err error) {
	argv, scoped, err := buildArgv(req, guardPlaceholder)
	if err != nil || len(scoped) == 0 {
		return argv, func() {}, err
	}
	bin, err := guardBinary()
	if err != nil {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp("", "satelle-pi-")
	if err != nil {
		return nil, nil, fmt.Errorf("pi guard: %w", err)
	}
	cleanup = func() { _ = os.RemoveAll(dir) }
	path := filepath.Join(dir, guardFile)
	if err := os.WriteFile(path, Guard(bin, scoped), 0o600); err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("pi guard: %w", err)
	}
	if argv, _, err = buildArgv(req, path); err != nil {
		cleanup()
		return nil, nil, err
	}
	return argv, cleanup, nil
}

func codemodeRun(req common.Request) ([]string, func(), error) {
	b := req.Binding
	plain, _ := common.SplitDenies(b.Tools, req.Denies())
	if !slices.Contains(common.Granted(b, plain), common.ToolCodemode) {
		return common.Environ(req), func() {}, nil
	}
	dir, err := os.MkdirTemp("", codemodeTempDir)
	if err != nil {
		return nil, nil, fmt.Errorf("pi codemode: %w", err)
	}
	provider, _, found := strings.Cut(b.Model, "/")
	var keep []string
	if name := piProviderAuth[provider]; found && name != "" {
		keep = []string{name}
	}
	drop := []string{"TMPDIR"}
	for _, name := range piAuthEnv {
		if !slices.Contains(keep, name) {
			drop = append(drop, name)
		}
	}
	scoped := common.Request{Target: req.Target, Env: req.Env, DropEnv: append(slices.Clone(req.DropEnv), drop...)}
	if req.Target == nil {
		allowed, _ := config.TargetAgentEnv(os.Environ(), keep, nil)
		scoped.Target = &common.Target{Environ: allowed}
	}
	return append(common.Environ(scoped), "TMPDIR="+dir), func() { _ = os.RemoveAll(dir) }, nil
}

type piRecord struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	Success *bool           `json:"success"`
	Error   string          `json:"error"`
	Data    json.RawMessage `json:"data"`
	Message json.RawMessage `json:"message"`
	Method  string          `json:"method"`
}

type piMessage struct {
	Role          string          `json:"role"`
	Provider      string          `json:"provider"`
	Model         string          `json:"model"`
	ResponseModel string          `json:"responseModel"`
	Content       json.RawMessage `json:"content"`
}

func (m piMessage) text() string {
	var blocks []struct{ Type, Text string }
	if json.Unmarshal(m.Content, &blocks) != nil {
		var s string
		_ = json.Unmarshal(m.Content, &s)
		return s
	}
	var b strings.Builder
	for _, bl := range blocks {
		if bl.Type == "text" {
			b.WriteString(bl.Text)
		}
	}
	return b.String()
}

func (m piMessage) model() string {
	model := m.ResponseModel
	if model == "" {
		model = m.Model
	}
	if model != "" && m.Provider != "" && !strings.HasPrefix(model, m.Provider+"/") {
		return m.Provider + "/" + model
	}
	return model
}

const (
	piPromptID = "satelle-prompt"
	piTextID   = "satelle-text"
	piStatsID  = "satelle-stats"
)

func (p Dispatch) Run(ctx context.Context, req common.Request) (common.Result, error) {
	if _, _, err := buildArgv(req, guardPlaceholder); err != nil {
		return common.Result{}, err
	}
	if err := common.CheckConfined(req); err != nil {
		return common.Result{}, err
	}
	argv, cleanup, err := guardedArgv(req)
	if err != nil {
		return common.Result{}, err
	}
	defer cleanup()
	env, codemodeCleanup, err := codemodeRun(req)
	if err != nil {
		return common.Result{}, err
	}
	defer codemodeCleanup()
	if argv, err = common.Wrap(req, argv); err != nil {
		return common.Result{}, err
	}
	req.Trace.Argv(argv)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = req.Dir
	cmd.Env = env
	procgroup.Set(cmd)
	cmd.WaitDelay = piGrace
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return common.Result{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return common.Result{}, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return common.Result{}, fmt.Errorf("pi: start: %w", err)
	}
	lines := make(chan []byte)
	go func() {
		defer close(lines)
		r := bufio.NewReader(stdout)
		for {
			line, err := r.ReadBytes('\n')
			if t := bytes.TrimSpace(line); len(t) > 0 {
				req.Trace.Line("< ", t)
				lines <- t
			}
			if err != nil {
				return
			}
		}
	}()
	end := func() {
		go func() {
			for range lines {
			}
		}()
		_ = stdin.Close()
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(piGrace):
			_ = procgroup.Kill(cmd)
			<-done
		}
		req.Trace.Output("stderr: ", stderr.Bytes())
	}
	send := func(v map[string]any) error {
		b, _ := json.Marshal(v)
		req.Trace.Line("> ", b)
		_, err := stdin.Write(append(b, '\n'))
		return err
	}

	var res common.Result
	var lastText string
	var text *string
	settled, gotText, gotStats := false, false, false
	handle := func(line []byte) error {
		var rec piRecord
		if json.Unmarshal(line, &rec) != nil {
			return nil
		}
		ok := rec.Success != nil && *rec.Success
		switch rec.Type {
		case "agent_settled":
			settled = true
		case "message_end":
			var m piMessage
			if json.Unmarshal(rec.Message, &m) == nil && m.Role == "assistant" {
				lastText = m.text()
				if mod := m.model(); mod != "" {
					res.Model = mod
				}
			}
		case "extension_ui_request":
			switch rec.Method {
			case "select", "confirm", "input", "editor":
				_ = send(map[string]any{"type": "extension_ui_response", "id": rec.ID, "cancelled": true})
			}
		case "response":
			switch rec.ID {
			case piPromptID:
				if !ok {
					return fmt.Errorf("pi refused the prompt: %s", rec.Error)
				}
				var d struct{ Disposition string }
				if json.Unmarshal(rec.Data, &d) == nil && d.Disposition == "handled" {
					settled = true
				}
			case piTextID:
				gotText = true
				var d struct{ Text *string }
				if ok && json.Unmarshal(rec.Data, &d) == nil {
					text = d.Text
				}
			case piStatsID:
				gotStats = true
				var d struct {
					Tokens *struct{ Input, Output, CacheRead, CacheWrite int }
				}
				if ok && json.Unmarshal(rec.Data, &d) == nil && d.Tokens != nil {
					res.TokensIn = d.Tokens.Input + d.Tokens.CacheRead + d.Tokens.CacheWrite
					res.TokensOut = d.Tokens.Output
				}
			}
		}
		return nil
	}

	if err := send(map[string]any{"id": piPromptID, "type": "prompt", "message": req.Prompt}); err != nil {
		end()
		return res, fmt.Errorf("pi: send prompt: %w", err)
	}
	for !settled {
		select {
		case <-ctx.Done():
			_ = procgroup.Kill(cmd)
			end()
			return res, fmt.Errorf("pi: %w", ctx.Err())
		case line, open := <-lines:
			if !open {
				end()
				return res, fmt.Errorf("pi exited before it settled: %s", common.Tail([]byte(req.Clean(stderr.String())), 2000))
			}
			if err := handle(line); err != nil {
				end()
				return res, err
			}
		}
	}
	_ = send(map[string]any{"id": piTextID, "type": "get_last_assistant_text"})
	_ = send(map[string]any{"id": piStatsID, "type": "get_session_stats"})
	wait := time.After(piGrace)
replies:
	for !gotText || !gotStats {
		select {
		case <-ctx.Done():
			_ = procgroup.Kill(cmd)
			end()
			return res, fmt.Errorf("pi: %w", ctx.Err())
		case <-wait:
			break replies
		case line, open := <-lines:
			if !open {
				break replies
			}
			_ = handle(line)
		}
	}
	end()
	res.Text = lastText
	if text != nil && strings.TrimSpace(*text) != "" {
		res.Text = *text
	}
	if strings.TrimSpace(res.Text) == "" {
		return res, fmt.Errorf("pi settled without an answer: %s", common.Tail([]byte(req.Clean(stderr.String())), 2000))
	}
	return res, nil
}
