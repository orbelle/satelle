package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/buildinfo"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/judgequota"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/seatlife"
	"github.com/bobmcallan/satelle/internal/substrate"
	"github.com/bobmcallan/satelle/internal/syncstate"
	"github.com/bobmcallan/satelle/internal/workflow"
)

const (
	doctorHookBudget   = 2 * time.Second
	doctorCheckTimeout = 2 * time.Minute
	doctorProbeTimeout = 2 * time.Second
)

var agentProbeTimeout = 90 * time.Second

type doctorIssue struct {
	Check    string   `json:"check"`
	Problem  string   `json:"problem"`
	Fix      string   `json:"fix"`
	Resolve  string   `json:"resolve,omitempty"`
	Kind     string   `json:"kind"`
	Repos    []string `json:"repos"`
	item     string
	session  string
	path     string
	workflow string
	skew     bool
}

const (
	resolveInstallService = "install-service"
	resolveRestartService = "restart-service"
	resolveReleaseSeat    = "release-seat"
	resolveAsk            = "ask"
	resolveFixItem        = "fix-item"
	resolveRemoveProject  = "remove-project"
	resolveAgentSetup     = "agent-setup"
	resolveOwnerState     = "owner-state"
	resolveReselect       = "reselect"
	resolveSupervisor     = "supervisor"
)

func unattended(is doctorIssue) bool {
	return is.Resolve == resolveReleaseSeat || (is.Resolve == resolveRestartService && is.skew)
}

func (is doctorIssue) key() string {
	if is.item != "" {
		return is.item + " " + is.session
	}
	return is.Problem
}

type doctorReport struct {
	Issues    []doctorIssue `json:"issues"`
	Unchecked []string      `json:"unchecked"`
	Notes     []string      `json:"notes"`
}

type doctorInput struct {
	inRepo  bool
	r       repo
	cfg     *kernel.Config
	cfgErr  error
	harness string
	legacy  []string
	target  string

	sessionStart bool
	noProbe      bool
}

type doctorCheck struct {
	name string
	run  func(ctx context.Context, in *doctorInput) ([]doctorIssue, []string)
}

func loadDoctorInput(dir string) (*doctorInput, error) {
	in, err := doctorInputFor(findRepo(dir))
	if err != nil || in.inRepo {
		return in, err
	}
	if v, terr := resolveTarget(dir, true); terr == nil && v.mapped() {
		in.target = fmt.Sprintf("%s is target %s of the control repository %s; its repository checks run there: satelle -C %s doctor",
			show(v.Tree), show(v.Target), show(v.control.Tree), show(v.control.Tree))
	}
	return in, nil
}

func doctorInputFor(r repo, err error) (*doctorInput, error) {
	if errors.Is(err, config.ErrNodeHint) {
		return nil, err
	}
	if err != nil {
		return &doctorInput{}, nil
	}
	if m := kernel.LegacyMarkers(r.DataDir); len(m) > 0 {
		return &doctorInput{inRepo: true, r: r, legacy: m, cfgErr: errors.New(needsUpgradeLine(r.Tree, m)), harness: hook.Caller()}, nil
	}
	cfg, cerr := kernel.LoadConfig(r.DataDir)
	return &doctorInput{inRepo: true, r: r, cfg: cfg, cfgErr: cerr, harness: hook.Caller()}, nil
}

func doctorChecks(in *doctorInput) []doctorCheck {
	checks := []doctorCheck{{"versions", checkVersions}, {"upgrade", checkUpgrade}, {checkProjectsName, checkProjects}, {checkHerdrName, checkHerdr}}
	if !in.inRepo || len(in.legacy) > 0 {
		return append(checks, doctorCheck{"sync", checkSyncTimerOnly})
	}
	checks = append(checks,
		doctorCheck{"config", checkConfig},
		doctorCheck{checkUnknownKeysName, checkUnknownKeys},
		doctorCheck{substrate.Field, checkSubstrate},
		doctorCheck{substrate.VolatileField, checkVolatile},
		doctorCheck{"init", checkInit},
		doctorCheck{"agents", checkAgents},
		doctorCheck{checkReposName, checkRepos},
		doctorCheck{checkOriginPinName, checkOriginPin},
		doctorCheck{checkHarnessName, checkHarness},
	)
	if !in.sessionStart {
		checks = append(checks, doctorCheck{substrate.RelativeField, checkRelativeReads}, doctorCheck{checkContextName, checkContext}, doctorCheck{checkSubstrateBudgetName, checkSubstrateBudget})
	}
	checks = append(checks,
		doctorCheck{"sync", checkSync},
		doctorCheck{"seats", checkSeats},
		doctorCheck{"moved", checkMoved},
	)
	if in.cfg != nil {
		for _, c := range in.cfg.Doctor.Checks {
			c := c
			checks = append(checks, doctorCheck{"check:" + c.Skill, func(ctx context.Context, in *doctorInput) ([]doctorIssue, []string) {
				return runConfiguredCheck(ctx, in, c)
			}})
		}
		for _, o := range in.cfg.Doctor.Open {
			o := o
			checks = append(checks, doctorCheck{"open:" + o.Name, func(ctx context.Context, in *doctorInput) ([]doctorIssue, []string) {
				return openItems(in, o)
			}})
		}
	}
	return checks
}

var errUnchecked = errors.New("not checked within the budget")

func runDoctor(ctx context.Context, in *doctorInput) doctorReport {
	checks := doctorChecks(in)
	type result struct {
		issues []doctorIssue
		notes  []string
		done   bool
	}
	results := make([]result, len(checks))
	var wg sync.WaitGroup
	var mu sync.Mutex
	for i, c := range checks {
		wg.Add(1)
		go func(i int, c doctorCheck) {
			defer wg.Done()
			issues, notes := c.run(ctx, in)
			mu.Lock()
			defer mu.Unlock()
			if ctx.Err() != nil && len(issues) == 1 && issues[0].Problem == errUnchecked.Error() {
				return
			}
			results[i] = result{issues: issues, notes: notes, done: true}
		}(i, c)
	}
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-ctx.Done():
		select {
		case <-finished:
		case <-time.After(250 * time.Millisecond):
		}
	}
	mu.Lock()
	defer mu.Unlock()
	rep := doctorReport{Issues: []doctorIssue{}, Unchecked: []string{}, Notes: []string{}}
	for i, c := range checks {
		if !results[i].done {
			rep.Unchecked = append(rep.Unchecked, c.name)
			continue
		}
		for _, is := range results[i].issues {
			if is.Repos == nil {
				is.Repos = []string{}
			}
			rep.Issues = append(rep.Issues, is)
		}
		rep.Notes = append(rep.Notes, results[i].notes...)
	}
	if in.target != "" {
		rep.Notes = append(rep.Notes, in.target)
	}
	return rep
}

func checkUpgrade(_ context.Context, in *doctorInput) ([]doctorIssue, []string) {
	var issues []doctorIssue
	var notes []string
	here := ""
	if in.inRepo {
		here = filepath.Dir(in.r.DataDir)
	}
	if len(in.legacy) > 0 {
		issues = append(issues, doctorIssue{Kind: kindUpgradePre10, Check: "upgrade", Problem: needsUpgradeLine(in.r.Tree, in.legacy), Fix: kernel.UpgradeCommand})
	}
	for _, p := range registeredLegacy() {
		if p.Root != here {
			notes = append(notes, "upgrade: "+needsUpgradeLine(p.Path, p.Markers))
		}
	}
	return issues, notes
}

func checkConfig(_ context.Context, in *doctorInput) ([]doctorIssue, []string) {
	var out []doctorIssue
	for _, err := range kernel.Validate(in.r.DataDir) {
		for _, line := range strings.Split(err.Error(), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				if local := machineFile(line); local != "" {
					fix := "edit .satelle/" + local + " (this machine's file)"
					if shared := reporeg.LocalFilePath(in.r.DataDir); local == kernel.ReposLocalFile && shared != filepath.Join(in.r.DataDir, kernel.ReposLocalFile) {
						fix = "edit " + show(shared) + " (this machine's file, shared by every worktree)"
					}
					out = append(out, doctorIssue{Kind: kindConfigMachineFileInvalid, Check: "config", Problem: line, Fix: fix})
					continue
				}
				out = append(out, doctorIssue{Kind: kindConfigInvalid, Check: "config", Problem: line, Fix: "satelle validate", Resolve: resolveFixItem})
			}
		}
	}
	return out, nil
}

func machineFile(line string) string {
	for _, f := range []string{kernel.AgentsLocalFile, kernel.ReposLocalFile} {
		if strings.HasPrefix(line, f+": ") {
			return f
		}
	}
	return ""
}

const (
	checkUnknownKeysName = "unknown-keys"
	unknownKeyFix        = "satelle does not read this key: ask what it is for, then remove it if mistyped or keep it if intentional"
)

func checkUnknownKeys(_ context.Context, in *doctorInput) ([]doctorIssue, []string) {
	if in.cfg == nil || len(in.cfg.UnknownKeys) == 0 {
		return nil, nil
	}
	out := make([]doctorIssue, 0, len(in.cfg.UnknownKeys))
	for _, u := range in.cfg.UnknownKeys {
		out = append(out, doctorIssue{Kind: kindUnknownKeysKey,
			Check:   checkUnknownKeysName,
			Problem: u.String(),
			Fix:     unknownKeyFix,
		})
	}
	return out, nil
}

func checkAgents(ctx context.Context, in *doctorInput) ([]doctorIssue, []string) {
	out, notes := checkBindings(ctx, in)
	if in.cfg != nil {
		for _, o := range in.cfg.Overrides {
			eff := in.cfg.Agents[o.Name]
			var parts []string
			for _, f := range o.Fields {
				parts = append(parts, fmt.Sprintf("%s %s -> %s", f, bindingField(o.Tracked, f), bindingField(eff, f)))
			}
			notes = append(notes, fmt.Sprintf("agents: %s overridden by .satelle/%s: %s", o.Name, kernel.AgentsLocalFile, strings.Join(parts, ", ")))
		}
		notes = append(notes, quotaNotes(in.r.Runtime, in.cfg.Agents, time.Now())...)
	}
	return append(out, machineFileIssues(in, "agents", kernel.AgentsLocalFile, "a machine's overrides")...), notes
}

func quotaNotes(runtime string, cat agent.Catalog, now time.Time) []string {
	var notes []string
	for _, e := range judgequota.Load(judgequota.Path(runtime)) {
		b, ok := cat[e.Binding]
		if !ok || b.Fallback == "" || !now.Before(e.Until) {
			continue
		}
		notes = append(notes, fmt.Sprintf("agents: %s is skipped for %s until %s (refused %s); its gates go to fallback %s until then, and satelle tries %s again after",
			e.Binding, skipCause(e), e.Until.UTC().Format(time.RFC3339), e.RefusedAt.UTC().Format(time.RFC3339), b.Fallback, e.Binding))
	}
	return notes
}

func skipCause(e judgequota.Entry) string {
	if e.Cause == judgequota.CauseCapacity {
		return "capacity"
	}
	return "quota"
}

func clearNote(r usedBinding, e judgequota.Entry) string {
	note := fmt.Sprintf("agents: %s answered its probe, so doctor cleared its %s skip (until %s, refused %s) from judge-quota.json; its gates go to %s again",
		r.name, skipCause(e), e.Until.UTC().Format(time.RFC3339), e.RefusedAt.UTC().Format(time.RFC3339), r.name)
	if r.b.Fallback != "" {
		note += " instead of fallback " + r.b.Fallback
	}
	return note
}

type usedBinding struct {
	name string
	b    agent.Binding
	bin  string
	uses string
	err  error
}

type placedBinding struct{ name, placement string }

func (p placedBinding) note() string {
	return fmt.Sprintf("agents: %s is placed %s, not dispatched on this machine; not checked", p.name, p.placement)
}

func resolveBindings(in *doctorInput) (missing, resolved []usedBinding, placed []placedBinding) {
	uses := in.cfg.AgentUses()
	for _, name := range slices.Sorted(maps.Keys(uses)) {
		b, ok := in.cfg.Agents[name]
		if !ok || agent.IsSession(b) {
			continue
		}
		b.Name = name
		if p := b.Placement; p != "" && p != agent.PlaceLocal {
			placed = append(placed, placedBinding{name, p})
			continue
		}
		var parts []string
		for _, u := range uses[name] {
			parts = append(parts, u.String())
		}
		ub := usedBinding{name: name, b: b, bin: b.Command, uses: strings.Join(parts, "; ")}
		if f := strings.Fields(b.Command); len(f) > 0 {
			ub.bin = f[0]
		}
		if err := agent.Resolve(b, in.r.Tree); err != nil {
			ub.err = err
			missing = append(missing, ub)
			continue
		}
		resolved = append(resolved, ub)
	}
	return missing, resolved, placed
}

func missingIssue(m usedBinding) doctorIssue {
	return doctorIssue{Kind: kindAgentsBindingMissing, Check: "agents",
		Problem: fmt.Sprintf("binding %s (command %q) is missing on this machine: %v; used by %s", m.name, m.b.Command, m.err, m.uses),
		Fix:     fmt.Sprintf("install %s on this machine's PATH (or create the path it names), or set agents.%s.command in .satelle/%s to a command this machine has; then satelle doctor", m.bin, m.name, kernel.AgentsLocalFile),
		Resolve: resolveAgentSetup}
}

type bindingOutcome struct {
	ub    usedBinding
	ok    bool
	took  time.Duration
	issue doctorIssue
	notes []string
}

func probeResolved(ctx context.Context, in *doctorInput, resolved []usedBinding) []bindingOutcome {
	errs := make([]error, len(resolved))
	shellOK := make([]bool, len(resolved))
	took := make([]time.Duration, len(resolved))
	var wg sync.WaitGroup
	for i, r := range resolved {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := agent.Probe(ctx, r.b, agentProbeTimeout, in.cfg.Settings.Dispatch.TargetEnv)
			errs[i], took[i] = err, res.Duration
			if err != nil {
				_, serr := agent.ProbeShell(ctx, r.b, agentProbeTimeout)
				shellOK[i] = serr == nil
			}
		}()
	}
	wg.Wait()
	book := judgequota.Book{Path: judgequota.Path(in.r.Runtime)}
	out := make([]bindingOutcome, len(resolved))
	for i, r := range resolved {
		out[i] = bindingOutcome{ub: r, took: took[i]}
		if d, ok := agent.Diagnose(r.b, errs[i]); ok {
			out[i].issue = doctorIssue{Kind: kindAgentsBindingCommandPath, Check: "agents",
				Problem: fmt.Sprintf("binding %s (command %q) %s; used by %s", r.name, r.b.Command, d.Problem, r.uses),
				Fix:     d.Fix,
				Resolve: resolveAgentSetup}
			continue
		}
		if errs[i] != nil && shellOK[i] {
			via := ""
			if a, err := agent.AdapterFor(r.b); err == nil && len(a.Confinement().AuthEnv) > 0 {
				via = " (" + strings.Join(a.Confinement().AuthEnv, ", ") + ")"
			}
			out[i].issue = doctorIssue{Kind: kindAgentsBindingDispatchEnv, Check: "agents",
				Problem: fmt.Sprintf("binding %s (command %q) answers in this shell but cannot sign in when dispatched: with a dispatch's allowlisted environment it fails: %v; used by %s", r.name, r.b.Command, errs[i], r.uses),
				Fix:     fmt.Sprintf("sign %s in through its harness's own sign-in variable%s, which a dispatch passes, or add a non-credential variable it needs to [dispatch] target_env in satelle.toml; then satelle doctor", r.bin, via),
				Resolve: resolveAgentSetup}
			continue
		}
		if errs[i] != nil {
			out[i].issue = doctorIssue{Kind: kindAgentsBindingNoAnswer, Check: "agents",
				Problem: fmt.Sprintf("binding %s (command %q) does not answer a probe: %v; used by %s", r.name, r.b.Command, errs[i], r.uses),
				Fix:     fmt.Sprintf("run %s once by hand on this machine to sign it in or see why it fails, or set agents.%s.command in .satelle/%s; then satelle doctor", r.bin, r.name, kernel.AgentsLocalFile),
				Resolve: resolveAgentSetup}
			continue
		}
		out[i].ok = true
		if e, ok := book.ClearActive(r.name); ok {
			out[i].notes = append(out[i].notes, clearNote(r, e))
		}
		out[i].notes = append(out[i].notes, fmt.Sprintf("agents: %s ok (%s, answered in %s)", r.name, r.b.Command, took[i].Round(100*time.Millisecond)))
	}
	return out
}

func checkBindings(ctx context.Context, in *doctorInput) ([]doctorIssue, []string) {
	if in.cfg == nil || in.cfgErr != nil {
		return nil, nil
	}
	var out []doctorIssue
	var notes []string
	missing, resolved, placed := resolveBindings(in)
	for _, p := range placed {
		notes = append(notes, p.note())
	}
	if in.sessionStart {
		if len(missing) > 0 {
			var named, fix []string
			for _, m := range missing {
				named = append(named, fmt.Sprintf("%s (%s)", m.name, m.bin))
				fix = append(fix, fmt.Sprintf("%s (%s)", m.bin, m.name))
			}
			out = append(out, doctorIssue{Kind: kindAgentsBindingsMissingSummary, Check: "agents",
				Problem: "agent binding(s) missing on this machine: " + strings.Join(named, ", ") + "; satelle doctor names the states and gates that use each",
				Fix:     "install " + strings.Join(fix, ", ") + " or set its command in .satelle/" + kernel.AgentsLocalFile,
				Resolve: resolveAgentSetup})
		}
		return out, notes
	}
	for _, m := range missing {
		out = append(out, missingIssue(m))
	}
	if in.noProbe {
		for _, r := range resolved {
			path, _ := exec.LookPath(r.bin)
			notes = append(notes, fmt.Sprintf("agents: %s resolves (%s); not probed (--no-probe)", r.name, path))
		}
		return out, notes
	}
	for _, o := range probeResolved(ctx, in, resolved) {
		if !o.ok {
			out = append(out, o.issue)
			continue
		}
		notes = append(notes, o.notes...)
	}
	return out, notes
}

func bindingField(b agent.Binding, field string) string {
	switch field {
	case "command":
		return fmt.Sprintf("%q", b.Command)
	case "model":
		return fmt.Sprintf("%q", b.Model)
	case "effort":
		return fmt.Sprintf("%q", b.Effort)
	case "tools":
		return "[" + strings.Join(b.Tools, " ") + "]"
	case "deny":
		return "[" + strings.Join(b.Deny, " ") + "]"
	case "placement":
		return fmt.Sprintf("%q", b.Placement)
	case "brief":
		return fmt.Sprintf("%q", b.Brief)
	}
	return ""
}

func checkSubstrate(_ context.Context, in *doctorInput) ([]doctorIssue, []string) {
	found, err := substrate.Check(in.r.DataDir, substrateTree(NewRootCmd()))
	if err != nil {
		return []doctorIssue{{Kind: kindSubstrateUnreadable, Check: substrate.Field, Problem: err.Error(), Fix: "satelle validate", Resolve: resolveFixItem}}, nil
	}
	var out []doctorIssue
	for _, f := range found {
		out = append(out, doctorIssue{Kind: kindSubstrateMissingSurface, Check: substrate.Field, Problem: f.String(),
			Fix: "edit that line to name what this binary has (satelle help, satelle <command> --help)", Resolve: resolveFixItem})
	}
	return out, nil
}

func checkRelativeReads(_ context.Context, in *doctorInput) ([]doctorIssue, []string) {
	found, err := substrate.RelativeReads(in.r.DataDir, kernel.RemoteFiles(in.r.DataDir))
	if err != nil {
		return nil, []string{substrate.RelativeField + ": " + err.Error()}
	}
	var notes []string
	for _, f := range found {
		notes = append(notes, substrate.RelativeField+": "+f.File+":"+strconv.Itoa(f.Line)+": "+f.Why)
	}
	return nil, notes
}

func checkVolatile(_ context.Context, in *doctorInput) ([]doctorIssue, []string) {
	if in.cfg == nil || len(in.cfg.Volatile.Problems()) > 0 {
		return nil, nil
	}
	found, err := in.cfg.VolatileFindings()
	if err != nil {
		return []doctorIssue{{Kind: kindVolatileUnreadable, Check: substrate.VolatileField, Problem: err.Error(), Fix: "satelle validate", Resolve: resolveFixItem}}, nil
	}
	fix := "reword the line so it stays true"
	if d := in.cfg.Volatile.Dated; d != "" {
		fix += ", or, if it is history, give it a date `dated` matches (" + d + ")"
	}
	if m := in.cfg.Volatile.Exempt; m != "" {
		fix += ", or mark it " + m
	}
	fix += "; patterns: .satelle/" + kernel.VolatileFile
	var out []doctorIssue
	for _, f := range found {
		fx := fix
		if u, ok := in.cfg.Volatile.UpstreamOf(f.File); ok {
			fx = "this file is owned by " + u.Owner + ": fix the line there and bring the fixed file here"
			if u.Fix != "" {
				fx += " (" + u.Fix + ")"
			}
			fx += "; do not edit it in place"
		}
		out = append(out, doctorIssue{Kind: kindVolatileLine, Check: substrate.VolatileField, Problem: f.String(), Fix: fx, Resolve: resolveFixItem})
	}
	return out, nil
}

func checkInit(_ context.Context, in *doctorInput) ([]doctorIssue, []string) {
	out, err := initIssues(in.r.DataDir)
	if err != nil {
		return []doctorIssue{{Kind: kindInitTemplateUnreadable, Check: "init", Problem: fmt.Sprintf("cannot read the init template: %v", err), Fix: "satelle update"}}, nil
	}
	return out, nil
}

const checkHarnessName = "harness"

func wireFix(h string) string { return "satelle agents install " + h }

func checkHarness(_ context.Context, in *doctorInput) ([]doctorIssue, []string) {
	tree := substrateTree(NewRootCmd())
	stale := staleHook(tree)
	var cat agent.Catalog
	optedOut := false
	if in.cfg != nil {
		cat = in.cfg.Agents
		optedOut = !in.cfg.Settings.Hook.Refreshes()
	}
	inUse := harnessesInUse(in.r.Tree, cat)
	var issues []doctorIssue
	var notes, unwired []string
	anyWired := false
	for _, w := range hook.WiringOf(in.r.Tree) {
		if w.Wired() {
			anyWired = true
		}
		if w.State == hook.WiringIgnored {
			notes = append(notes, fmt.Sprintf("%s: %s is installed, but %s hides %s from git, so a clone is not wired", checkHarnessName, w.Harness, w.Rule, w.File))
		}
		if slices.Contains(inUse, w.Harness) {
			problems := inUseHarnessProblems(in, w, tree, stale)
			if len(problems) == 0 {
				continue
			}
			suffix := ""
			if tracked, err := (gitfacts.Repo{Dir: in.r.Tree}).Tracks(w.File); err == nil && tracked {
				suffix += "; git tracks this file, so satelle update leaves it: reinstall and commit the change in this repo"
			}
			if optedOut {
				suffix += "; [hook] refresh = false, so satelle update leaves it"
			}
			for _, p := range problems {
				issues = append(issues, doctorIssue{Kind: kindHarnessHookStale, Check: checkHarnessName, Problem: p + suffix, Fix: wireFix(w.Harness)})
			}
			continue
		}
		switch {
		case w.Wired():
		case w.Harness == in.harness:
			issues = append(issues, doctorIssue{Kind: kindHarnessUnwired, Check: checkHarnessName, Problem: unwiredProblem(in, w), Fix: wireFix(w.Harness)})
		default:
			unwired = append(unwired, w.Harness)
		}
	}
	if in.harness == "" && !anyWired && len(inUse) == 0 {
		return []doctorIssue{{Kind: kindHarnessNoneWired, Check: checkHarnessName,
			Problem: fmt.Sprintf("no harness is wired (%s): no agent session here gets satelle's context or edit gate", strings.Join(hook.Harnesses, ", ")),
			Fix:     wireFix("<harness>")}}, notes
	}
	if len(unwired) > 0 {
		notes = append(notes, fmt.Sprintf("%s: not wired: %s (%s)", checkHarnessName, strings.Join(unwired, ", "), wireFix("<harness>")))
	}
	return issues, notes
}

func unwiredProblem(in *doctorInput, w hook.Wiring) string {
	what := "is absent"
	if w.Present {
		what = "holds no satelle hooks"
	}
	p := fmt.Sprintf("%s: %s %s", w.Harness, w.File, what)
	if w.Harness == in.harness {
		p += ", so this session has no satelle context or edit gate"
	}
	return p
}

func inUseHarnessProblems(in *doctorInput, w hook.Wiring, tree substrate.Tree, stale func(string) bool) []string {
	_, changed, err := hook.Pending(in.r.Tree, w.Harness, stale)
	switch {
	case errors.Is(err, hook.ErrNotOwned):
		return []string{fmt.Sprintf("%s: %s is not satelle's file, so %s sessions here get no satelle hooks", w.Harness, w.File, w.Harness)}
	case err != nil:
		return []string{fmt.Sprintf("%s: %v", w.Harness, err)}
	case !changed:
		return nil
	}
	var out []string
	cmds, _ := hook.Commands(in.r.Tree, w.Harness)
	for _, c := range cmds {
		if why, bad := staleCall(tree, c); bad {
			out = append(out, fmt.Sprintf("%s: %s runs `%s`, which this binary lacks (%s)", w.Harness, w.File, c, why))
		}
	}
	switch {
	case !w.Wired():
		out = append(out, unwiredProblem(in, w))
	case len(out) == 0:
		out = append(out, fmt.Sprintf("%s: %s's satelle hooks are not this binary's current set", w.Harness, w.File))
	}
	return out
}

func checkVersions(ctx context.Context, _ *doctorInput) ([]doctorIssue, []string) {
	gc, err := config.LoadGlobal()
	if err != nil {
		return []doctorIssue{{Kind: kindVersionsSettingsUnreadable, Check: "versions", Problem: err.Error(), Fix: "satelle settings"}}, nil
	}
	if gc.Service.External() {
		return externalVersions(ctx, gc), nil
	}
	unitBody, unitErr := os.ReadFile(daemonDefPath())
	path := ""
	if unitErr == nil {
		path = defDaemon(string(unitBody))
	}
	if path == "" {
		path = resolveDaemon("")
	}
	var out []doctorIssue
	if unitErr != nil {
		if _, err := os.Stat(path); err != nil {
			return nil, []string{"versions: no satelled " + defNoun + " or binary is installed on this machine (satelle service install)"}
		}
		out = append(out, doctorIssue{Kind: kindVersionsDaemonNotInstalled, Check: "versions", Problem: fmt.Sprintf("%s is not installed, so %s (%s) does not run", daemonDefName, buildinfo.DaemonName, path),
			Fix: "satelle service install", Resolve: resolveInstallService})
	}
	home := config.GlobalDir()
	installed := buildinfo.Lookup(home, path)
	if !buildinfo.Known(installed) {
		pctx, cancel := context.WithTimeout(ctx, doctorProbeTimeout)
		if line, err := buildinfo.Probe(pctx, path); err == nil {
			installed = line
		}
		cancel()
	}
	cli := doctorCLILine(home, path)
	running := ""
	if unitErr == nil {
		ep := fmt.Sprintf("http://127.0.0.1:%d/healthz", gc.Service.ResolvePort())
		r, ok := healthzBuild(ctx, ep)
		if !ok {
			out = append(out, doctorIssue{Kind: kindVersionsDaemonNotAnswering, Check: "versions", Problem: fmt.Sprintf("satelled is installed but not answering at %s", ep), Fix: "satelle service restart", Resolve: resolveRestartService})
		} else {
			running = r
		}
	}
	for _, m := range buildinfo.Drift(cli, running, installed, false) {
		res := ""
		skew := slices.Contains(m.Lines, "running")
		if skew {
			res = resolveRestartService
		}
		out = append(out, doctorIssue{Kind: kindVersionsSkew, Check: "versions", Problem: m.Text, Fix: m.Remedy, Resolve: res, skew: skew})
	}
	return out, nil
}

func externalVersions(ctx context.Context, gc config.GlobalConfig) []doctorIssue {
	path := resolveDaemon("")
	home := config.GlobalDir()
	installed, cli := "", ""
	if _, err := os.Stat(path); err == nil {
		installed = buildinfo.Lookup(home, path)
		if !buildinfo.Known(installed) {
			pctx, cancel := context.WithTimeout(ctx, doctorProbeTimeout)
			if line, err := buildinfo.Probe(pctx, path); err == nil {
				installed = line
			}
			cancel()
		}
		cli = doctorCLILine(home, path)
	}
	ep := fmt.Sprintf("http://127.0.0.1:%d/healthz", gc.Service.ResolvePort())
	running, ok := healthzBuild(ctx, ep)
	if !ok {
		return []doctorIssue{{Kind: kindVersionsSupervisedDaemonNotAnswering, Check: "versions", Problem: fmt.Sprintf("satelled is not answering at %s; its supervisor runs it ([service] supervisor = %q)", ep, config.SupervisorExternal),
			Fix: "start satelled through its supervisor", Resolve: resolveSupervisor}}
	}
	var out []doctorIssue
	for _, m := range buildinfo.Drift(cli, running, installed, true) {
		res := ""
		if slices.Contains(m.Lines, "running") {
			res = resolveSupervisor
		}
		out = append(out, doctorIssue{Kind: kindVersionsSupervisedSkew, Check: "versions", Problem: m.Text, Fix: m.Remedy, Resolve: res})
	}
	return out
}

func doctorCLILine(home, daemonPath string) string {
	cli := buildinfo.CLIBeside(daemonPath)
	if self, err := os.Executable(); err == nil {
		if a, b := canonicalFile(self), canonicalFile(cli); a != "" && a == b {
			return buildinfo.Resolve().String()
		}
	}
	return buildinfo.Lookup(home, cli)
}

func canonicalFile(p string) string {
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return ""
	}
	return r
}

func healthzBuild(ctx context.Context, ep string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, doctorProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
	if err != nil {
		return "", false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	var info buildinfo.Info
	if json.NewDecoder(resp.Body).Decode(&info) != nil || info.Version == "" {
		return "unknown (this satelled reports no build identity on /healthz)", true
	}
	return info.String(), true
}

func replicates(st syncstate.State, ok bool) bool {
	return ok && st.SyncStore != "" && st.SyncStore != syncstate.LocalStore
}

func checkSync(_ context.Context, in *doctorInput) ([]doctorIssue, []string) {
	gc, err := config.LoadGlobal()
	if err != nil {
		return []doctorIssue{{Kind: kindSyncSettingsUnreadable, Check: "sync", Problem: err.Error(), Fix: "satelle settings"}}, nil
	}
	if gc.Service.External() {
		return externalSync(in, time.Now())
	}
	st, ok, err := syncstate.Load(config.GlobalDir(), uiRepoRoot(in.r))
	if err != nil {
		return []doctorIssue{{Kind: kindSyncStatusUnreadable, Check: "sync", Problem: err.Error(), Fix: "satelle ledger status"}}, nil
	}
	if !replicates(st, ok) {
		return nil, nil
	}
	out, notes := syncPassReport(st, ok)
	timer, tnotes := timerIssues()
	out = append(out, timer...)
	return out, append(tnotes, notes...)
}

func externalSync(in *doctorInput, now time.Time) ([]doctorIssue, []string) {
	st, ok, err := syncstate.Load(config.GlobalDir(), uiRepoRoot(in.r))
	if err != nil {
		return []doctorIssue{{Kind: kindSyncStatusUnreadable, Check: "sync", Problem: err.Error(), Fix: "satelle ledger status"}}, nil
	}
	var last time.Time
	if ok {
		last = st.SyncLastAttempt
		if st.TimerPassAt.After(last) {
			last = st.TimerPassAt
		}
	}
	runs := fmt.Sprintf("its supervisor runs the sync ([service] supervisor = %q)", config.SupervisorExternal)
	var out []doctorIssue
	switch {
	case last.IsZero():
		out = append(out, doctorIssue{Kind: kindSyncNoPassRecorded, Check: "sync", Problem: "the sync is not running: no automatic sync pass is recorded for this project; " + runs,
			Fix: "start satelle ledger autosync through its supervisor", Resolve: resolveSupervisor})
	case now.Sub(last) > mirror.SyncFresh:
		out = append(out, doctorIssue{Kind: kindSyncStale, Check: "sync", Problem: fmt.Sprintf("the sync is not running: the last automatic sync pass was at %s, more than %s ago; %s",
			last.Local().Format("2006-01-02 15:04:05"), mirror.SyncFresh, runs),
			Fix: "start satelle ledger autosync through its supervisor", Resolve: resolveSupervisor})
	}
	if !replicates(st, ok) {
		return out, nil
	}
	passed, notes := syncPassReport(st, ok)
	return append(out, passed...), notes
}

func syncPassReport(st syncstate.State, ok bool) ([]doctorIssue, []string) {
	var out []doctorIssue
	if ok && st.SyncReason != "" {
		out = append(out, doctorIssue{Kind: kindSyncPassFailed, Check: "sync", Problem: "the last sync pass failed: " + st.SyncReason, Fix: "satelle ledger status"})
	}
	if ok {
		for _, f := range st.SyncForks {
			out = append(out, doctorIssue{Kind: kindSyncFork, Check: "sync", item: f.Item,
				Problem: fmt.Sprintf("%s (recorded by the sync pass at %s)", forkLine(f), st.SyncLastAttempt.Local().Format("2006-01-02 15:04:05")),
				Fix:     "satelle ledger adopt " + f.Item})
		}
	}
	var notes []string
	switch {
	case ok && st.TimerSkipped != "" && !st.TimerPassAt.IsZero():
		notes = append(notes, fmt.Sprintf("sync: last timer pass %s skipped: %s (follow pushes and pulls this project)",
			st.TimerPassAt.Local().Format("2006-01-02 15:04:05"), st.TimerSkipped))
	case ok && !st.SyncLastAttempt.IsZero():
		notes = append(notes, fmt.Sprintf("sync: last pass %s with %s: pushed %d item(s), pulled %d item(s), forked %d%s%s",
			st.SyncLastAttempt.Local().Format("2006-01-02 15:04:05"), st.SyncStore, st.SyncPushed, st.SyncPulled, len(st.SyncForked), forkedList(st.SyncForked), heldForks(st.SyncForks)))
	default:
		notes = append(notes, "sync: no automatic pass recorded for this repo yet")
	}
	return out, notes
}

func forkedList(f []string) string {
	if len(f) == 0 {
		return ""
	}
	return ": " + strings.Join(f, ", ")
}

func forkLine(f syncstate.Fork) string {
	past := "its local events past the fork are not in the store"
	if f.LocalPast > 0 {
		past = fmt.Sprintf("%d local event(s) past the fork are not in the store", f.LocalPast)
	}
	return fmt.Sprintf("%s diverged from the store at %d: %s; satelle ledger adopt %s sets them aside under forks/ and takes the store's chain", f.Item, f.Seq, past, f.Item)
}

func heldForks(forks []syncstate.Fork) string {
	var held []string
	for _, f := range forks {
		if f.Skipped > 0 {
			held = append(held, fmt.Sprintf("%s (%d pass(es))", f.Item, f.Skipped))
		}
	}
	if len(held) == 0 {
		return ""
	}
	return "; not pulled again while neither head changed: " + strings.Join(held, ", ")
}

func checkSyncTimerOnly(context.Context, *doctorInput) ([]doctorIssue, []string) {
	gc, err := config.LoadGlobal()
	if err != nil {
		return []doctorIssue{{Kind: kindSyncTimerSettingsUnreadable, Check: "sync", Problem: err.Error(), Fix: "satelle settings"}}, nil
	}
	if gc.Service.External() {
		return nil, nil
	}
	if _, err := os.Stat(daemonDefPath()); err != nil {
		return nil, nil
	}
	return timerIssues()
}

func timerIssues() ([]doctorIssue, []string) {
	if !serviceManaged {
		return nil, []string{"sync: satelle manages the sync timer only under systemd and launchd; run `satelle ledger autosync` yourself"}
	}
	if _, err := os.Stat(syncDefPath()); err != nil {
		return []doctorIssue{{Kind: kindSyncTimerNotInstalled, Check: "sync", Problem: syncDefName + " is not installed, so nothing replicates this repo's ledger on its own", Fix: "satelle service install", Resolve: resolveInstallService}}, nil
	}
	if s := syncTimerState(); !syncTimerLive(s) {
		return []doctorIssue{{Kind: kindSyncTimerInactive, Check: "sync", Problem: fmt.Sprintf("%s is %s", syncDefName, s), Fix: "satelle service install", Resolve: resolveInstallService}}, nil
	}
	return nil, nil
}

func checkSeats(_ context.Context, in *doctorInput) ([]doctorIssue, []string) {
	items, err := readItems(in)
	if err != nil {
		return []doctorIssue{{Kind: kindSeatsUnreadable, Check: "seats", Problem: err.Error(), Fix: "satelle ledger verify"}}, nil
	}
	home := config.GlobalDir()
	here, _ := config.ReadMachineID(home)
	var out []doctorIssue
	engaged := map[string]bool{}
	for _, e := range engagedHere(items, in.cfg.Resolver(), home, here) {
		engaged[e.Item] = true
	}
	var elsewhere, gone, unverified []string
	seen := 0
	for _, ri := range items {
		terminal := itemTerminal(ri.it, in.cfg.Resolver())
		for _, s := range ri.seats {
			seen++
			rec, ok := seatlife.Load(home, s.Session)
			st, ev := seatlife.Classify(here, s, rec, ok)
			switch st {
			case seatlife.Here:
			case seatlife.Elsewhere:
				elsewhere = append(elsewhere, fmt.Sprintf("%s %s %s", ri.it.ID, s.Session, ev))
			case seatlife.Gone:
				gone = append(gone, fmt.Sprintf("%s %s (%s)", ri.it.ID, s.Session, ev))
			default:
				unverified = append(unverified, fmt.Sprintf("%s %s (%s)", ri.it.ID, s.Session, ev))
			}
			why := ""
			switch {
			case st == seatlife.Gone:
				why = "session gone: " + string(ev)
			case terminal:
				why = fmt.Sprintf("its item is %s, a terminal state", ri.it.Status)
			case s.Machine == "" || s.Machine == here:
				if p, ok := strings.CutPrefix(s.Location, kernel.LocationLocal); ok {
					if _, err := os.Stat(p); err != nil {
						why = "its worktree " + p + " no longer exists"
					}
				}
			}
			if why == "" && s.Machine == here && ok && rec.Lapsed() {
				why = "session unverified: " + string(ev)
			}
			if why == "" {
				continue
			}
			res := resolveAsk
			if st == seatlife.Gone || terminal {
				res = resolveReleaseSeat
			}
			out = append(out, doctorIssue{Kind: kindSeatsOrphaned, Check: "seats",
				Problem: fmt.Sprintf("%s is seated by session %s at %s, but %s (item %s; machine: %s; session %s: %s (%s); bound %s)",
					ri.it.ID, s.Session, s.Location, why, ri.it.Status, seatMachine(s, here), s.Session, st, ev, seatBound(s)),
				Fix:     fmt.Sprintf("satelle %s release %s --session %s", ri.it.Kind, ri.it.ID, s.Session),
				Resolve: res, item: ri.it.ID, session: s.Session})
		}
	}
	if seen == 0 {
		return out, nil
	}
	note := fmt.Sprintf("seats: %d engaged here", len(engaged))
	for _, part := range []struct {
		name string
		list []string
	}{{"elsewhere", elsewhere}, {"gone", gone}, {"unverified", unverified}} {
		if len(part.list) > 0 {
			note += "; " + part.name + ": " + strings.Join(part.list, ", ")
		}
	}
	return out, []string{note}
}

func checkMoved(_ context.Context, in *doctorInput) ([]doctorIssue, []string) {
	items, err := readItems(in)
	if err != nil {
		return []doctorIssue{{Kind: kindMovedUnreadable, Check: "moved", Problem: err.Error(), Fix: "satelle ledger verify"}}, nil
	}
	var out []doctorIssue
	res := in.cfg.Resolver()
	for _, ri := range items {
		if ri.moved.Placed >= 0 {
			if name, land, err := res.Reselection(ri.it, ri.events); err == nil && name != ri.it.Workflow {
				out = append(out, doctorIssue{Kind: kindMovedReselect, Check: "moved",
					Problem: fmt.Sprintf("%s was migrated and placed by this client on workflow %s at %s, and has not moved since; the repo's rules now select workflow %s, where it lands at %s",
						ri.it.ID, ri.it.Workflow, ri.it.Status, name, land),
					Fix:     fmt.Sprintf("satelle %s set %s --reselect %s", ri.it.Kind, ri.it.ID, name),
					Resolve: resolveReselect, item: ri.it.ID, workflow: name})
				continue
			}
		}
		if !ri.moved.Unmoved() {
			continue
		}
		w, err := res.ItemWorkflow(ri.it)
		if err != nil {
			continue
		}
		if _, ok := w.States[ri.moved.State]; ok {
			continue
		}
		out = append(out, doctorIssue{Kind: kindMovedUnknownState, Check: "moved",
			Problem: fmt.Sprintf("%s was migrated with moved_state %q, which names no state of its workflow %s; this client placed it at the start state %s",
				ri.it.ID, ri.moved.State, ri.it.Workflow, ri.moved.PlacedTo),
			Fix:     fmt.Sprintf("satelle %s set %s --status <state>", ri.it.Kind, ri.it.ID),
			Resolve: resolveOwnerState, item: ri.it.ID})
	}
	return out, nil
}

func seatMachine(s item.Seat, here string) string {
	switch {
	case s.Machine == "":
		return "not recorded"
	case s.Machine == here:
		return "this machine"
	case s.Host != "":
		return fmt.Sprintf("%s (%s)", s.Host, s.Machine)
	}
	return s.Machine
}

func seatBound(s item.Seat) string {
	if s.BoundAt.IsZero() {
		return "at an unknown time"
	}
	return s.BoundAt.Local().Format("2006-01-02 15:04:05")
}

type readItem struct {
	it     item.Item
	seats  []item.Seat
	moved  item.Moved
	events []ledger.Event
}

type engagedSeat struct{ Item, Session, Location string }

func itemTerminal(it item.Item, res kernel.Resolver) bool {
	w, err := res.ItemWorkflow(it)
	return err == nil && w.IsTerminal(it.Status)
}

func engagedHere(items []readItem, res kernel.Resolver, home, here string) []engagedSeat {
	var out []engagedSeat
	for _, ri := range items {
		if itemTerminal(ri.it, res) {
			continue
		}
		for _, s := range ri.seats {
			rec, ok := seatlife.Load(home, s.Session)
			if st, _ := seatlife.Classify(here, s, rec, ok); st == seatlife.Here {
				out = append(out, engagedSeat{Item: ri.it.ID, Session: s.Session, Location: s.Location})
			}
		}
	}
	return out
}

func readItems(in *doctorInput) ([]readItem, error) {
	return readItemsAt(in.r.Runtime, in.cfg.Resolver())
}

func readItemsAt(runtime string, res kernel.Resolver) ([]readItem, error) {
	st, err := ledger.OpenExisting(runtime)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ids, err := st.Items()
	if err != nil {
		return nil, err
	}
	var out []readItem
	for _, id := range ids {
		evs, err := st.Read(id)
		if err != nil {
			continue
		}
		it, err := item.Fold(evs)
		if err != nil {
			continue
		}
		out = append(out, readItem{it: res.Item(it), seats: item.FoldSeats(evs), moved: item.FindMoved(evs), events: evs})
	}
	return out, nil
}

func openItems(in *doctorInput, o kernel.DoctorOpen) ([]doctorIssue, []string) {
	items, err := readItems(in)
	if err != nil {
		return []doctorIssue{{Kind: kindOpenItemsUnreadable, Check: "open:" + o.Name, Problem: err.Error(), Fix: "satelle ledger verify"}}, nil
	}
	sel := o.Selection()
	var out []doctorIssue
	for _, ri := range items {
		if !sel.Matches(ri.it) {
			continue
		}
		if itemTerminal(ri.it, in.cfg.Resolver()) {
			continue
		}
		out = append(out, doctorIssue{Kind: kindOpenItem, Check: "open:" + o.Name,
			Problem: fmt.Sprintf("%s is %s: %s", ri.it.ID, ri.it.Status, ri.it.Title),
			Fix:     strings.ReplaceAll(o.Fix, "{id}", ri.it.ID)})
	}
	return out, nil
}

func runConfiguredCheck(ctx context.Context, in *doctorInput, c kernel.DoctorCheck) ([]doctorIssue, []string) {
	name := "check:" + c.Skill
	sk, ok := in.cfg.Skills[c.Skill]
	if !ok || !sk.IsCheck() {
		return []doctorIssue{{Kind: kindCheckSkillNotCheck, Check: name, Problem: fmt.Sprintf("skill %s is not a check skill", c.Skill), Fix: "satelle validate"}}, nil
	}
	skillPath := ".satelle/skills/" + c.Skill + ".md"
	if sk.IsDir() {
		skillPath = ".satelle/skills/" + c.Skill + "/" + workflow.SkillFile
	}
	code, out, err := gate.RunCheckCode(ctx, sk.Script, in.r.Tree, gate.CheckEnv{SkillDir: sk.Dir, Substrate: in.r.DataDir}, doctorCheckTimeout)
	if ctx.Err() != nil {
		return []doctorIssue{{Kind: kindNotChecked, Check: name, Problem: errUnchecked.Error()}}, nil
	}
	switch {
	case err != nil:
		return []doctorIssue{{Kind: kindCheckSkillCouldNotRun, Check: name, Problem: "could not check: " + err.Error(), Fix: "run the script in " + skillPath}}, nil
	case code == 0:
		var notes []string
		for _, line := range strings.Split(out, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				notes = append(notes, name+": "+line)
			}
		}
		return nil, notes
	case code == 1:
		var issues []doctorIssue
		for _, line := range strings.Split(out, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				issues = append(issues, doctorIssue{Kind: kindCheckSkillFinding, Check: name, Problem: line, Fix: c.Fix, Resolve: resolveFixItem})
			}
		}
		if len(issues) == 0 {
			issues = append(issues, doctorIssue{Kind: kindCheckSkillFailedSilent, Check: name, Problem: "the check failed and printed nothing", Fix: c.Fix, Resolve: resolveFixItem})
		}
		return issues, nil
	default:
		return []doctorIssue{{Kind: kindCheckSkillCouldNotCheck, Check: name, Problem: fmt.Sprintf("could not check (exit %d): %s", code, strings.TrimSpace(out)), Fix: "run the script in " + skillPath}}, nil
	}
}

func doctorGroups(issues []doctorIssue) (order []string, byCheck map[string][]doctorIssue) {
	byCheck = map[string][]doctorIssue{}
	for _, is := range issues {
		if _, ok := byCheck[is.Check]; !ok {
			order = append(order, is.Check)
		}
		byCheck[is.Check] = append(byCheck[is.Check], is)
	}
	return order, byCheck
}

func doctorNotice(rep doctorReport) string {
	if len(rep.Issues) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "satelle doctor: %d issue(s); run `satelle doctor` for each\n", len(rep.Issues))
	order, byCheck := doctorGroups(rep.Issues)
	for _, c := range order {
		fix := noticeFallbackFix
		for _, is := range byCheck[c] {
			if is.Fix != "" {
				fix = is.Fix
				break
			}
		}
		fmt.Fprintf(&b, "  %s (%d) — fix: %s\n", c, len(byCheck[c]), fix)
	}
	return b.String()
}

const noticeFallbackFix = "satelle doctor (lists each issue)"

func doctorBlock(rep doctorReport, budget time.Duration) string {
	if len(rep.Issues) == 0 && len(rep.Unchecked) == 0 {
		return ""
	}
	var b strings.Builder
	if len(rep.Issues) > 0 {
		fmt.Fprintf(&b, "satelle doctor: %d issue(s) (read-only; `satelle doctor` lists each with its fix)\n", len(rep.Issues))
		order, byCheck := doctorGroups(rep.Issues)
		for _, c := range order {
			first := byCheck[c][0]
			fmt.Fprintf(&b, "  %s (%d): %s — fix: %s\n", c, len(byCheck[c]), first.Problem, first.Fix)
		}
	}
	if n := userDecisions(rep.Issues); n > 0 {
		fmt.Fprintf(&b, "  substrate findings (%d): fixing them changes the substrate. %s\n", n, substrateAsk)
	}
	if len(rep.Unchecked) > 0 {
		u := append([]string(nil), rep.Unchecked...)
		sort.Strings(u)
		fmt.Fprintf(&b, "  not checked within %s at session start: %s; `satelle doctor` runs them\n", budget, strings.Join(u, ", "))
	}
	return b.String()
}
