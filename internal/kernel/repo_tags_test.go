package kernel

import (
	"reflect"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/reporeg"
)

func TestReposTaggedAndRepoForTag(t *testing.T) {
	k := &Kernel{Repos: reporeg.Registry{Tracked: map[string]reporeg.Entry{
		"api":  {URL: "https://github.com/o/api", Tags: []string{"backend"}},
		"ops":  {URL: "https://github.com/o/ops", Tags: []string{"infra"}},
		"ops2": {URL: "https://github.com/o/ops2", Tags: []string{"infra"}},
		"bad":  {URL: "https://github.com/o/bad", Tags: []string{"edge", "Bad"}},
	}}}
	if got, err := k.RepoForTag("backend"); err != nil || got != "api" {
		t.Errorf("RepoForTag(backend) = %q, %v", got, err)
	}
	if got, err := k.ReposTagged("infra"); err != nil || !reflect.DeepEqual(got, []string{"ops", "ops2"}) {
		t.Errorf("ReposTagged(infra) = %v, %v", got, err)
	}
	if _, err := k.RepoForTag("infra"); err == nil || !strings.Contains(err.Error(), "several registered repositories: ops, ops2") {
		t.Errorf("RepoForTag(infra): %v", err)
	}
	if _, err := k.RepoForTag("frontend"); err == nil || !strings.Contains(err.Error(), "known tags: backend, infra)") {
		t.Errorf("RepoForTag(frontend): %v", err)
	}
	if _, err := k.ReposTagged("edge"); err == nil || !strings.Contains(err.Error(), "carries tag edge") {
		t.Errorf("an invalid entry matched its tag: %v", err)
	}
	if _, err := k.ReposTagged("x\x1by"); err == nil || !strings.Contains(err.Error(), "is not lower-case letters, digits and dashes") || strings.Contains(err.Error(), "\x1b") {
		t.Errorf("an invalid tag argument: %v", err)
	}
	none := &Kernel{Repos: reporeg.Registry{Tracked: map[string]reporeg.Entry{"web": {URL: "https://github.com/o/web"}}}}
	if _, err := none.RepoForTag("infra"); err == nil || !strings.Contains(err.Error(), "no registered repository carries a tag") {
		t.Errorf("no tags at all: %v", err)
	}
}
