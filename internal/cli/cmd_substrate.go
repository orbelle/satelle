package cli

import (
	"fmt"
	"io"
	"maps"
	"path"
	"slices"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

func substrateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "substrate <command>",
		Short: "Measure the substrate: the size of each skill and principle and the bytes gates and session start load",
	}
	cmd.AddCommand(substrateReportCmd())
	return cmd
}

func substrateReportCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "report",
		Short: "Print the size of each skill and principle, the files each gate loads and the bytes session start prints; writes nothing",
		Long: `Print, without writing anything:
- each skill and principle, shared and in parts, with its size in bytes
  (a directory skill counts every file in its directory);
- each part skill or principle with the same name as a shared one, marked
  identical (removable) or drifted with the lines added and removed against
  the shared copy;
- each skill and principle that no workflow gate, performer, queue
  trigger's workflow, doctor check, [hook] inject entry, request class
  [assess] or [review] gate, pack or shipped file reaches, directly or through a skill or principle that names it by
  path or [[link]]; a shared workflow's names count for each part's
  override of that name;
- every workflow and, for each gate, the files satelle gives its judge or
  check (the gate skill, its trigger skill, constitution.md for a judge),
  resolved part first then shared, with their total;
- for each harness in use, the bytes the session-start hook prints for the
  calling session (--session or $SATELLE_SESSION), with
  .satelle/harness.toml [<harness>] context_limit_bytes when it is set.`,
		Args: cobra.NoArgs,
	}
	asJSON := jsonFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		v, err := resolveTarget("", true)
		if err != nil {
			return err
		}
		r := v.control
		if m := kernel.LegacyMarkers(r.DataDir); len(m) > 0 {
			return fmt.Errorf("%s", needsUpgradeLine(r.Tree, m))
		}
		cfg, err := kernel.LoadConfig(r.DataDir)
		if err != nil {
			return fmt.Errorf("%w\nrun `satelle validate`: the report measures a configuration that loads", err)
		}
		rep, err := buildSubstrateReport(v, cfg)
		if err != nil {
			return err
		}
		if *asJSON {
			return writeJSON(cmd.OutOrStdout(), rep)
		}
		printSubstrateReport(cmd.OutOrStdout(), rep)
		return nil
	}
	return cmd
}

type substrateReport struct {
	Skills       []kernel.SubstrateFile `json:"skills"`
	Principles   []kernel.SubstrateFile `json:"principles"`
	Unreferenced []kernel.SubstrateFile `json:"unreferenced"`
	Workflows    []workflowLoad         `json:"workflows"`
	SessionStart sessionStartLoad       `json:"session_start"`
}

type workflowLoad struct {
	Name  string            `json:"name"`
	Part  string            `json:"part,omitempty"`
	Gates []kernel.GateLoad `json:"gates"`
}

type sessionStartLoad struct {
	Session   string        `json:"session,omitempty"`
	Harnesses []harnessLoad `json:"harnesses"`
}

type harnessLoad struct {
	Harness     string `json:"harness"`
	Bytes       int    `json:"bytes"`
	Indexed     bool   `json:"indexed"`
	InlineBytes int    `json:"inline_bytes,omitempty"`
	LimitBytes  int    `json:"limit_bytes,omitempty"`
	LimitKey    string `json:"limit_key,omitempty"`
}

func buildSubstrateReport(v targetView, cfg *kernel.Config) (substrateReport, error) {
	rep := substrateReport{Skills: []kernel.SubstrateFile{}, Principles: []kernel.SubstrateFile{}, Unreferenced: []kernel.SubstrateFile{}, Workflows: []workflowLoad{}}
	sizes, err := cfg.SubstrateSizes()
	if err != nil {
		return rep, err
	}
	if err := cfg.SubstrateShadows(sizes); err != nil {
		return rep, err
	}
	rep.Unreferenced = cfg.UnreferencedSubstrate(sizes)
	for _, s := range sizes {
		if s.Kind == kernel.SubstrateSkill {
			rep.Skills = append(rep.Skills, s)
		} else {
			rep.Principles = append(rep.Principles, s)
		}
	}
	gates := map[string][]kernel.GateLoad{}
	for _, g := range cfg.GateLoads() {
		gates[g.Workflow] = append(gates[g.Workflow], g)
	}
	for _, n := range slices.Sorted(maps.Keys(cfg.Workflows)) {
		w := workflowLoad{Name: n, Part: cfg.Workflows[n].Part, Gates: gates[n]}
		if w.Gates == nil {
			w.Gates = []kernel.GateLoad{}
		}
		rep.Workflows = append(rep.Workflows, w)
	}
	rep.SessionStart = sessionStartReport(v, cfg)
	return rep, nil
}

func sessionStartReport(v targetView, cfg *kernel.Config) sessionStartLoad {
	r := v.control
	session := sessionFromEnv()
	res := cfg.Resolver()
	items, readErr := readItemsAt(r.Runtime, res)
	src := &sessionSource{
		Session: session, Dir: v.Tree, Settings: cfg.Settings, Harness: cfg.Harness, NoDoctor: v.mapped(),
		Seats: func(s string) []seatView {
			if readErr != nil {
				return nil
			}
			seats, _ := boundSeats(items, res, s)
			return seats
		},
	}
	if session != "" {
		if readErr != nil {
			src.Inject, src.InjectNote = []string{}, noInjectNote("this session's seats cannot be read: "+reporeg.Literal(readErr.Error()))
		} else {
			_, seated := boundSeats(items, res, session)
			src.Inject, src.InjectBodies, src.InjectNote = seatedInjectOf(seated, cfg.InjectFor, r)
		}
	}
	out := sessionStartLoad{Session: session, Harnesses: []harnessLoad{}}
	for _, h := range harnessesInUse(v.Tree, cfg.Agents) {
		text, notice, idx := sessionStartText(v, src, h, true)
		l := harnessLoad{Harness: h, Bytes: emittedBytes(h, text, notice)}
		if idx != nil {
			l.Indexed, l.InlineBytes = true, idx.InlineBytes
		}
		if lim := cfg.Harness[h].ContextLimitBytes; lim > 0 {
			l.LimitBytes, l.LimitKey = lim, contextLimitKey(h)
		}
		out.Harnesses = append(out.Harnesses, l)
	}
	return out
}

func contextLimitKey(harness string) string {
	return fmt.Sprintf("%s [%s] context_limit_bytes", path.Join(".satelle", kernel.HarnessFile), harness)
}

func scopeLabel(part string) string {
	if part == "" {
		return "shared"
	}
	return "part " + part
}

func printSubstrateFiles(w io.Writer, title string, files []kernel.SubstrateFile) {
	fmt.Fprintln(w, title)
	var total int64
	for _, f := range files {
		line := fmt.Sprintf("  %d  %s (%s)", f.Bytes, f.Path, scopeLabel(f.Part))
		if f.Dir {
			line += fmt.Sprintf(" (%d files)", f.Files)
		}
		line += shadowSuffix(f.Shadow)
		fmt.Fprintln(w, line)
		total += f.Bytes
	}
	fmt.Fprintf(w, "  total %d bytes in %d %s\n", total, len(files), title)
}

func printUnreferenced(w io.Writer, files []kernel.SubstrateFile) {
	fmt.Fprintln(w, "unreferenced")
	var total int64
	for _, f := range files {
		fmt.Fprintf(w, "  %d  %s (%s) %s\n", f.Bytes, f.Path, scopeLabel(f.Part), f.Kind)
		total += f.Bytes
	}
	fmt.Fprintf(w, "  total %d bytes in %d unreferenced\n", total, len(files))
}

func shadowSuffix(s *kernel.SubstrateShadow) string {
	switch {
	case s == nil:
		return ""
	case s.Mark == kernel.ShadowIdentical:
		return fmt.Sprintf(" identical to %s (removable)", s.Shared)
	default:
		return fmt.Sprintf(" drifted from %s (+%d -%d lines)", s.Shared, s.Added, s.Removed)
	}
}

func printSubstrateReport(w io.Writer, rep substrateReport) {
	printSubstrateFiles(w, "skills", rep.Skills)
	fmt.Fprintln(w)
	printSubstrateFiles(w, "principles", rep.Principles)
	fmt.Fprintln(w)
	printUnreferenced(w, rep.Unreferenced)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "workflows")
	for _, wl := range rep.Workflows {
		fmt.Fprintf(w, "  workflow %s (%s)\n", wl.Name, scopeLabel(wl.Part))
		for _, g := range wl.Gates {
			if g.Kind == "" {
				fmt.Fprintf(w, "    gate %s: %s\n", g.Gate, g.Problem)
				continue
			}
			fmt.Fprintf(w, "    gate %s %s %d bytes\n", g.Gate, g.Kind, g.Bytes)
			for _, f := range g.Files {
				fmt.Fprintf(w, "      %s %d %s (%s)\n", f.Role, f.Bytes, f.Path, f.From)
			}
			if g.Problem != "" {
				fmt.Fprintf(w, "      problem: %s\n", g.Problem)
			}
		}
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "session start")
	session := rep.SessionStart.Session
	if session == "" {
		session = "unknown"
	}
	fmt.Fprintf(w, "  session %s\n", session)
	for _, h := range rep.SessionStart.Harnesses {
		line := fmt.Sprintf("  %s: %d bytes", h.Harness, h.Bytes)
		if h.Indexed {
			line += fmt.Sprintf(" as an index; %d bytes inline", h.InlineBytes)
		}
		fmt.Fprintln(w, line)
		if h.LimitKey != "" {
			fmt.Fprintf(w, "    limit %d bytes (%s)\n", h.LimitBytes, h.LimitKey)
		}
	}
}
