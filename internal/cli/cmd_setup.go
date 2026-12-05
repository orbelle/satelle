package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/setuplist"
)

func setupCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Make this machine ready for a satelle.dev workspace from its setup checklist",
	}
	cmd.AddCommand(setupCheckCmd())
	return cmd
}

func setupCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check [<file>]",
		Short: "Check this machine against a satelle.dev workspace's setup checklist, one PASS or FAIL line each",
		Long: `check reads a satelle.dev workspace setup checklist and checks this machine
against it, one PASS or FAIL line per check. With no file it reads the
factory checkout's .satelle/` + kernel.WorkspaceSetupFile + `; satelle validate fails
on that tracked file when its front matter has a problem, naming the file and
the field.

The checklist opens with TOML front matter between +++ lines; the Markdown
after the closing +++ is the human checklist, which satelle does not read:

  +++
  type = "` + setuplist.Type + `"
  workspace = "<satelle.dev workspace>"

  [factory]
  name = "<factory>"
  origin = "<factory origin URL>"
  base = "main"

  [[repos]]
  name = "<repository the factory registers>"
  origin = "<its origin URL>"
  base = "main"

  [[tools]]
  name = "<tool>"
  why = "<what it is for>"
  check = "<shell command that exits 0 when the tool is present>"
  +++

type and factory (name and origin) are required; each [[repos]] entry needs a
name and an origin, and each [[tools]] entry a unique name and a check. base,
why and workspace are optional, and any other key is refused. Front matter
that does not parse or has such a problem is refused naming the field before
any check runs.

In order it prints:
  - each tool: its check runs as a shell command (or a #! script) in the
    factory checkout, PASS on exit 0, otherwise FAIL with the exit code and
    the check's output indented below;
  - each repository: PASS when .satelle/repos.toml registers it with the same
    origin and this machine's repos.local.toml maps it to a checkout whose
    origin matches, otherwise FAIL naming its origin and what is wrong (not
    registered, another origin in repos.toml, not mapped, missing, another
    origin in the checkout);
  - once every line so far passes, satelle doctor's agents probe and nothing
    else of doctor: PASS per binding that answers, FAIL naming each that is
    missing or does not answer, SKIP for a binding placed off this machine.
    An answering binding's active judge-quota skip is cleared, as doctor does.
    When a line fails the probe is not started.

It ends with "<n> passed, <m> failed" and exits non-zero when any line fails.
It reads only the local file; it writes nothing but the judge-quota clear.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := loadDoctorInput("")
			if err != nil {
				return err
			}
			path := ""
			if len(args) == 1 {
				path = args[0]
			} else if in.inRepo {
				path = filepath.Join(in.r.DataDir, kernel.WorkspaceSetupFile)
			} else {
				return fmt.Errorf("no checklist given and no .satelle here: pass the checklist file")
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			list, err := setuplist.Parse(data)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			if failed := runSetupCheck(cmd.Context(), cmd.OutOrStdout(), path, list, in); failed > 0 {
				return &exitError{code: ExitError, msg: fmt.Sprintf("%d line(s) failed", failed), quiet: true}
			}
			return nil
		},
	}
}

type setupTally struct {
	out            io.Writer
	passed, failed int
}

func (t *setupTally) pass(format string, args ...any) {
	t.passed++
	fmt.Fprintf(t.out, "PASS "+format+"\n", args...)
}

func (t *setupTally) fail(format string, args ...any) {
	t.failed++
	fmt.Fprintf(t.out, "FAIL "+format+"\n", args...)
}

func (t *setupTally) indent(text string) {
	for _, l := range strings.Split(text, "\n") {
		if strings.TrimSpace(l) != "" {
			fmt.Fprintln(t.out, "    "+l)
		}
	}
}

func runSetupCheck(ctx context.Context, out io.Writer, path string, list setuplist.Checklist, in *doctorInput) (failed int) {
	if ctx == nil {
		ctx = context.Background()
	}
	t := &setupTally{out: out}
	head := "checklist " + show(path) + " (factory " + showOrigin(list.Factory.Origin)
	if list.Workspace != "" {
		head += ", satelle.dev workspace " + show(list.Workspace)
	}
	fmt.Fprintln(out, head+")")
	setupTools(ctx, t, list.Tools, in)
	setupRepos(t, list.Repos, in)
	if t.failed > 0 {
		fmt.Fprintf(out, "agents probe not run: %d line(s) failed\n", t.failed)
	} else {
		setupAgents(ctx, t, in)
	}
	fmt.Fprintf(out, "%d passed, %d failed\n", t.passed, t.failed)
	return t.failed
}

func setupTools(ctx context.Context, t *setupTally, tools []setuplist.Tool, in *doctorInput) {
	dir := ""
	if in.inRepo {
		dir = in.r.Tree
	}
	for _, tool := range tools {
		code, output, err := gate.RunCheckCode(ctx, tool.Check, dir, gate.CheckEnv{}, doctorCheckTimeout)
		switch {
		case err != nil:
			t.fail("tool %s: could not run: %v", show(tool.Name), err)
			t.indent(output)
		case code == 0:
			t.pass("tool %s", show(tool.Name))
		default:
			t.fail("tool %s (exit %d)", show(tool.Name), code)
			if strings.TrimSpace(output) == "" {
				t.indent("(printed nothing)")
			}
			t.indent(output)
		}
	}
}

func setupRepos(t *setupTally, repos []setuplist.Repo, in *doctorInput) {
	if len(repos) == 0 {
		return
	}
	if !in.inRepo {
		for _, r := range repos {
			t.fail("repo %s (%s): not run from a factory checkout (no .satelle here)", r.Name, showOrigin(r.Origin))
		}
		return
	}
	reg, err := reporeg.Load(in.r.DataDir)
	for _, r := range repos {
		origin := showOrigin(r.Origin)
		if err != nil {
			t.fail("repo %s (%s): %v", r.Name, origin, err)
			continue
		}
		e, ok := reg.Tracked[r.Name]
		if !ok {
			t.fail("repo %s (%s): .satelle/%s does not register it", r.Name, origin, kernel.ReposFile)
			continue
		}
		if !sameOrigin(r.Origin, e.URL) {
			t.fail("repo %s (%s): .satelle/%s registers it with origin %s", r.Name, origin, kernel.ReposFile, showOrigin(e.URL))
			continue
		}
		co := checkoutOf(reg, r.Name, in.r.gitEnv)
		if co.state == repoOK {
			t.pass("repo %s (%s) at %s", r.Name, origin, show(co.path))
			continue
		}
		t.fail("repo %s (%s): %s", r.Name, origin, checkoutProblem(reg, r.Name, co))
	}
}

func sameOrigin(a, b string) bool {
	na, errA := reporeg.NormaliseOrigin(a)
	nb, errB := reporeg.NormaliseOrigin(b)
	if errA != nil || errB != nil {
		return a == b
	}
	return na == nb
}

func setupAgents(ctx context.Context, t *setupTally, in *doctorInput) {
	switch {
	case !in.inRepo:
		t.fail("agents: not run from a factory checkout, so there are no agent bindings to probe")
		return
	case in.cfgErr != nil || in.cfg == nil:
		t.fail("agents: the configuration does not load (satelle validate): %v", in.cfgErr)
		return
	}
	missing, resolved, placed := resolveBindings(in)
	if len(missing)+len(resolved)+len(placed) == 0 {
		t.pass("agents: no workflow uses an agent binding")
		return
	}
	for _, p := range placed {
		fmt.Fprintf(t.out, "SKIP agent %s: placed %s, not dispatched on this machine\n", p.name, show(p.placement))
	}
	for _, m := range missing {
		t.fail("agent %s: %s", m.name, missingIssue(m).Problem)
	}
	for _, o := range probeResolved(ctx, in, resolved) {
		if !o.ok {
			t.fail("agent %s: %s", o.ub.name, o.issue.Problem)
			continue
		}
		t.pass("agent %s (%s, answered in %s)", o.ub.name, o.ub.b.Command, o.took.Round(100*time.Millisecond))
		for _, n := range o.notes[:len(o.notes)-1] {
			t.indent(n)
		}
	}
}
