package hook

import (
	"slices"
	"strings"
	"unicode"

	"github.com/bobmcallan/satelle/internal/reporeg"
)

func BranchPrefixProblem(p string) string {
	switch {
	case p == "":
		return "it is empty"
	case strings.IndexFunc(p, unicode.IsSpace) >= 0:
		return "it contains whitespace"
	case !reporeg.ShellSafePath(p):
		return "it holds a character other than letters, digits and . _ / + @ -"
	case strings.HasPrefix(p, "-"):
		return "it starts with -"
	case !strings.HasSuffix(p, "/"):
		return "it does not end in /"
	}
	for _, s := range strings.Split(strings.TrimSuffix(p, "/"), "/") {
		switch {
		case s == "":
			return "it has an empty segment"
		case strings.Contains(s, ".."):
			return "it contains .."
		case strings.HasPrefix(s, "."):
			return "a segment starts with ."
		}
	}
	return ""
}

func longestPrefix(branch string, prefixes []string, safeOnly bool) (string, bool) {
	best, found := "", false
	for _, p := range prefixes {
		if p == "" || !strings.HasPrefix(branch, p) || len(p) <= len(best) && found {
			continue
		}
		if safeOnly && BranchPrefixProblem(p) != "" {
			continue
		}
		best, found = p, true
	}
	return best, found
}

func BranchItem(branch string, prefixes []string) (id, why string) {
	if itemIDShape.MatchString(branch) {
		return branch, ""
	}
	p, ok := longestPrefix(branch, prefixes, false)
	switch {
	case !ok && len(prefixes) == 0:
		return "", branch + " is not an item id (<prefix>_<hex>)"
	case !ok:
		return "", branch + " is neither an item id nor a configured [repo] branch_prefixes prefix (" + strings.Join(prefixes, ", ") + ") followed by one"
	}
	if problem := BranchPrefixProblem(p); problem != "" {
		return "", "branch prefix " + p + " in [repo] branch_prefixes is not a safe ref fragment: " + problem + "; satelle doctor reports it"
	}
	rest := strings.TrimPrefix(branch, p)
	if !itemIDShape.MatchString(rest) {
		return "", branch + " is the configured prefix " + p + " followed by " + rest + ", not an item id"
	}
	return rest, ""
}

func PrefixedItem(branch string, prefixes []string) (string, bool) {
	p, ok := longestPrefix(branch, prefixes, true)
	if !ok || len(branch) == len(p) {
		return "", false
	}
	return strings.TrimPrefix(branch, p), true
}

func ItemBranches(id string, prefixes []string) []string {
	out := []string{id}
	for _, p := range prefixes {
		if BranchPrefixProblem(p) != "" {
			continue
		}
		if b := p + id; !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	return out
}
