package agent

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/integration/common"
)

const configLockName = "config.lock"

func lockLookupEnv() []string {
	return append(config.TargetGitEnv(os.Environ()), gitfacts.UntrustedTreeEnv()...)
}

func configLockDirs(worktree string) ([]string, error) {
	gitDir, commonDir, err := gitfacts.Repo{Dir: worktree, Env: lockLookupEnv(), Untrusted: true}.GitDirs()
	if err != nil {
		return nil, err
	}
	if filepath.Clean(gitDir) == filepath.Clean(commonDir) {
		return []string{gitDir}, nil
	}
	return []string{gitDir, commonDir}, nil
}

var errNoRegistry = errors.New("no satelle home for the config.lock registry")

type registryError struct{ err error }

func (e *registryError) Error() string { return e.err.Error() }
func (e *registryError) Unwrap() error { return e.err }

func endConfigLocks(s *configLockSnapshot, trace *common.Log) {
	removed, left, errs := s.clear()
	for _, p := range removed {
		trace.Line("satelle: ", []byte("target config.lock removed: "+p))
	}
	for _, p := range left {
		trace.Line("satelle: ", []byte("target config.lock left for a live dispatch: "+p))
	}
	for _, err := range errs {
		trace.Line("satelle: ", []byte("target config.lock: "+err.Error()))
	}
}
