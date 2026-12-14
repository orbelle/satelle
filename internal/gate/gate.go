package gate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/judgequota"
	"github.com/bobmcallan/satelle/internal/logsread"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/workflow"
)

const KindRun = item.KindGateRun

const KindStart = item.KindGateStart

type Start struct {
	Transition string `json:"transition"`
	Gate       string `json:"gate"`
	Attempt    string `json:"attempt"`
	Seq        int    `json:"seq"`
}

const (
	Accept  = "accept"
	Reject  = "reject"
	Skipped = "skipped"
	Carried = "carried"
	Error   = "error"
)

type CarriedFrom struct {
	Transition string    `json:"transition"`
	At         time.Time `json:"at,omitzero"`
}

type Result struct {
	Transition   string        `json:"transition"`
	Gate         string        `json:"gate"`
	Binding      string        `json:"binding,omitempty"`
	Result       string        `json:"result"`
	Notes        string        `json:"notes,omitempty"`
	TokensIn     int           `json:"tokens_in"`
	TokensOut    int           `json:"tokens_out"`
	DurationMS   int64         `json:"duration_ms"`
	Coverage     string        `json:"coverage,omitempty"`
	Attempt      string        `json:"attempt,omitempty"`
	Changed      []string      `json:"changed,omitempty"`
	Warning      string        `json:"warning,omitempty"`
	Class        string        `json:"class,omitempty"`
	Members      []Member      `json:"members,omitempty"`
	Location     string        `json:"location,omitempty"`
	Change       *Change       `json:"change,omitempty"`
	CarriedFrom  *CarriedFrom  `json:"carried_from,omitempty"`
	Answer       string        `json:"answer,omitempty"`
	Seq          int           `json:"seq,omitempty"`
	Command      string        `json:"command,omitempty"`
	Model        string        `json:"model,omitempty"`
	ModelID      string        `json:"model_id,omitempty"`
	Effort       string        `json:"effort,omitempty"`
	PromptBytes  int           `json:"prompt_bytes,omitempty"`
	Tier         string        `json:"tier,omitempty"`
	FallbackFrom *FallbackFrom `json:"fallback_from,omitempty"`
	Selection    *Selection    `json:"selection,omitempty"`
	Staged       *Staged       `json:"staged,omitempty"`
	Substrate    string        `json:"substrate,omitempty"`
	At           time.Time     `json:"-"`

	judges []judgeAnswer

	verdict bool

	dispatchFailed bool

	timedOut bool

	unasked string

	dispatched time.Duration
}

type FallbackFrom struct {
	Binding       string    `json:"binding"`
	Command       string    `json:"command,omitempty"`
	Model         string    `json:"model,omitempty"`
	Error         string    `json:"error"`
	Skipped       bool      `json:"skipped,omitempty"`
	QuotaUntil    time.Time `json:"quota_until,omitzero"`
	CapacityUntil time.Time `json:"capacity_until,omitzero"`
}

func (f *FallbackFrom) remember(e judgequota.Entry) {
	if e.Cause == judgequota.CauseCapacity {
		f.CapacityUntil = e.Until
	} else {
		f.QuotaUntil = e.Until
	}
}

type Change struct {
	Base   string `json:"base"`
	Head   string `json:"head,omitempty"`
	Branch string `json:"branch,omitempty"`
	Hash   string `json:"hash"`
}

func TransitionKey(from, to string) string { return from + "->" + to }

func FromOf(key string) string {
	from, _, _ := strings.Cut(key, "->")
	return from
}

func ToOf(key string) string {
	_, to, _ := strings.Cut(key, "->")
	return to
}

type Member struct {
	Binding      string        `json:"binding"`
	Result       string        `json:"result"`
	Class        string        `json:"class,omitempty"`
	Answer       string        `json:"answer,omitempty"`
	Command      string        `json:"command,omitempty"`
	Model        string        `json:"model,omitempty"`
	ModelID      string        `json:"model_id,omitempty"`
	Effort       string        `json:"effort,omitempty"`
	PromptBytes  int           `json:"prompt_bytes,omitempty"`
	TokensIn     int           `json:"tokens_in,omitempty"`
	TokensOut    int           `json:"tokens_out,omitempty"`
	DurationMS   int64         `json:"duration_ms,omitempty"`
	FallbackFrom *FallbackFrom `json:"fallback_from,omitempty"`
}

type judgeAnswer struct {
	binding, result, notes, answer string
}

type Run struct {
	Item       item.Item
	From, To   string
	Transition *workflow.Transition
	Workflow   *workflow.Workflow
	Skills     map[string]workflow.Skill
	PartSkills map[string]workflow.Skill
	Agents     agent.Catalog
	Dispatcher agent.Dispatcher

	Dir           string
	Substrate     string
	SubstrateFrom string
	Policy        string
	Worktree      string
	RecordDir     string
	Scratch       string
	TargetEnv     []string
	ReadOnly      []string
	Base          string
	Changed       []string
	Untracked     []string
	Coverage      func(paths []string) (coverage, change string, err error)
	Span          Change
	Diff          func(paths []string) (string, error)
	Prior         []Result
	Review        workflow.Review
	CheckTimeout  time.Duration
	Record        string
	RuleFiles     string
	Remote        RemoteChecker
	Head          Head
	HeadErr       error
	Logs          string
	Quota         *judgequota.Book
	Redact        func(string) string
	Started       func(seq int, gate string) error
	Finished      func(seq int, res Result)
	Guard         func() error
	Tags          func() ([]string, error)
	Staged        *Staged
	Lead          string
	Prefer        map[string]string

	skipWarning string
	tier        string
	slot        []string
}

func Refuses(result string) bool { return result == Reject || result == Error }

func (r Run) started(seq int, name string) error {
	if r.Started == nil {
		return nil
	}
	return r.Started(seq, name)
}

func (r Run) guard() error {
	if r.Guard == nil {
		return nil
	}
	return r.Guard()
}

func (r Run) finished(seq int, res Result) {
	if r.Finished != nil {
		r.Finished(seq, res)
	}
}

func (r Run) Execute(ctx context.Context) ([]Result, bool) {
	r.skipWarning = r.diffWarning()
	var all []Result
	seq := 0
	for _, g := range r.Transition.Groups {
		var res []Result
		if g.Mode == workflow.Parallel {
			out := make([]Result, len(g.Gates))
			launched := make([]bool, len(g.Gates))
			stopped := false
			warn := ""
			if seq > 0 {
				warn = r.refreshTier()
			}
			var wg sync.WaitGroup
			for i, name := range g.Gates {
				seq++
				if err := r.started(seq, name); err != nil {
					stopped = true
					break
				}
				launched[i] = true
				wg.Add(1)
				go func(i, seq int, name, warn string) {
					defer wg.Done()
					out[i] = r.warned(r.one(ctx, name), warn)
					r.finished(seq, out[i])
				}(i, seq, name, warn)
				warn = ""
			}
			wg.Wait()
			for i := range out {
				if launched[i] {
					res = append(res, out[i])
				}
			}
			if stopped {
				return append(all, res...), false
			}
		} else {
			for _, name := range g.Gates {
				warn := ""
				if seq > 0 {
					warn = r.refreshTier()
				}
				seq++
				if err := r.started(seq, name); err != nil {
					return append(all, res...), false
				}
				out := r.warned(r.one(ctx, name), warn)
				r.finished(seq, out)
				res = append(res, out)
				if Refuses(out.Result) {
					break
				}
			}
		}
		all = append(all, res...)
		for _, x := range res {
			if Refuses(x.Result) {
				return all, false
			}
		}
	}
	return all, true
}

func (r *Run) refreshTier() string {
	if r.Tags == nil || r.Review.TierTag == "" {
		return ""
	}
	isTier := func(t string) bool {
		k, _, ok := item.TagKV(t)
		return ok && k == r.Review.TierTag
	}
	cur, err := r.Tags()
	tags := make([]string, 0, len(r.Item.Tags))
	for _, t := range r.Item.Tags {
		if !isTier(t) {
			tags = append(tags, t)
		}
	}
	if err == nil {
		for _, t := range cur {
			if isTier(t) {
				tags = append(tags, t)
			}
		}
	}
	r.Item.Tags = tags
	if err != nil {
		return fmt.Sprintf("could not re-read the item's %s tag before this gate (%v); the workflow's own judges run", r.Review.TierTag, err)
	}
	return ""
}

func (r Run) warned(res Result, warn string) Result {
	if warn != "" {
		res.Warning = joinNotes(res.Warning, r.clean(warn))
	}
	return res
}

func (r Run) Gate(ctx context.Context, name string) Result {
	r.skipWarning = r.diffWarning()
	return r.one(ctx, name)
}

func (r Run) key() string { return TransitionKey(r.From, r.To) }

func (r Run) env() CheckEnv {
	return CheckEnv{Item: r.Item.ID, From: r.From, To: r.To, Base: r.Base, Substrate: r.Substrate, Policy: r.Policy, Worktree: r.Worktree, Redact: r.Redact}
}

func (r Run) inTarget(skill string) bool {
	target := r.Item.Target()
	if target == reporeg.Self {
		return false
	}
	if _, own := r.PartSkills[skill]; own {
		return true
	}
	return r.Workflow != nil && r.Workflow.Part != "" && r.Workflow.Part == target
}

func (r Run) checkDir(skill string) (string, error) {
	if !r.inTarget(skill) {
		return r.Dir, nil
	}
	if r.Worktree == "" {
		return "", fmt.Errorf("item %s targets repo %s but no worktree of it was resolved; its part check %s is not run in another tree", r.Item.ID, r.Item.Target(), skill)
	}
	return r.Worktree, nil
}

func (r Run) clean(s string) string {
	if r.Redact == nil {
		return s
	}
	return r.Redact(s)
}

func (r Run) envFor(sk workflow.Skill) CheckEnv {
	env := r.env()
	env.SkillDir = sk.Dir
	return env
}

func (r Run) envAt(skill string) CheckEnv {
	env := r.envFor(r.Skills[skill])
	if r.inTarget(skill) {
		env.Control, env.TargetEnv = r.Dir, r.TargetEnv
	}
	return env
}

func (r Run) gate(name string) (workflow.Gate, string, bool, error) {
	g, ok := r.Workflow.Gates[name]
	if !ok {
		return g, "", false, nil
	}
	if sk, ok := r.Skills[g.Skill]; ok && sk.IsCheck() {
		return g, "", true, nil
	}
	rg, tier, err := r.Review.Resolve(name, g, r.Review.Tiers(r.Item.Tags))
	return rg, tier, true, err
}

func (r Run) one(ctx context.Context, name string) Result {
	start := time.Now()
	if _, tier, _, err := r.gate(name); err == nil {
		r.tier = tier
		r.slot = r.Review.Eligible(name, tier)
	}
	res := r.decide(ctx, name)
	res.Transition, res.Gate, res.Tier = r.key(), name, r.tier
	if g, ok, _ := r.resolved(name); ok && len(g.After) > 0 {
		res = r.after(ctx, name, g, res)
	}
	if (res.Result == Accept || res.Result == Reject) && res.Coverage != "" {
		res.Changed = r.Changed
	}
	if res.Staged == nil && r.Staged != nil {
		s := *r.Staged
		res.Staged = &s
	}
	res.Substrate = r.SubstrateFrom
	res.DurationMS = time.Since(start).Milliseconds()
	res.Notes, res.Answer, res.Warning = r.clean(res.Notes), r.clean(res.Answer), r.clean(res.Warning)
	if res.FallbackFrom != nil {
		res.FallbackFrom.Error = r.clean(res.FallbackFrom.Error)
	}
	if res.Selection != nil {
		for i := range res.Selection.Tried {
			res.Selection.Tried[i].Error = r.clean(res.Selection.Tried[i].Error)
		}
		res.Selection.Reason = r.clean(res.Selection.Reason)
	}
	for i := range res.Members {
		res.Members[i].Answer = r.clean(res.Members[i].Answer)
		if res.Members[i].FallbackFrom != nil {
			res.Members[i].FallbackFrom.Error = r.clean(res.Members[i].FallbackFrom.Error)
		}
	}
	return res
}

func (r Run) after(ctx context.Context, name string, g workflow.Gate, res Result) Result {
	judged := res.verdict || res.Result == Carried
	refusedBy := ""
	for _, skillName := range g.After {
		if err := r.guard(); err != nil {
			res.Result = Error
			res.Notes = joinNotes(res.Notes, fmt.Sprintf("after %s: not run: %v", skillName, err))
			return res
		}
		if s, ok := r.Skills[skillName]; ok && s.AfterAlways() {
			r.afterAlways(ctx, name, g, skillName, s, &res)
			continue
		}
		if !judged {
			continue
		}
		if refusedBy != "" {
			res.Notes = joinNotes(res.Notes, fmt.Sprintf("after %s: not run: after %s refused the verdict", skillName, refusedBy))
			continue
		}
		if !r.afterOne(ctx, name, g, skillName, &res) {
			res.Result = Reject
			refusedBy = skillName
		}
	}
	if refusedBy != "" {
		keepAnswer(&res)
	}
	return res
}

func (r Run) afterOne(ctx context.Context, name string, g workflow.Gate, skillName string, res *Result) bool {
	skill, ok := r.Skills[skillName]
	if !ok {
		res.Notes = joinNotes(res.Notes, fmt.Sprintf("after skill %q is missing", skillName))
		return false
	}
	env := r.afterEnv(name, skillName, *res)
	limit, source, berr := r.bound(name, g)
	if berr != nil {
		res.Notes = joinNotes(res.Notes, fmt.Sprintf("after %s: %v", skillName, berr))
		return false
	}
	dir, derr := r.checkDir(skillName)
	if derr != nil {
		res.Notes = joinNotes(res.Notes, fmt.Sprintf("after %s: %v", skillName, derr))
		return false
	}
	passed, out, err := RunCheck(ctx, skill.Script, dir, env, limit)
	switch {
	case err != nil:
		res.Notes = joinNotes(res.Notes, fmt.Sprintf("after %s: %s", skillName, checkFailure(err, source, out)))
	case passed && out == "":
	default:
		res.Notes = joinNotes(res.Notes, fmt.Sprintf("after %s: %s", skillName, out))
	}
	return err == nil && passed
}

func (r Run) afterAlways(ctx context.Context, name string, g workflow.Gate, skillName string, skill workflow.Skill, res *Result) {
	failed := func(cause string) {
		res.Notes = joinNotes(res.Notes, fmt.Sprintf("after %s: failed, the result stands: %s", skillName, cause))
	}
	limit, source, berr := r.bound(name, g)
	if berr != nil {
		failed(berr.Error())
		return
	}
	dir, derr := r.checkDir(skillName)
	if derr != nil {
		failed(derr.Error())
		return
	}
	passed, out, err := RunCheck(ctx, skill.Script, dir, r.afterEnv(name, skillName, *res), limit)
	switch {
	case err != nil:
		failed(checkFailure(err, source, out))
	case !passed:
		failed(strings.TrimSpace("exit non-zero: " + out))
	case out != "":
		res.Notes = joinNotes(res.Notes, fmt.Sprintf("after %s: %s", skillName, out))
	}
}

func (r Run) afterEnv(name, skill string, res Result) CheckEnv {
	env := r.envAt(skill)
	env.Gate, env.Result, env.Binding, env.Notes = name, res.Result, res.Binding, res.Notes
	env.Selection = res.Selection
	for _, j := range res.judges {
		env.Members = append(env.Members, CheckMember{Binding: j.binding, Result: j.result, Notes: j.notes})
	}
	return env
}

func keepAnswer(res *Result) {
	if len(res.Members) == 0 {
		if len(res.judges) == 1 {
			res.Answer = res.judges[0].answer
		}
		return
	}
	if len(res.judges) != len(res.Members) {
		return
	}
	for i := range res.Members {
		res.Members[i].Answer = res.judges[i].answer
	}
}

func (r Run) bound(name string, g workflow.Gate) (time.Duration, string, error) {
	if r.CheckTimeout > 0 {
		return gateBound(name, g, r.CheckTimeout)
	}
	return gateBound(name, g, DefaultCheckTimeout)
}

func gateBound(name string, g workflow.Gate, def time.Duration) (time.Duration, string, error) {
	d, err := g.Bound()
	if err != nil {
		return 0, "", fmt.Errorf("timeout %q on gates.%s: %w", g.Timeout, name, err)
	}
	if d > 0 {
		return d, "gates." + name + " timeout", nil
	}
	return def, fmt.Sprintf("default; set timeout on [gates.%s] to raise it", name), nil
}

const DefaultJudgeTimeout = 30 * time.Minute

func (r Run) judgeBound(name string, g workflow.Gate) (time.Duration, string, error) {
	return gateBound(name, g, DefaultJudgeTimeout)
}

func (r Run) diffBound(name string, g workflow.Gate) (int, string, error) {
	if limit, set := g.DiffBound(); set {
		if limit <= 0 {
			return 0, "", fmt.Errorf("diff_max_bytes %d on gates.%s must be positive", limit, name)
		}
		return limit, "gates." + name + " diff_max_bytes", nil
	}
	return DefaultDiffMaxBytes, fmt.Sprintf("default; set diff_max_bytes on [gates.%s] to change it", name), nil
}

func checkFailure(err error, source, out string) string {
	var te *TimeoutError
	if errors.As(err, &te) {
		return fmt.Sprintf("timed out after %v (%s)\n%s", te.Bound, source, out)
	}
	return fmt.Sprintf("%v\n%s", err, out)
}

func joinNotes(a, b string) string {
	if a == "" {
		return b
	}
	return a + "\n" + b
}

func (r Run) resolved(name string) (workflow.Gate, bool, error) {
	g, _, ok, err := r.gate(name)
	return g, ok, err
}

func (r Run) decide(ctx context.Context, name string) Result {
	g, ok, err := r.resolved(name)
	if !ok {
		return Result{Result: Reject, Notes: fmt.Sprintf("gate %q is not defined", name)}
	}
	if err != nil {
		return Result{Result: Reject, Notes: err.Error()}
	}
	limit, source, err := r.bound(name, g)
	if err != nil {
		return Result{Result: Reject, Notes: err.Error()}
	}
	if len(g.Paths) > 0 && !MatchAny(g.Paths, r.Changed) {
		return Result{Result: Skipped, Notes: fmt.Sprintf("no changed path matches %v", g.Paths), Warning: r.skipWarning}
	}
	if g.Trigger != "" {
		trig, ok := r.Skills[g.Trigger]
		if !ok {
			return Result{Result: Reject, Notes: fmt.Sprintf("trigger skill %q is missing", g.Trigger)}
		}
		if err := r.guard(); err != nil {
			return Result{Result: Error, Notes: fmt.Sprintf("trigger %s: not run: %v", g.Trigger, err)}
		}
		dir, derr := r.checkDir(g.Trigger)
		if derr != nil {
			return Result{Result: Reject, Notes: fmt.Sprintf("trigger %s: %v", g.Trigger, derr)}
		}
		code, out, err := RunCheckCode(ctx, trig.Script, dir, r.envAt(g.Trigger), limit)
		switch {
		case err != nil:
			return Result{Result: Reject, Notes: fmt.Sprintf("trigger %s: %s", g.Trigger, checkFailure(err, source, out))}
		case code == 0:
		case code == 1:
			return Result{Result: Skipped, Notes: fmt.Sprintf("trigger %s found nothing relevant\n%s", g.Trigger, out), Warning: r.skipWarning}
		default:
			how := fmt.Sprintf("exit %d", code)
			if code < 0 {
				how = "killed by a signal"
			}
			res := r.judged(ctx, name, g, limit, source)
			res.Notes = joinNotes(fmt.Sprintf("trigger %s failed (%s); the gate ran\n%s", g.Trigger, how, out), res.Notes)
			return res
		}
	}
	return r.judged(ctx, name, g, limit, source)
}

func (r Run) judged(ctx context.Context, name string, g workflow.Gate, limit time.Duration, source string) Result {
	skill, ok := r.Skills[g.Skill]
	coverage := ""
	var change *Change
	if r.Coverage != nil {
		c, ch, err := r.Coverage(g.Paths)
		if err != nil {
			return Result{Result: Reject, Notes: fmt.Sprintf("coverage: %v", err)}
		}
		coverage = c
		if !skill.IsCheck() {
			change = &Change{Base: r.Span.Base, Head: r.Span.Head, Branch: r.Span.Branch, Hash: ch}
		}
		if g.Carry {
			if src, ok := r.carried(name, c); ok {
				out := Result{
					Result:      Carried,
					Coverage:    c,
					Change:      change,
					CarriedFrom: &CarriedFrom{Transition: src.Transition, At: src.At},
					Notes:       carriedNotes(src),
				}
				if src.Selection != nil {
					sel := *src.Selection
					sel.Eligible, sel.Tried = slices.Clone(sel.Eligible), nil
					sel.Requested, sel.Reason = r.Prefer[name], ReasonCarried
					out.Selection, out.Binding = &sel, sel.Chosen
				}
				return out
			}
		}
	}
	if !ok {
		return Result{Result: Reject, Notes: fmt.Sprintf("skill %q is missing", g.Skill), Coverage: coverage}
	}
	if err := r.guard(); err != nil {
		return Result{Result: Error, Notes: err.Error(), Coverage: coverage}
	}
	var res Result
	switch {
	case skill.IsCheck() && strings.HasPrefix(g.Placement, agent.PlaceRemote):
		res = r.remote(ctx, name, g, skill, limit, source)
	case skill.IsCheck():
		dir, derr := r.checkDir(g.Skill)
		if derr != nil {
			res = Result{Result: Reject, Notes: derr.Error()}
			break
		}
		code, out, err := RunCheckCode(ctx, skill.Script, dir, r.envAt(g.Skill), limit)
		switch {
		case err != nil:
			res = Result{Result: Reject, Notes: checkFailure(err, source, out)}
		case code == TempFailExit:
			res = Result{Result: Error, Notes: tempFailNotes(out)}
		case code == 0:
			res = Result{Result: Accept, Notes: out, verdict: true}
		default:
			res = Result{Result: Reject, Notes: out, verdict: true}
		}
	default:
		jlimit, jsource, err := r.judgeBound(name, g)
		if err != nil {
			return Result{Result: Reject, Notes: err.Error(), Coverage: coverage}
		}
		res = r.judge(ctx, name, g, skill, jlimit, jsource)
	}
	res.Coverage = coverage
	if res.Result == Accept || res.Result == Reject {
		res.Change = change
	}
	return res
}

func (r Run) diffWarning() string {
	check := fmt.Sprintf("check the item's base (satelle %s diff %s)", r.Item.Kind, r.Item.ID)
	if len(r.Changed) == 0 {
		b := r.Base
		if len(b) > 12 {
			b = b[:12]
		}
		return fmt.Sprintf("the item's diff is empty (base %s): no changed path reached this gate; %s", b, check)
	}
	for i := len(r.Prior) - 1; i >= 0; i-- {
		p := r.Prior[i]
		if (p.Result != Accept && p.Result != Reject) || p.Coverage == "" || len(p.Changed) == 0 {
			continue
		}
		now := map[string]bool{}
		for _, c := range r.Changed {
			now[c] = true
		}
		var gone []string
		for _, c := range p.Changed {
			if !now[c] {
				gone = append(gone, c)
			}
		}
		if len(gone) == 0 {
			return ""
		}
		shown := gone
		more := ""
		if len(shown) > 5 {
			shown, more = shown[:5], ", …"
		}
		return fmt.Sprintf("the item's diff has shrunk since its last judged diff (%s on %s): %d path(s) no longer changed: %s%s; %s",
			p.Gate, p.Transition, len(gone), strings.Join(shown, ", "), more, check)
	}
	return ""
}

func carriedNotes(src Result) string {
	if src.At.IsZero() {
		return fmt.Sprintf("reuses accept on %s", src.Transition)
	}
	return fmt.Sprintf("reuses accept on %s at %s", src.Transition, src.At.UTC().Format(time.RFC3339))
}

func (r Run) carried(gate, coverage string) (Result, bool) {
	for i := len(r.Prior) - 1; i >= 0; i-- {
		p := r.Prior[i]
		if p.Gate != gate || p.Result == Skipped {
			continue
		}
		if p.Coverage != coverage || p.Tier != r.tier {
			return Result{}, false
		}
		switch p.Result {
		case Accept:
			if !r.selectionCarries(gate, p) {
				return Result{}, false
			}
			return p, true
		case Carried:
			continue
		default:
			return Result{}, false
		}
	}
	return Result{}, false
}

func (r Run) judge(ctx context.Context, gateName string, g workflow.Gate, skill workflow.Skill, limit time.Duration, source string) Result {
	names := g.Judges()
	rest, err := r.promptRest(gateName, g)
	if err != nil {
		return Result{Result: Reject, Notes: err.Error(), Binding: strings.Join(names, ",")}
	}
	if len(r.slot) > 0 {
		return r.selectOne(ctx, gateName, skill, rest, limit, source)
	}
	if want := r.Prefer[gateName]; want != "" {
		return Result{Result: Error, Binding: want, Notes: fmt.Sprintf("requested judge %q for gate %s, but the gate has no single-judge slot at tier %q; nothing was dispatched", want, gateName, r.tier)}
	}
	members := make([]Result, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			members[i] = r.judgeOne(ctx, name, skill, rest, limit, source)
		}()
	}
	wg.Wait()
	if len(members) == 1 {
		m := members[0]
		if m.unasked != "" {
			m.Notes = joinNotes(m.unasked, m.Notes)
		}
		return m
	}
	out := Result{Binding: strings.Join(names, ","), verdict: true}
	accepts, rejects := 0, 0
	var notes, unasked []string
	anyTimedOut := false
	for _, m := range members {
		if m.unasked != "" {
			unasked = append(unasked, m.unasked)
		}
		anyTimedOut = anyTimedOut || m.timedOut
		switch m.Result {
		case Accept:
			accepts++
		case Reject:
			rejects++
		}
		j := judgeAnswer{binding: m.Binding, result: m.Result, notes: m.Notes}
		if len(m.judges) == 1 {
			j = m.judges[0]
		}
		out.judges = append(out.judges, j)
		out.verdict = out.verdict && m.verdict
		out.TokensIn += m.TokensIn
		out.TokensOut += m.TokensOut
		out.Members = append(out.Members, Member{Binding: m.Binding, Result: m.Result, Class: m.Class, Command: m.Command, Model: m.Model,
			Effort: m.Effort, PromptBytes: m.PromptBytes, TokensIn: m.TokensIn, TokensOut: m.TokensOut, DurationMS: m.dispatched.Milliseconds(), FallbackFrom: m.FallbackFrom})
		notes = append(notes, fmt.Sprintf("%s: %s: %s", m.Binding, m.Result, m.Notes))
	}
	pass := false
	switch g.Combine {
	case workflow.CombineAny:
		pass = accepts > 0
	case workflow.CombineMost:
		pass = 2*accepts > len(members)
	default:
		pass = accepts == len(members)
	}
	switch {
	case len(unasked) > 0 || anyTimedOut:
		out.Result = Error
	case pass:
		out.Result = Accept
	case rejects > 0:
		out.Result = Reject
	default:
		out.Result = Error
	}
	out.Notes = fmt.Sprintf("panel (%s): %d of %d accept\n%s", g.Combine, accepts, len(members), strings.Join(notes, "\n"))
	if len(unasked) > 0 {
		out.Notes = joinNotes(strings.Join(unasked, "\n"), out.Notes)
	}
	return out
}

func advise(name string, res Result) string {
	model := res.Model
	if model == "" {
		model = "unset"
	}
	cause := strings.Join(strings.Fields(res.Notes), " ")
	return fmt.Sprintf("%s (model %s, command %s) could not be asked and no fallback stands in: %s; "+
		"fix: run %s once by hand on this machine to sign it in or see why it fails (not signed in, quota or rate limit, model withdrawn, harness start), "+
		"or set agents.%s.command or model in .satelle/agents.local.toml; then satelle doctor, and present the move again",
		name, model, res.Command, cause, res.Command, name)
}

func (r Run) judgeOne(ctx context.Context, name string, skill workflow.Skill, rest string, limit time.Duration, source string) Result {
	b, ok := r.Agents[name]
	if !ok {
		return Result{Binding: name, Result: Reject, Notes: fmt.Sprintf("agent %q is not in the catalog", name)}
	}
	b.Name = name
	prompt := r.judgePrompt(rest, b.Brief)
	fb, hasFallback := r.Agents[b.Fallback]
	fb.Name = b.Fallback
	quota := r.Quota
	if b.Fallback == "" {
		quota = nil
	}
	if quota != nil && hasFallback {
		if e, skip := quota.Until(name); skip {
			why := "out of quota"
			if e.Cause == judgequota.CauseCapacity {
				why = "no capacity"
			}
			at := e.Until.UTC().Format(time.RFC3339)
			from := &FallbackFrom{Binding: name, Command: b.Command, Model: b.Model, Error: fmt.Sprintf("skipped: %s until %s", why, at), Skipped: true}
			from.remember(e)
			return r.askFallback(ctx, fb, skill, prompt, limit, source, Result{}, from, fmt.Sprintf("%s skipped (%s until %s)", name, why, at))
		}
	}
	res := r.ask(ctx, b, skill, prompt, limit, source)
	if ctx.Err() != nil || res.timedOut {
		return res
	}
	if b.Fallback == "" {
		if res.dispatchFailed {
			res.unasked = advise(name, res)
		}
		return res
	}
	if !res.dispatchFailed {
		if quota != nil {
			quota.Answered(name)
		}
		return res
	}
	if !hasFallback {
		res.unasked = advise(name, res)
		res.Notes = joinNotes(res.Notes, fmt.Sprintf("fallback %q is not in the agents catalog", b.Fallback))
		return res
	}
	from := &FallbackFrom{Binding: res.Binding, Command: res.Command, Model: res.Model, Error: res.Notes}
	if quota != nil {
		if e, ok := quota.Refused(name, res.Notes); ok {
			from.remember(e)
		}
	}
	return r.askFallback(ctx, fb, skill, prompt, limit, source, res, from, fmt.Sprintf("%s could not be asked (%s)", res.Binding, res.Notes))
}

func (r Run) askFallback(ctx context.Context, fb agent.Binding, skill workflow.Skill, prompt string, limit time.Duration, source string, primary Result, from *FallbackFrom, why string) Result {
	out := r.ask(ctx, fb, skill, prompt, limit, source)
	out.FallbackFrom = from
	out.TokensIn += primary.TokensIn
	out.TokensOut += primary.TokensOut
	out.dispatched += primary.dispatched
	how := "judged"
	switch {
	case out.timedOut:
		how = "ran past its time limit and was stopped"
	case out.dispatchFailed:
		how = "could not be asked either"
	}
	out.Notes = joinNotes(fmt.Sprintf("%s; fallback %s %s", why, fb.Name, how), out.Notes)
	return out
}

func (r Run) ask(ctx context.Context, b agent.Binding, skill workflow.Skill, prompt string, limit time.Duration, source string) Result {
	res := Result{Binding: b.Name, Result: Reject}
	res.Command, res.Model, res.Effort, res.PromptBytes = b.Command, b.Model, b.Effort, len(prompt)
	req := agent.Request{Binding: b, System: skill.Body, Prompt: prompt, Dir: r.Dir, Redact: r.Redact}
	if r.Substrate != "" {
		req.Env = []string{config.SubstrateDirEnv + "=" + r.Substrate}
	}
	if r.Policy != "" {
		req.Env = append(req.Env, config.PolicyDirEnv+"="+r.Policy)
	}
	if r.Worktree != "" {
		req.Dir = r.Worktree
		req.Target = &agent.Target{Repo: r.Item.Target(), Worktree: r.Worktree, Scratch: r.Scratch, EnvNames: r.TargetEnv}
		for _, d := range []string{r.RecordDir, r.Substrate, r.Policy} {
			if d != "" {
				req.Target.ReadDirs = append(req.Target.ReadDirs, d)
			}
		}
	}
	for _, d := range []string{req.Dir, r.RecordDir, r.Scratch, r.Substrate, r.Policy} {
		if d != "" {
			req.ReadBound = append(req.ReadBound, d)
		}
	}
	req.ReadOnly = slices.Clone(r.ReadOnly)
	if r.Logs != "" {
		req.Log = logsread.DispatchPath(r.Logs, b.Name, r.Item.ID, time.Now().UnixNano())
	}
	actx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	out, err := r.Dispatcher.Dispatch(actx, agent.Judge, req)
	res.TokensIn, res.TokensOut, res.dispatched = out.TokensIn, out.TokensOut, out.Duration
	if out.Command != "" {
		res.Command = out.Command
	}
	if out.Model != "" {
		res.Model = out.Model
	}
	if errors.Is(actx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		res.Result, res.timedOut = Error, true
		res.Notes = joinNotes(fmt.Sprintf("timed out after %v (%s); the judge and its child processes were stopped", limit, source), r.clean(out.Text))
		return res
	}
	if err != nil {
		res.Result, res.Notes, res.dispatchFailed = Error, r.clean("dispatch failed: "+err.Error()), true
		return res
	}
	text := r.clean(out.Text)
	v, parsed := parseVerdict(text)
	res.Result, res.Notes, res.Class, res.verdict = v.Verdict, v.Notes, v.Class, parsed
	res.judges = []judgeAnswer{{binding: b.Name, result: v.Verdict, notes: v.Notes, answer: text}}
	return res
}

func (r Run) judgePrompt(rest, brief string) string {
	var b strings.Builder
	if lead := strings.TrimSpace(r.Lead); lead != "" {
		b.WriteString(lead)
		b.WriteString("\n\n")
	} else {
		fmt.Fprintf(&b, "Judge item %s moving from %q to %q.\n\n", r.Item.ID, r.From, r.To)
	}
	if trimmed := strings.TrimSpace(brief); trimmed != "" {
		b.WriteString("Brief:\n")
		b.WriteString(trimmed)
		b.WriteString("\n\n")
	}
	b.WriteString(rest)
	return b.String()
}

func (r Run) promptRest(name string, g workflow.Gate) (string, error) {
	it := r.Item
	var b strings.Builder
	fmt.Fprintf(&b, "Kind: %s\nTitle: %s\n", it.Kind, it.Title)
	if len(it.Tags) > 0 {
		fmt.Fprintf(&b, "Tags: %s\n", strings.Join(it.Tags, ", "))
	}
	if it.Body != "" {
		fmt.Fprintf(&b, "\nBody:\n%s\n", it.Body)
	}
	if len(it.Criteria) > 0 {
		b.WriteString("\nAcceptance criteria:\n")
		for i, c := range it.Criteria {
			fmt.Fprintf(&b, "%d. %s\n", i+1, c)
		}
	}
	if r.Base != "" {
		fmt.Fprintf(&b, "\nBase commit: %s\n", r.Base)
	}
	if r.Worktree != "" {
		b.WriteString(TargetNotice(r.Item.Target(), r.Worktree))
		b.WriteString("The base commit, changed paths and diff above are read from that repository.\n")
	}
	if len(r.Changed) > 0 {
		fmt.Fprintf(&b, "Changed paths:\n%s\n", strings.Join(r.Changed, "\n"))
	}
	if len(r.Untracked) > 0 {
		fmt.Fprintf(&b, "Untracked files in the worktree (not in the item's change):\n%s\n", strings.Join(r.Untracked, "\n"))
	}
	bound, _, err := r.diffBound(name, g)
	if err != nil {
		return "", err
	}
	if r.Diff != nil {
		d, err := r.Diff(g.Paths)
		if err != nil {
			return "", fmt.Errorf("diff: %w", err)
		}
		d = formatPromptDiff(d, bound)
		if d != "" {
			fmt.Fprintf(&b, "\nDiff:\n%s\n", d)
		}
	}
	b.WriteString(r.Record)
	b.WriteString(r.RuleFiles)
	b.WriteString("\nAnswer with your judgement, ending with one JSON object: {\"verdict\":\"accept\"|\"reject\",\"notes\":\"...\"}\n")
	return b.String(), nil
}
