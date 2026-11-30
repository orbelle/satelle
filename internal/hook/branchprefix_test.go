package hook

import (
	"strings"
	"testing"
)

func TestBranchPrefixProblem(t *testing.T) {
	for _, p := range []string{"feature/", "hotfix/", "team/feature/", "user@x/", "a+b/"} {
		if why := BranchPrefixProblem(p); why != "" {
			t.Errorf("%q: %s, want safe", p, why)
		}
	}
	for _, row := range []struct{ p, want string }{
		{"", "empty"},
		{"feature", "does not end in /"},
		{"-x/", "starts with -"},
		{"a//", "empty segment"},
		{"/a/", "empty segment"},
		{"a/../", "contains .."},
		{"a..b/", "contains .."},
		{"a b/", "whitespace"},
		{"a\t/", "whitespace"},
		{".x/", "starts with ."},
		{"a/.x/", "starts with ."},
		{"a$/", "a character other than"},
		{"a~/", "a character other than"},
		{"a:/", "a character other than"},
	} {
		if why := BranchPrefixProblem(row.p); !strings.Contains(why, row.want) {
			t.Errorf("%q: %q, want it to name %q", row.p, why, row.want)
		}
	}
}

func TestBranchItem(t *testing.T) {
	cfg := []string{"feature/", "hotfix/"}
	for _, row := range []struct {
		branch   string
		prefixes []string
		id       string
	}{
		{"sto_1", nil, "sto_1"},
		{"sto_1", cfg, "sto_1"},
		{"feature/sto_1", cfg, "sto_1"},
		{"hotfix/sto_2ab", cfg, "sto_2ab"},
		{"feature/team/sto_1", []string{"feature/", "feature/team/"}, "sto_1"},
		{"feature/team/sto_1", []string{"feature/team/", "feature/"}, "sto_1"},
	} {
		id, why := BranchItem(row.branch, row.prefixes)
		if why != "" || id != row.id {
			t.Errorf("%q with %q: (%q, %q), want %q", row.branch, row.prefixes, id, why, row.id)
		}
	}
	for _, row := range []struct {
		branch   string
		prefixes []string
		want     string
	}{
		{"feature/sto_1", nil, "feature/sto_1 is not an item id (<prefix>_<hex>)"},
		{"bugfix/sto_1", cfg, "neither an item id nor a configured [repo] branch_prefixes prefix (feature/, hotfix/)"},
		{"feature/sto_1x", cfg, "the configured prefix feature/ followed by sto_1x, not an item id"},
		{"feature/", cfg, "the configured prefix feature/ followed by , not an item id"},
		{"feature/sto_1/extra", cfg, "not an item id"},
		{"feature/feature/sto_1", cfg, "not an item id"},
		{"feat-sto_1", []string{"feat-"}, "branch prefix feat- in [repo] branch_prefixes is not a safe ref fragment: it does not end in /"},
		{"a//sto_1", []string{"a//"}, "not a safe ref fragment: it has an empty segment"},
	} {
		id, why := BranchItem(row.branch, row.prefixes)
		if id != "" || !strings.Contains(why, row.want) {
			t.Errorf("%q with %q: (%q, %q), want a refusal naming %q", row.branch, row.prefixes, id, why, row.want)
		}
	}
}

func TestPrefixedItem(t *testing.T) {
	for _, row := range []struct {
		branch   string
		prefixes []string
		id       string
		ok       bool
	}{
		{"feature/sto_1", []string{"feature/"}, "sto_1", true},
		{"feature/que_build", []string{"feature/"}, "que_build", true},
		{"feature/team/sto_1", []string{"feature/", "feature/team/"}, "sto_1", true},
		{"feature/", []string{"feature/"}, "", false},
		{"sto_1", []string{"feature/"}, "", false},
		{"que_build", []string{"que", "que_", "q"}, "", false},
		{"feat-sto_1", []string{"feat-"}, "", false},
		{"feature/sto_1", nil, "", false},
	} {
		id, ok := PrefixedItem(row.branch, row.prefixes)
		if id != row.id || ok != row.ok {
			t.Errorf("%q with %q: (%q, %v), want (%q, %v)", row.branch, row.prefixes, id, ok, row.id, row.ok)
		}
	}
}

func TestItemBranches(t *testing.T) {
	for _, row := range []struct {
		prefixes []string
		want     string
	}{
		{nil, "sto_1"},
		{[]string{"feature/", "hotfix/", "feature/", "bad-"}, "sto_1 feature/sto_1 hotfix/sto_1"},
	} {
		if got := strings.Join(ItemBranches("sto_1", row.prefixes), " "); got != row.want {
			t.Errorf("ItemBranches(%v) = %q, want %q", row.prefixes, got, row.want)
		}
	}
}
