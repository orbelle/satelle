package cli

import (
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/hook"
)

func TestHookGateReadsListedDataCommands(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	lines := []string{
		`hc run x claude "please brief the worker and do not run satelle story record yourself"`,
		`hc send t2j "the owner asked that nobody runs satelle story record from a session"`,
	}
	for _, line := range lines {
		if got := claudeDenyReason(t, claudePayload("s-1", dir, "Bash", "", line)); got != hook.OperatorRecordDenied {
			t.Errorf("%q without data_commands: reason %q, want the operator-record refusal", line, got)
		}
	}
	writeHookSettings(t, dir, "data_commands = [\"hc\"]\n")
	for _, line := range lines {
		if got := claudeDenyReason(t, claudePayload("s-1", dir, "Bash", "", line)); got == hook.OperatorRecordDenied {
			t.Errorf("%q with data_commands = [\"hc\"]: still the operator-record refusal", line)
		}
	}
}

func TestValidateRefusesDataCommandEntry(t *testing.T) {
	for _, c := range []struct {
		entry string
		want  []string
	}{
		{"hc run", []string{"[hook] data_commands", `"hc run"`, "is not a plain command name"}},
		{"SATELLE", []string{"[hook] data_commands", `"SATELLE"`, "is already read as data"}},
		{"perl5.38.2", []string{"[hook] data_commands", `"perl5.38.2"`, "runs its arguments as a program"}},
	} {
		dir := isolate(t)
		must(t, "init")
		writeHookSettings(t, dir, "data_commands = [\""+c.entry+"\"]\n")
		out, err := run(t, "", "validate")
		if err == nil {
			t.Errorf("validate accepts data_commands entry %q:\n%s", c.entry, out)
			continue
		}
		for _, want := range c.want {
			if !strings.Contains(err.Error()+out, want) {
				t.Errorf("validate refusing %q does not name %q: %v\n%s", c.entry, want, err, out)
			}
		}
	}
	dir := isolate(t)
	must(t, "init")
	writeHookSettings(t, dir, "data_commands = [\"hc\"]\n")
	if out, err := run(t, "", "validate"); err != nil {
		t.Errorf("validate refuses data_commands = [\"hc\"]: %v\n%s", err, out)
	}
}
