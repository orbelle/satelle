package cli

import (
	"strings"
	"testing"
)

func TestPreferJudgeRefusals(t *testing.T) {
	isolate(t)
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"without --status", []string{"story", "set", "sto_1", "--title", "t", "--prefer-judge", "review=ra"}, "--prefer-judge applies only with --status"},
		{"malformed", []string{"story", "set", "sto_1", "--status", "done", "--prefer-judge", "review"}, "want <gate>=<binding>"},
		{"empty binding", []string{"story", "set", "sto_1", "--status", "done", "--prefer-judge", "review="}, "want <gate>=<binding>"},
		{"gate twice", []string{"story", "set", "sto_1", "--status", "done", "--prefer-judge", "review=ra", "--prefer-judge", "review=rb"}, "names gate review twice"},
	} {
		_, err := run(t, "", c.args...)
		if err == nil || ExitCodeOf(err) != ExitError || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: code %d err %v, want %q", c.name, ExitCodeOf(err), err, c.want)
		}
	}
}

func TestPreferJudgeHelpIsItsOwnParagraph(t *testing.T) {
	isolate(t)
	out := must(t, "story", "set", "--help")
	var para string
	for _, p := range strings.Split(out, "\n\n") {
		if strings.HasPrefix(strings.TrimSpace(p), "--prefer-judge <gate>=<binding>") {
			para = strings.Join(strings.Fields(p), " ")
		}
	}
	for _, want := range []string{
		"single-judge slot ([review.select.<gate>]",
		"separate from a panel",
		"never a model, level, skill or tool grant",
		"Without a preference the slot's configured order applies",
	} {
		if !strings.Contains(para, want) {
			t.Errorf("the --prefer-judge paragraph lacks %q:\n%s", want, para)
		}
	}
}
