package hook

import (
	"strings"
	"testing"
)

var performerRules = []string{"Bash(satelle story set:*)", "Bash(satelle task set:*)", "Bash(satelle execution set:*)"}

func TestDeniedShellRefusesTheLiteralForms(t *testing.T) {
	var forms []string
	for _, f := range editGateDenyForms("") {
		forms = append(forms, f)
		if strings.Contains(f, "story") {
			forms = append(forms, strings.ReplaceAll(f, "story", "task"))
		}
	}
	forms = append(forms,
		"satelle execution set ex_1 --status done",
		"sh -c 'satelle story set sto_1'",
		"env satelle story set sto_1",
	)
	for _, f := range forms {
		reason, denied := DeniedShell(f, performerRules)
		if !denied {
			t.Errorf("not denied: %q", f)
			continue
		}
		if !strings.Contains(reason, "may not run") || !strings.Contains(reason, "denied by Bash(satelle ") {
			t.Errorf("%q: reason %q", f, reason)
		}
	}
}

func TestDeniedShellNamesTheRuleThatMatched(t *testing.T) {
	for cmd, rule := range map[string]string{
		"satelle story set sto_1 --status done":      "Bash(satelle story set:*)",
		"satelle task set t_1 --status done":         "Bash(satelle task set:*)",
		"satelle execution set ex_1 --status done":   "Bash(satelle execution set:*)",
		`CMD="satelle task"; $CMD set t_1`:           "Bash(satelle task set:*)",
		"timeout 5 satelle execution set ex_1 --x y": "Bash(satelle execution set:*)",
	} {
		reason, denied := DeniedShell(cmd, performerRules)
		if !denied || !strings.Contains(reason, "denied by "+rule) {
			t.Errorf("%q: denied=%v reason %q, want it to name %s", cmd, denied, reason, rule)
		}
	}
}

func TestDeniedShellRefusesNonLiteralCommandWords(t *testing.T) {
	for _, f := range []string{
		`CMD="satelle story"; $CMD set sto_1`,
		`a=sat; ${a}elle story set sto_1`,
		`sh -c 'a=sat; ${a}elle story set sto_1'`,
		`bash -c "CMD='satelle task'; \$CMD set t_1"`,
		`eval "satelle story set sto_1"`,
		"`echo satelle` story set sto_1",
		`CMD=satelle; env X=1 $CMD story set sto_1`,
	} {
		reason, denied := DeniedShell(f, performerRules)
		if !denied {
			t.Errorf("not denied: %q", f)
			continue
		}
		if !strings.Contains(reason, "may not run") {
			t.Errorf("%q: reason %q", f, reason)
		}
	}
}

func TestDeniedShellLetsOtherCommandsRun(t *testing.T) {
	for _, f := range []string{
		"satelle story get sto_1",
		"satelle story create --title t --body b",
		"satelle story attach sto_1 --name set --file f",
		`echo "satelle story set sto_1"`,
		`git commit -m "satelle story set guard"`,
		`grep -rn "satelle story set" internal/`,
		"go test ./...",
		"$(go env GOPATH)/bin/golangci-lint run",
		`eval "$(ssh-agent)"`,
		`satelle story get "$ID"`,
		"cat $HOME/.satelle/settings.toml",
		`set -e; "$GOBIN"/tool run`,
	} {
		if reason, denied := DeniedShell(f, performerRules); denied {
			t.Errorf("denied %q: %s", f, reason)
		}
	}
}

func TestDeniedShellRefusesARuleItCannotDecide(t *testing.T) {
	reason, denied := DeniedShell("go test ./...", []string{"Bash(git push:*)"})
	if !denied || !strings.Contains(reason, "Bash(git push:*)") {
		t.Errorf("denied=%v reason %q", denied, reason)
	}
}
