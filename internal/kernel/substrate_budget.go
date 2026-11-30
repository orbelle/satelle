package kernel

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/bobmcallan/satelle/internal/config"
)

const (
	SubstrateGate         = "gate"
	SubstrateSessionStart = "session-start"

	BudgetOver           = "over"
	BudgetAboveException = "above_exception"
	BudgetExcepted       = "excepted"
	BudgetRemovable      = "removable"
)

type SubstrateSettings struct {
	SkillBytes        *int64               `toml:"skill_bytes"`
	PrincipleBytes    *int64               `toml:"principle_bytes"`
	GateBytes         *int64               `toml:"gate_bytes"`
	SessionStartBytes *int64               `toml:"session_start_bytes"`
	Exceptions        []SubstrateException `toml:"exception"`
}

type SubstrateException struct {
	Subject string `toml:"subject"`
	Bytes   int64  `toml:"bytes"`
}

type SubstrateMeasure struct {
	Kind    string
	Subject string
	Bytes   int64
}

type BudgetFinding struct {
	Verdict   string `json:"verdict"`
	Kind      string `json:"kind,omitempty"`
	Subject   string `json:"subject"`
	Bytes     int64  `json:"bytes"`
	Limit     int64  `json:"limit,omitempty"`
	Exception int64  `json:"exception,omitempty"`
	Key       string `json:"key,omitempty"`
}

type substrateLimit struct {
	kind string
	key  string
	v    *int64
}

func (s SubstrateSettings) limits() []substrateLimit {
	return []substrateLimit{
		{SubstrateSkill, "skill_bytes", s.SkillBytes},
		{SubstratePrinciple, "principle_bytes", s.PrincipleBytes},
		{SubstrateGate, "gate_bytes", s.GateBytes},
		{SubstrateSessionStart, "session_start_bytes", s.SessionStartBytes},
	}
}

func (s SubstrateSettings) limitOf(kind string) (string, *int64) {
	for _, l := range s.limits() {
		if l.kind == kind {
			return l.key, l.v
		}
	}
	return "", nil
}

func (s SubstrateSettings) Enabled() bool {
	for _, l := range s.limits() {
		if l.v != nil {
			return true
		}
	}
	return false
}

func (s SubstrateSettings) problems() []error {
	var errs []error
	for _, l := range s.limits() {
		if l.v != nil && *l.v <= 0 {
			errs = append(errs, fmt.Errorf("%s: [substrate] %s = %d is not a positive byte count; leave the key out for no budget", config.ConfigName, l.key, *l.v))
		}
	}
	seen := map[string]bool{}
	for i, e := range s.Exceptions {
		if e.Subject == "" {
			errs = append(errs, fmt.Errorf("%s: [[substrate.exception]] %d: names no subject", config.ConfigName, i+1))
			continue
		}
		if e.Bytes <= 0 {
			errs = append(errs, fmt.Errorf("%s: [[substrate.exception]] %d (%s): bytes = %d is not a positive byte count", config.ConfigName, i+1, e.Subject, e.Bytes))
		}
		if seen[e.Subject] {
			errs = append(errs, fmt.Errorf("%s: [[substrate.exception]] %s is listed twice", config.ConfigName, e.Subject))
		}
		seen[e.Subject] = true
	}
	return errs
}

func (s SubstrateSettings) Check(ms []SubstrateMeasure) []BudgetFinding {
	if !s.Enabled() {
		return nil
	}
	exc := map[string]int64{}
	for _, e := range s.Exceptions {
		exc[e.Subject] = e.Bytes
	}
	measured := map[string]SubstrateMeasure{}
	var out []BudgetFinding
	for _, m := range ms {
		measured[m.Subject] = m
		key, lim := s.limitOf(m.Kind)
		if lim == nil {
			continue
		}
		e, has := exc[m.Subject]
		f := BudgetFinding{Kind: m.Kind, Subject: m.Subject, Bytes: m.Bytes, Limit: *lim, Key: key}
		if has {
			f.Exception = e
		}
		switch {
		case m.Bytes <= *lim && has:
			f.Verdict = BudgetRemovable
		case m.Bytes <= *lim:
			continue
		case !has:
			f.Verdict = BudgetOver
		case m.Bytes > e:
			f.Verdict = BudgetAboveException
		default:
			f.Verdict = BudgetExcepted
		}
		out = append(out, f)
	}
	for _, e := range s.Exceptions {
		m, ok := measured[e.Subject]
		if !ok {
			out = append(out, BudgetFinding{Verdict: BudgetRemovable, Subject: e.Subject, Exception: e.Bytes})
			continue
		}
		if key, lim := s.limitOf(m.Kind); lim == nil {
			out = append(out, BudgetFinding{Verdict: BudgetRemovable, Kind: m.Kind, Subject: e.Subject, Bytes: m.Bytes, Exception: e.Bytes, Key: key})
		}
	}
	slices.SortFunc(out, func(a, b BudgetFinding) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Subject, b.Subject))
	})
	return out
}

func (f BudgetFinding) Refused() bool {
	return f.Verdict == BudgetOver || f.Verdict == BudgetAboveException
}

func (f BudgetFinding) String() string {
	switch f.Verdict {
	case BudgetOver:
		return fmt.Sprintf("%s: %s is %d bytes, over its limit of %d bytes ([substrate] %s)", f.Subject, f.Kind, f.Bytes, f.Limit, f.Key)
	case BudgetAboveException:
		return fmt.Sprintf("%s: %s is %d bytes, above its exception of %d bytes ([[substrate.exception]]); its limit is %d bytes ([substrate] %s)", f.Subject, f.Kind, f.Bytes, f.Exception, f.Limit, f.Key)
	case BudgetExcepted:
		return fmt.Sprintf("%s: %s is %d bytes, over its limit of %d bytes ([substrate] %s), held by its exception of %d bytes", f.Subject, f.Kind, f.Bytes, f.Limit, f.Key, f.Exception)
	}
	prefix := fmt.Sprintf("%s: exception of %d bytes is removable: ", f.Subject, f.Exception)
	switch {
	case f.Kind == "":
		return prefix + "it names no file or load the substrate report measures"
	case f.Limit == 0:
		return prefix + fmt.Sprintf("[substrate] %s is not set", f.Key)
	}
	return prefix + fmt.Sprintf("%s is %d bytes, within its limit of %d bytes", f.Kind, f.Bytes, f.Limit)
}
