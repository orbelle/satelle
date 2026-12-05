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
	Accept *[]string           `toml:"accept"`
	Roles  map[string][]string `toml:"roles"`
	Act    *RequestAct         `toml:"act"`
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

func (c *RequestClass) DeclaresAct() bool {
	return c != nil && c.Act != nil
}

func (c *RequestClass) AcceptedKinds() []string {
	if c.Accept == nil {
		return []string{item.AcceptPerson}
	}
	return slices.Clone(*c.Accept)
}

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
	if c.Accept != nil {
		kinds := strings.Join(item.AcceptKinds, ", ")
		if len(*c.Accept) == 0 {
			bad("accept is empty; answer kinds: %s", kinds)
		}
		seen := map[string]bool{}
		for _, k := range *c.Accept {
			switch {
			case !slices.Contains(item.AcceptKinds, k):
				bad("accept %q is not an answer kind; answer kinds: %s", k, kinds)
			case seen[k]:
				bad("accept lists %q more than once; answer kinds: %s", k, kinds)
			}
			seen[k] = true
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
