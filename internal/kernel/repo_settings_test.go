package kernel

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func loadRepoSettings(t *testing.T, body string) (Settings, error) {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".satelle")
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, SettingsFile), body)
	return LoadSettings(root)
}

func TestRepoProvisionExcludeLoads(t *testing.T) {
	st, err := loadRepoSettings(t, "[repo]\nprovision_exclude = [\".satelle/\", \".claude/\", \"docs/notes.md\"]\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".satelle/", ".claude/", "docs/notes.md"}; !slices.Equal(st.Repo.ProvisionExclude, want) {
		t.Errorf("provision_exclude = %q, want %q", st.Repo.ProvisionExclude, want)
	}
	st, err = loadRepoSettings(t, "")
	if err != nil || len(st.Repo.ProvisionExclude) != 0 {
		t.Errorf("absent [repo]: %q %v, want no list compiled in", st.Repo.ProvisionExclude, err)
	}
}

func TestRepoBranchPrefixesLoad(t *testing.T) {
	st, err := loadRepoSettings(t, "[repo]\nbranch_prefixes = [\"feature/\", \"hotfix/\"]\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"feature/", "hotfix/"}; !slices.Equal(st.Repo.BranchPrefixes, want) {
		t.Errorf("branch_prefixes = %q, want %q", st.Repo.BranchPrefixes, want)
	}
	st, err = loadRepoSettings(t, "[repo]\nbranch_prefixes = [\"feat\", \"a b/\"]\n")
	if err != nil {
		t.Errorf("an unsafe prefix failed the load: %v; doctor and the gate report it instead", err)
	}
	if want := []string{"feat", "a b/"}; !slices.Equal(st.Repo.BranchPrefixes, want) {
		t.Errorf("branch_prefixes = %q, want %q", st.Repo.BranchPrefixes, want)
	}
	st, err = loadRepoSettings(t, "")
	if err != nil || len(st.Repo.BranchPrefixes) != 0 {
		t.Errorf("absent [repo]: %q %v, want no prefixes", st.Repo.BranchPrefixes, err)
	}
}

func TestRepoProvisionExcludeRefusesNonLiteralEntries(t *testing.T) {
	for _, bad := range []string{"/x", "!x", "-x", "#x", "a/../b", "./a", "a//b", "a*", "a b", ""} {
		_, err := loadRepoSettings(t, "[repo]\nprovision_exclude = [\"ok/\", "+strconv.Quote(bad)+"]\n")
		if err == nil {
			t.Errorf("%q: loaded, want a refusal", bad)
			continue
		}
		msg := err.Error()
		if !strings.Contains(msg, "[repo] provision_exclude: entry 2 ") {
			t.Errorf("%q: %v, want the entry's index", bad, err)
		}
		if bad != "" && strings.Contains(msg, bad) {
			t.Errorf("%q: the refusal quotes the value: %v", bad, err)
		}
	}
	if _, err := loadRepoSettings(t, "[repo]\nprovision_excludes = [\"x\"]\n"); err == nil || !strings.Contains(err.Error(), "unknown key repo.provision_excludes") {
		t.Errorf("unknown [repo] key: %v", err)
	}
}
