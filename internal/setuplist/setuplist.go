package setuplist

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/bobmcallan/satelle/internal/reporeg"
)

const Type = "workspace-setup"

const fence = "+++"

type Checklist struct {
	Type      string `toml:"type"`
	Workspace string `toml:"workspace"`
	Factory   Repo   `toml:"factory"`
	Repos     []Repo `toml:"repos"`
	Tools     []Tool `toml:"tools"`
}

type Repo struct {
	Name string `toml:"name"`
	reporeg.Entry
}

type Tool struct {
	Name  string `toml:"name"`
	Why   string `toml:"why"`
	Check string `toml:"check"`
}

func Parse(data []byte) (Checklist, error) {
	var c Checklist
	front, offset, err := split(data)
	if err != nil {
		return c, err
	}
	md, err := toml.Decode(front, &c)
	if err != nil {
		return Checklist{}, decodeError(err, offset)
	}
	if un := md.Undecoded(); len(un) > 0 {
		keys := make([]string, len(un))
		for i, k := range un {
			keys[i] = k.String()
		}
		return Checklist{}, fmt.Errorf("front matter: unknown key %s", strings.Join(keys, ", "))
	}
	if errs := c.problems(); len(errs) > 0 {
		return Checklist{}, errors.Join(errs...)
	}
	return c, nil
}

func split(data []byte) (front string, offset int, err error) {
	lines := strings.SplitAfter(string(data), "\n")
	if len(lines) == 0 || strings.TrimRight(lines[0], "\r\n") != fence {
		return "", 0, errors.New("front matter: the file does not open with a +++ line")
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], "\r\n") == fence {
			return strings.Join(lines[1:i], ""), 1, nil
		}
	}
	return "", 0, errors.New("front matter: no closing +++ line")
}

func decodeError(err error, offset int) error {
	var pe toml.ParseError
	if errors.As(err, &pe) && pe.Position.Line > 0 {
		msg := fmt.Sprintf("front matter: not valid TOML at line %d", pe.Position.Line+offset)
		if pe.LastKey != "" {
			msg += " (key " + pe.LastKey + ")"
		}
		return errors.New(msg)
	}
	if m := typeErrKey.FindStringSubmatch(err.Error()); m != nil {
		return fmt.Errorf("front matter: %s: a value of the wrong type", m[1])
	}
	return errors.New("front matter: not valid TOML or a value of the wrong type")
}

var typeErrKey = regexp.MustCompile(`\(last key "([^"]+)"\): (incompatible types|type mismatch)`)

func (c Checklist) problems() []error {
	var errs []error
	bad := func(field, format string, args ...any) {
		errs = append(errs, fmt.Errorf("front matter: %s: "+format, append([]any{field}, args...)...))
	}
	switch c.Type {
	case "":
		bad("type", "is required")
	case Type:
	default:
		bad("type", "is %q, not %s", c.Type, Type)
	}
	if reporeg.HasUnsafe(c.Workspace) {
		bad("workspace", "holds a control or format character")
	}
	if c.Factory.Name == "" && c.Factory.URL == "" && c.Factory.Base == "" {
		bad("factory", "is required")
	} else {
		c.Factory.problems("factory", bad)
	}
	seen := map[string]bool{}
	for i, r := range c.Repos {
		field := "repos[" + strconv.Itoa(i) + "]"
		r.problems(field, bad)
		switch {
		case r.Name == reporeg.Self:
			bad(field+".name", "%s names the factory itself; list only the repositories it registers", reporeg.Self)
		case seen[r.Name] && r.Name != "":
			bad(field+".name", "%s is repeated", r.Name)
		}
		seen[r.Name] = true
	}
	names := map[string]bool{}
	for i, t := range c.Tools {
		field := "tools[" + strconv.Itoa(i) + "]"
		switch {
		case t.Name == "":
			bad(field+".name", "is required")
		case reporeg.HasUnsafe(t.Name):
			bad(field+".name", "holds a control or format character")
		case names[t.Name]:
			bad("tools", "name %q is repeated", t.Name)
		}
		names[t.Name] = true
		if strings.TrimSpace(t.Check) == "" {
			bad(field+".check", "is required")
		}
	}
	return errs
}

func (r Repo) problems(field string, bad func(field, format string, args ...any)) {
	switch {
	case r.Name == "":
		bad(field+".name", "is required")
	case !reporeg.ValidName(r.Name):
		bad(field+".name", "%s is not a repository name (lower-case letters, digits, . _ -)", reporeg.Literal(r.Name))
	}
	switch {
	case r.URL == "":
		bad(field+".origin", "is required")
	case reporeg.CheckOrigin(field, r.URL) != nil:
		bad(field+".origin", "is not a plain ssh, scp-style or http(s) repository URL")
	}
	for key, set := range map[string]bool{"fetch": r.Fetch != "", "tier": r.Tier != "", "tags": len(r.Tags) > 0} {
		if set {
			bad(field+"."+key, "is not a checklist key")
		}
	}
	if reporeg.HasUnsafe(r.Base) {
		bad(field+".base", "holds a control or format character")
	}
}
