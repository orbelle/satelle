package hook

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

var expandedCommand = func() *regexp.Regexp {
	var wrappers []string
	plain := regexp.MustCompile(`^[a-z]+$`)
	for w := range shellOpaqueWords {
		if plain.MatchString(w) {
			wrappers = append(wrappers, w)
		}
	}
	slices.Sort(wrappers)
	const assign = `[A-Za-z_][A-Za-z0-9_]*=\S*`
	return regexp.MustCompile(`(?:^|[;&|(){}\n` + "`" + `'"]|\$\()\s*(?:` + assign + `\s+)*` +
		`(?:(?:` + strings.Join(wrappers, "|") + `)\s+(?:(?:-\S*|\d+|` + assign + `)\s+)*)*` +
		`(?:\$|` + "`" + `|(?:eval|source|\.)(?:\s|$))`)
}()

type commandDeny struct{ rule, noun, verb string }

func DeniedShell(command string, rules []string) (reason string, denied bool) {
	var denies []commandDeny
	for _, rule := range rules {
		noun, verb, ok := common.SatelleCommandDeny(rule)
		if !ok {
			return fmt.Sprintf("satelle: the deny rule %s is not a satelle <noun> <verb> rule this guard can decide, so the shell call is refused.", rule), true
		}
		denies = append(denies, commandDeny{rule, noun, verb})
	}
	pc := newProseCheck(DataCommands{})
	for _, d := range denies {
		v := operatorVerb{
			words: func(t []bashTok) bool { return nounVerbWords(t, d.noun, d.verb) },
			text:  nounVerbText(d.noun, d.verb),
		}
		if operatorCommand(command, 0, pc, v) {
			return fmt.Sprintf("satelle: a dispatched performer may not run satelle %s %s (denied by %s): a performer never moves an item itself; finish the work and answer, and satelle moves the item.", d.noun, d.verb, d.rule), true
		}
	}
	if !expandedCommand.MatchString(command) {
		return "", false
	}
	lower := strings.ToLower(command)
	names := func(d commandDeny) bool { return strings.Contains(lower, strings.ToLower(d.noun)) }
	slices.SortStableFunc(denies, func(a, b commandDeny) int {
		switch {
		case names(a) && !names(b):
			return -1
		case names(b) && !names(a):
			return 1
		}
		return 0
	})
	for _, d := range denies {
		verbWord := regexp.MustCompile(`(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(d.verb) + `([^A-Za-z0-9_]|$)`)
		if verbWord.MatchString(command) && (names(d) || strings.Contains(lower, "satelle")) {
			return fmt.Sprintf("satelle: a dispatched performer may not run a command whose name is an expansion or eval when the line names satelle %s %s (denied by %s); spell the command out.", d.noun, d.verb, d.rule), true
		}
	}
	return "", false
}
