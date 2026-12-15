package workflow

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/bobmcallan/satelle/internal/item"
)

type RequestClass struct {
	Name   string              `toml:"-"`
	File   string              `toml:"-"`
	Title  string              `toml:"title"`
	Proof  string              `toml:"proof"`
	Answer string              `toml:"answer"`
	Blocks bool                `toml:"blocks"`
	Accept *AcceptPolicy       `toml:"accept"`
	Assess *RequestGate        `toml:"assess"`
	Review *RequestGate        `toml:"review"`
	Roles  map[string][]string `toml:"roles"`
	Act    *RequestAct         `toml:"act"`
}

type AcceptPolicy struct {
	List    []string
	ByRisk  map[string][]string
	perRisk bool
}

func (a *AcceptPolicy) UnmarshalTOML(v any) error {
	switch x := v.(type) {
	case []any:
		list, err := kindStrings(x)
		if err != nil {
			return err
		}
		*a = AcceptPolicy{List: list}
	case map[string]any:
		by := make(map[string][]string, len(x))
		for k, raw := range x {
			l, ok := raw.([]any)
			if !ok {
				return fmt.Errorf("accept.%s must be a list of answer kinds", k)
			}
			list, err := kindStrings(l)
			if err != nil {
				return fmt.Errorf("accept.%s: %w", k, err)
			}
			by[k] = list
		}
		*a = AcceptPolicy{ByRisk: by, perRisk: true}
	default:
		return errors.New("accept must be a list of answer kinds or a table [accept] with low, medium and high")
	}
	return nil
}

func kindStrings(l []any) ([]string, error) {
	out := make([]string, 0, len(l))
	for _, v := range l {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("an answer kind must be a string, not %v", v)
		}
		out = append(out, s)
	}
	return out, nil
}

func (a *AcceptPolicy) PerRisk() bool { return a != nil && a.perRisk }

func (a *AcceptPolicy) AcceptedKinds() []string {
	switch {
	case a == nil:
		return []string{item.AcceptPerson, item.AcceptRelayed}
	case a.perRisk:
		return slices.Clone(a.ByRisk[item.RiskHigh])
	}
	return slices.Clone(a.List)
}

func (a *AcceptPolicy) KindsByRisk() map[string][]string {
	if !a.PerRisk() {
		return nil
	}
	out := make(map[string][]string, len(item.Risks))
	for _, r := range item.Risks {
		out[r] = slices.Clone(a.ByRisk[r])
	}
	return out
}

type RequestGate struct {
	Skill   string   `toml:"skill"`
	Agent   string   `toml:"agent"`
	Panel   []string `toml:"panel"`
	Combine string   `toml:"combine"`
	Timeout string   `toml:"timeout"`
	Checks  []string `toml:"checks"`
}

func (a RequestGate) Gate() Gate {
	g := Gate{Skill: a.Skill, Agent: a.Agent, Panel: slices.Clone(a.Panel), Combine: a.Combine, Timeout: a.Timeout}
	if len(g.Panel) > 0 && g.Combine == "" {
		g.Combine = CombineAll
	}
	return g
}

type RequestAct struct {
	Script string   `toml:"script"`
	Params []string `toml:"params"`
}

var actParam = regexp.MustCompile(`^[a-z0-9_-]+$`)

const (
	ProofTerminal   = item.AnswerProofTerminal
	ProofUnverified = item.AnswerProofUnverified
	AnswerOption    = "option"
	AnswerText      = "text"
)

func (c *RequestClass) ProofKind() string {
	if c.Proof == "" {
		return ProofUnverified
	}
	return c.Proof
}

func (c *RequestClass) AnswerKind() string {
	if c.Answer == "" {
		return AnswerOption
	}
	return c.Answer
}

func (c *RequestClass) DeclaresReview() bool {
	return c != nil && c.Review != nil
}

func (c *RequestClass) JudgesReview() bool {
	return c != nil && c.Review != nil && c.Review.Skill != ""
}

func (c *RequestClass) ReviewChecks() []string {
	if c == nil || c.Review == nil {
		return nil
	}
	return c.Review.Checks
}

func (c *RequestClass) DeclaresAct() bool {
	return c != nil && c.Act != nil
}

func (c *RequestClass) DeclaresBlocking() bool {
	return c != nil && c.Blocks
}

func (c *RequestClass) AcceptedKinds() []string { return c.Accept.AcceptedKinds() }

func (c *RequestClass) DeclaresOptionAnswer() bool {
	return c.Answer == AnswerOption
}

func ParseRequestClass(path string) (*RequestClass, error) {
	c := &RequestClass{}
	if err := DecodeStrict(path, c); err != nil {
		return nil, err
	}
	c.Name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	c.File = path
	return c, nil
}

func LoadRequestClasses(dir string) (map[string]*RequestClass, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.toml"))
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	out := map[string]*RequestClass{}
	var errs []error
	for _, p := range paths {
		c, err := ParseRequestClass(p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out[c.Name] = c
	}
	return out, errors.Join(errs...)
}

func (c *RequestClass) Validate() []error {
	var errs []error
	bad := func(format string, a ...any) {
		errs = append(errs, fmt.Errorf("%s: %s", c.File, fmt.Sprintf(format, a...)))
	}
	if !queueName.MatchString(c.Name) {
		bad("request class name %q (the file's name) must be lower-case letters, digits and dashes", c.Name)
	}
	if strings.TrimSpace(c.Title) == "" {
		bad("title is required")
	}
	if p := c.ProofKind(); p != ProofTerminal && p != ProofUnverified {
		bad("proof %q is not a proof; proofs: %s, %s", c.Proof, ProofTerminal, ProofUnverified)
	}
	if a := c.AnswerKind(); a != AnswerOption && a != AnswerText {
		bad("answer %q is not an answer kind; answers: %s, %s", c.Answer, AnswerOption, AnswerText)
	}
	if c.Act != nil {
		script := c.Act.Script
		switch {
		case strings.TrimSpace(script) == "":
			bad("[act] script is required: a path under .satelle")
		case !filepath.IsLocal(filepath.FromSlash(script)):
			bad("[act] script %q is not a path under .satelle (relative, inside it)", script)
		}
		seen := map[string]bool{}
		for _, p := range c.Act.Params {
			switch {
			case !actParam.MatchString(p):
				bad("[act] params %q must be lower-case letters, digits, dashes and underscores", p)
			case seen[p]:
				bad("[act] params names %q twice", p)
			}
			seen[p] = true
		}
	}
	c.validateAccept(bad)
	if c.Assess != nil {
		if !c.Accept.PerRisk() {
			bad("[assess] needs a per-risk accept: declare [accept] with %s", strings.Join(item.Risks, ", "))
		}
		if d, err := c.Assess.Gate().Bound(); c.Assess.Timeout != "" && (err != nil || d <= 0) {
			bad("[assess] timeout %q is not a positive duration (e.g. \"5m\")", c.Assess.Timeout)
		}
		if len(c.Assess.Checks) > 0 {
			bad("[assess] does not take checks; checks is a [review] key")
		}
	}
	if c.Review != nil {
		if d, err := c.Review.Gate().Bound(); c.Review.Timeout != "" && (err != nil || d <= 0) {
			bad("[review] timeout %q is not a positive duration (e.g. \"5m\")", c.Review.Timeout)
		}
	}
	for _, role := range c.RoleNames() {
		members := c.Roles[role]
		switch {
		case strings.TrimSpace(role) == "":
			bad("[roles] has an empty role name")
		case len(members) == 0:
			bad("[roles] %s has no members", role)
		}
		for _, m := range members {
			if strings.TrimSpace(m) == "" {
				bad("[roles] %s has an empty member", role)
			}
		}
	}
	return errs
}

func (c *RequestClass) validateAccept(bad func(string, ...any)) {
	a := c.Accept
	if a == nil {
		return
	}
	if !a.perRisk {
		checkKinds("accept", a.List, bad)
		return
	}
	risks := strings.Join(item.Risks, ", ")
	keys := make([]string, 0, len(a.ByRisk))
	for k := range a.ByRisk {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if item.RiskRank(k) < 0 {
			bad("accept table key %q is not a risk; risks: %s", k, risks)
		}
	}
	for _, r := range item.Risks {
		list, ok := a.ByRisk[r]
		if !ok {
			bad("accept table lacks %s; a per-risk accept names %s", r, risks)
			continue
		}
		checkKinds("accept."+r, list, bad)
	}
	for i := len(item.Risks) - 1; i > 0; i-- {
		hi, lo := item.Risks[i], item.Risks[i-1]
		for _, k := range a.ByRisk[hi] {
			if _, ok := a.ByRisk[lo]; ok && slices.Contains(item.AcceptKinds, k) && !slices.Contains(a.ByRisk[lo], k) {
				bad("accept.%s lists %s, which accept.%s does not; high's kinds must be a subset of medium's, and medium's of low's", hi, k, lo)
			}
		}
	}
}

func checkKinds(label string, list []string, bad func(string, ...any)) {
	kinds := strings.Join(item.AcceptKinds, ", ")
	if len(list) == 0 {
		bad("%s is empty; answer kinds: %s", label, kinds)
	}
	seen := map[string]bool{}
	for _, k := range list {
		switch {
		case !slices.Contains(item.AcceptKinds, k):
			bad("%s %q is not an answer kind; answer kinds: %s", label, k, kinds)
		case seen[k]:
			bad("%s lists %q more than once; answer kinds: %s", label, k, kinds)
		}
		seen[k] = true
	}
}

func (c *RequestClass) ValidateAssess(skill SkillLookup, agent AgentLookup) []error {
	return c.validateJudgeGate("[assess]", c.Assess, "an assessment is judged by an agent", skill, agent)
}

func (c *RequestClass) ValidateReview(skill SkillLookup, agent AgentLookup) []error {
	rg := c.Review
	if rg == nil {
		return nil
	}
	var errs []error
	bad := func(format string, a ...any) {
		errs = append(errs, fmt.Errorf("%s: [review] %s", c.File, fmt.Sprintf(format, a...)))
	}
	if rg.Skill == "" && len(rg.Checks) > 0 {
		if rg.Agent != "" || len(rg.Panel) > 0 || rg.Combine != "" {
			bad("names agent or panel but no skill")
		}
	} else {
		errs = append(errs, c.validateJudgeGate("[review]", rg, "a review is judged by an agent", skill, agent)...)
	}
	for i, name := range rg.Checks {
		if strings.TrimSpace(name) == "" {
			bad("checks entry %d names no skill", i)
			continue
		}
		sk, ok := skill(name)
		switch {
		case !ok:
			bad("checks %q is not in skills/", name)
		case !sk.IsCheck():
			bad("checks %q is not a check skill; checks run check skills, and the judge is skill", name)
		}
	}
	return errs
}

func (c *RequestClass) validateJudgeGate(label string, rg *RequestGate, what string, skill SkillLookup, agent AgentLookup) []error {
	if rg == nil {
		return nil
	}
	var errs []error
	bad := func(format string, a ...any) {
		errs = append(errs, fmt.Errorf("%s: %s %s", c.File, label, fmt.Sprintf(format, a...)))
	}
	g := rg.Gate()
	if sk, ok := judgeGateProblems(g, skill, agent, bad); ok && sk.IsCheck() {
		bad("skill %q is a check; %s", g.Skill, what)
	}
	return errs
}

func (c *RequestClass) RoleNames() []string {
	out := make([]string, 0, len(c.Roles))
	for r := range c.Roles {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

func (c *RequestClass) Addressee(to []string, role string) (item.Addressee, error) {
	role = strings.TrimSpace(role)
	switch {
	case len(to) > 0 && role != "":
		return item.Addressee{}, errors.New("a request is addressed to identities or to one role, not both")
	case len(to) == 0 && role == "":
		return item.Addressee{}, errors.New("a request needs an addressee: one or more identities, or one role its class declares")
	case role != "":
		if _, ok := c.Roles[role]; !ok {
			if len(c.Roles) == 0 {
				return item.Addressee{}, fmt.Errorf("request class %q declares no role, so it has no role %q (%s)", c.Name, role, c.File)
			}
			return item.Addressee{}, fmt.Errorf("request class %q declares no role %q; declared roles: %s", c.Name, role, strings.Join(c.RoleNames(), ", "))
		}
		return item.RoleAddressee(role), nil
	}
	ids := make([]string, 0, len(to))
	for _, i := range to {
		if i = strings.TrimSpace(i); i == "" {
			return item.Addressee{}, errors.New("an addressee identity is empty")
		}
		ids = append(ids, i)
	}
	return item.IdentityAddressee(ids), nil
}

func (c *RequestClass) Members(role string) []string { return c.Roles[role] }
