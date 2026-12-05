package kernel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledgerstore"
	"github.com/bobmcallan/satelle/internal/procgroup"
	"github.com/bobmcallan/satelle/internal/remote/provider"
	"github.com/bobmcallan/satelle/internal/workflow"
)

var actTimeout = 5 * time.Minute

const (
	actOutputMax = 64 << 10
	actShownMax  = 2 << 10
	actLineMax   = 200
)

type actInput struct {
	Request string         `json:"request"`
	Item    string         `json:"item"`
	Class   string         `json:"class"`
	Option  string         `json:"option"`
	Text    string         `json:"text"`
	Params  map[string]any `json:"params"`
}

func resolveActScript(root, script string) (string, string) {
	if !filepath.IsLocal(filepath.FromSlash(script)) {
		return "", "is not a path under .satelle"
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Sprintf("cannot be resolved: %v", err)
	}
	rootReal, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Sprintf("cannot be resolved: %v", err)
	}
	real, err := filepath.EvalSymlinks(filepath.Join(abs, filepath.FromSlash(script)))
	if errors.Is(err, fs.ErrNotExist) {
		return "", "does not exist under " + root
	}
	if err != nil {
		return "", fmt.Sprintf("cannot be resolved: %v", err)
	}
	if rel, err := filepath.Rel(rootReal, real); err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Sprintf("resolves to %s, outside %s", real, root)
	}
	info, err := os.Lstat(real)
	if err != nil || !info.Mode().IsRegular() {
		return "", "is not a file"
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return "", "is not executable"
	}
	return real, ""
}

func actScriptError(root string, c *workflow.RequestClass) (string, error) {
	real, problem := resolveActScript(root, c.Act.Script)
	if problem != "" {
		return "", fmt.Errorf("%s: request class %s names act script %s, which %s", c.File, c.Name, c.Act.Script, problem)
	}
	return real, nil
}

func actInputError(class string, c *workflow.RequestClass, body string) error {
	input, problems := item.ActInput(body)
	for _, f := range item.UndeclaredActFields(input, c.Act.Params) {
		problems = append(problems, fmt.Sprintf("act input field %s is not a parameter of class %s", f, class))
	}
	if len(problems) == 0 {
		return nil
	}
	params := "none"
	if len(c.Act.Params) > 0 {
		params = strings.Join(c.Act.Params, ", ")
	}
	return fmt.Errorf("%s; its parameters: %s (%s)", strings.Join(problems, "; "), params, c.File)
}

func staleActInput(r item.Request, err error) error {
	return fmt.Errorf("request %s's act input does not fit class %s as declared now: %v; amend the request (satelle request amend) before answering", r.ID, r.Class, err)
}

func actRow(c *workflow.RequestClass, body string) *item.RequestAct {
	if !c.DeclaresAct() {
		return nil
	}
	input, _ := item.ActInput(body)
	return &item.RequestAct{Script: ".satelle/" + filepath.ToSlash(c.Act.Script), Params: item.DeclaredActParams(input, c.Act.Params)}
}

func actRuns(c *workflow.RequestClass, option string) bool {
	return c.DeclaresAct() && option != item.RejectAll
}

func (k *Kernel) RunAct(r item.Request, c *workflow.RequestClass, option, text string) (*item.ActOutcome, error) {
	if !actRuns(c, option) {
		return nil, nil
	}
	if err := actInputError(r.Class, c, r.Body); err != nil {
		return nil, staleActInput(r, err)
	}
	real, err := actScriptError(k.Root, c)
	if err != nil {
		return nil, fmt.Errorf("%w; nothing was run or answered", err)
	}
	input, _ := item.ActInput(r.Body)
	stdin, err := json.Marshal(actInput{Request: r.ID, Item: r.Item, Class: r.Class, Option: option, Text: text, Params: item.DeclaredActParams(input, c.Act.Params)})
	if err != nil {
		return nil, err
	}
	identity, result, err := runAct(filepath.Dir(k.Root), real, c.Act.Script, stdin)
	if err != nil {
		return nil, err
	}
	return &item.ActOutcome{Identity: identity, Result: result, Version: r.BodyVersion}, nil
}

func runAct(dir, real, script string, stdin []byte) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), actTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, real)
	cmd.Dir = dir
	cmd.Env = ledgerstore.Withhold(os.Environ(), []string{hosted.SessionTokenEnv, provider.EnvNodeToken})
	cmd.Stdin = bytes.NewReader(stdin)
	procgroup.Set(cmd)
	cmd.Cancel = func() error { return procgroup.Kill(cmd) }
	cmd.WaitDelay = 2 * time.Second
	out := &ledgerstore.Tail{Max: actOutputMax}
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", "", fmt.Errorf("act %s timed out after %v; nothing was answered%s", script, actTimeout, actShown(out))
	}
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		return "", "", fmt.Errorf("act %s exited %d; nothing was answered%s", script, exit.ExitCode(), actShown(out))
	case err != nil:
		return "", "", fmt.Errorf("act %s could not run: %v; nothing was answered", script, err)
	}
	identity, err := actLine(out.Bytes(), "identity")
	if err != nil {
		return "", "", fmt.Errorf("act %s exited 0 but %v; nothing was answered%s", script, err, actShown(out))
	}
	result, err := actLine(out.Bytes(), "result")
	if err != nil {
		return "", "", fmt.Errorf("act %s exited 0 but %v; nothing was answered%s", script, err, actShown(out))
	}
	return identity, result, nil
}

func actLine(out []byte, name string) (string, error) {
	for line := range strings.Lines(string(out)) {
		v, ok := strings.CutPrefix(line, name+":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch {
		case v == "":
			return "", fmt.Errorf("its %s line is empty", name)
		case !utf8.ValidString(v) || strings.ContainsFunc(v, unicode.IsControl):
			return "", fmt.Errorf("act printed a control character in its %s line", name)
		case utf8.RuneCountInString(v) > actLineMax:
			return "", fmt.Errorf("its %s line is longer than %d characters", name, actLineMax)
		}
		return v, nil
	}
	return "", fmt.Errorf("it printed no %s: line", name)
}

func actShown(out *ledgerstore.Tail) string {
	b := bytes.TrimRight(out.Bytes(), " \t\r\n")
	cut := out.Total() > len(out.Bytes())
	if len(b) > actShownMax {
		b, cut = b[len(b)-actShownMax:], true
		for len(b) > 0 && !utf8.RuneStart(b[0]) {
			b = b[1:]
		}
	}
	if len(b) == 0 {
		return " (it printed nothing)"
	}
	if cut {
		return ":\n…" + string(b)
	}
	return ":\n" + string(b)
}

func checkAct(r item.Request, c *workflow.RequestClass, option string, act *item.ActOutcome) error {
	runs := actRuns(c, option)
	switch {
	case !runs && act != nil:
		return fmt.Errorf("request %s: an act outcome is recorded only under a class that declares act, on an answer other than %s", r.ID, item.RejectAll)
	case !runs:
		return nil
	case act == nil:
		return fmt.Errorf("request class %s declares act; its answer runs the act (satelle request answer)", r.Class)
	case act.Version != r.BodyVersion:
		return fmt.Errorf("the act ran against body version %d; request %s was amended since", act.Version, r.ID)
	}
	if err := actInputError(r.Class, c, r.Body); err != nil {
		return staleActInput(r, err)
	}
	return nil
}
