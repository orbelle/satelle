package reporeg

import (
	"os"
	"path/filepath"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gitfacts"
)

const (
	SubstrateUnchecked = "unchecked"
	SubstrateNone      = "none"
	SubstrateTracked   = "tracked"
	SubstrateLeftover  = "leftover"
)

type Substrate struct {
	State string
	Base  string
	Dir   string
}

func OwnSubstrate(checkout string, e Entry, env []string) Substrate {
	s := Substrate{State: SubstrateUnchecked, Base: e.BaseBranch(), Dir: filepath.Join(checkout, config.DefaultDataDir)}
	ref, ok := e.RemoteBaseRef()
	if !ok {
		return s
	}
	entries, err := gitfacts.Repo{Dir: checkout, Env: env, Untrusted: true}.TreeAt(ref, config.DefaultDataDir)
	if err != nil {
		return s
	}
	for _, t := range entries {
		if t.Path == config.DefaultDataDir && t.Type == "tree" {
			s.State = SubstrateTracked
			return s
		}
	}
	if st, err := os.Stat(s.Dir); err == nil && st.IsDir() {
		s.State = SubstrateLeftover
		return s
	}
	s.State = SubstrateNone
	return s
}
