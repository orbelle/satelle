package cli

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestContextEnvLines(t *testing.T) {
	long := strings.Repeat("a", 128)
	const name = "HC_TERMINAL_ID"
	const withheldLine = "env " + name + ": (withheld)\n"
	for _, c := range []struct {
		label    string
		names    []string
		env      map[string]string
		withheld []string
		want     string
	}{
		{label: "unset", names: []string{name}, env: map[string]string{}, want: ""},
		{label: "empty", names: []string{name}, env: map[string]string{name: ""}, want: ""},
		{label: "nil names", env: map[string]string{name: "t33"}, want: ""},
		{label: "one of two set", names: []string{"MUX_PANE_ID", name}, env: map[string]string{name: "t33"}, want: "env HC_TERMINAL_ID: t33\n"},
		{label: "duplicate", names: []string{name, name}, env: map[string]string{name: "t33"}, want: "env HC_TERMINAL_ID: t33\n"},
		{label: "two cases", names: []string{name, "hc_terminal_id"}, env: map[string]string{name: "t33", "hc_terminal_id": "t33"}, want: "env HC_TERMINAL_ID: t33\n"},
		{label: "over the cap", names: []string{name}, env: map[string]string{name: long + "a"}, want: withheldLine},
		{label: "space", names: []string{name}, env: map[string]string{name: "t3 3"}, want: withheldLine},
		{label: "semicolon", names: []string{name}, env: map[string]string{name: "t33;x"}, want: withheldLine},
		{label: "newline", names: []string{name}, env: map[string]string{name: "t33\nx"}, want: withheldLine},
		{label: "dollar", names: []string{name}, env: map[string]string{name: "t$33"}, want: withheldLine},
		{label: "non-ASCII", names: []string{name}, env: map[string]string{name: "café"}, want: withheldLine},
		{label: "withhold list", names: []string{name}, env: map[string]string{name: "t33"}, withheld: []string{name}, want: withheldLine},
		{label: "withhold list, other case", names: []string{name}, env: map[string]string{name: "t33"}, withheld: []string{"hc_terminal_id"}, want: withheldLine},
		{label: "url password", names: []string{name}, env: map[string]string{name: "http://user:password@host:8080"}, want: withheldLine},
		{label: "postgres url", names: []string{name}, env: map[string]string{name: "postgres://user:password@db/app"}, want: withheldLine},
		{label: "url token", names: []string{name}, env: map[string]string{name: "https://ghp0token@github.com"}, want: withheldLine},
		{label: "schemeless password", names: []string{name}, env: map[string]string{name: "user:pass@host"}, want: withheldLine},
		{label: "colon and slash before @", names: []string{name}, env: map[string]string{name: "a.b_c:d/e@f-1"}, want: withheldLine},
		{label: "schemeless authority token", names: []string{name}, env: map[string]string{name: "//ghp_exampletoken@github.com/org/repo"}, want: withheldLine},
		{label: "schemeless authority user", names: []string{name}, env: map[string]string{name: "//user@host"}, want: withheldLine},
		{label: "128 characters", names: []string{name}, env: map[string]string{name: long}, want: "env HC_TERMINAL_ID: " + long + "\n"},
		{label: "plain", names: []string{name}, env: map[string]string{name: "t33"}, want: "env HC_TERMINAL_ID: t33\n"},
		{label: "plain @", names: []string{name}, env: map[string]string{name: "t33@host"}, want: "env HC_TERMINAL_ID: t33@host\n"},
		{label: "port", names: []string{name}, env: map[string]string{name: "host:8080"}, want: "env HC_TERMINAL_ID: host:8080\n"},
		{label: "every punctuation after @", names: []string{name}, env: map[string]string{name: "a.b_c@d/e:f-1"}, want: "env HC_TERMINAL_ID: a.b_c@d/e:f-1\n"},
	} {
		lookup := func(n string) (string, bool) { v, ok := c.env[n]; return v, ok }
		got := contextEnvLines(c.names, lookup, c.withheld)
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.label, got, c.want)
		}
		if strings.HasSuffix(c.want, "(withheld)\n") {
			if v := c.env[name]; v != "" && strings.Contains(got, v) {
				t.Errorf("%s: the value %q reached the output %q", c.label, v, got)
			}
		}
	}
}

func contextEnvFix(t *testing.T, value string, configured bool) string {
	t.Helper()
	dir := isolate(t)
	must(t, "init")
	if configured {
		writeHookSettings(t, dir, "context_env = [\"HC_TERMINAL_ID\"]\n")
	}
	t.Setenv("HC_TERMINAL_ID", value)
	return dir
}

func contextEnvOutputs(t *testing.T, dir string) map[string]string {
	t.Helper()
	payload := fmt.Sprintf(`{"session_id":"s-env","cwd":%q}`, dir)
	out := map[string]string{}
	for _, verb := range []string{"context", "prompt"} {
		raw, err := run(t, payload, "hook", verb, "--harness", "claude")
		if err != nil {
			t.Fatalf("hook %s: %v\n%s", verb, err, raw)
		}
		out[verb] = hookText(raw)
	}
	return out
}

func hasLine(text, line string) bool {
	return slices.Contains(strings.Split(text, "\n"), line)
}

func TestHookContextPrintsContextEnv(t *testing.T) {
	dir := contextEnvFix(t, "t33", true)
	if text := contextEnvOutputs(t, dir)["context"]; !hasLine(text, "env HC_TERMINAL_ID: t33") {
		t.Errorf("session-start context lacks the env line:\n%s", text)
	}
}

func TestHookPromptPrintsContextEnv(t *testing.T) {
	dir := contextEnvFix(t, "t33", true)
	if text := contextEnvOutputs(t, dir)["prompt"]; !hasLine(text, "env HC_TERMINAL_ID: t33") {
		t.Errorf("prompt context lacks the env line:\n%s", text)
	}
}

func TestHookContextEnvAbsent(t *testing.T) {
	dir := contextEnvFix(t, "", true)
	for verb, text := range contextEnvOutputs(t, dir) {
		if strings.Contains(text, "env HC_TERMINAL_ID") {
			t.Errorf("hook %s prints an empty variable:\n%s", verb, text)
		}
	}
	dir = contextEnvFix(t, "t33", false)
	for verb, text := range contextEnvOutputs(t, dir) {
		for _, l := range strings.Split(text, "\n") {
			if strings.HasPrefix(l, "env ") {
				t.Errorf("hook %s prints an env line with no context_env: %q", verb, l)
			}
		}
	}
}

func TestHookContextEnvWithholdsValue(t *testing.T) {
	for value, secret := range map[string]string{
		"t33; rm -rf x":           "rm -rf",
		"http://u:s3cretpass@h:1": "s3cretpass",
		"//tok3n@h/x":             "tok3n",
	} {
		dir := contextEnvFix(t, value, true)
		for verb, text := range contextEnvOutputs(t, dir) {
			if !hasLine(text, "env HC_TERMINAL_ID: (withheld)") {
				t.Errorf("hook %s with %q lacks the withheld line:\n%s", verb, value, text)
			}
			if strings.Contains(text, secret) {
				t.Errorf("hook %s with %q prints %q:\n%s", verb, value, secret, text)
			}
		}
	}
}

func TestValidateRefusesWithheldContextEnv(t *testing.T) {
	for _, name := range []string{"GIT_DIR", "SATELLE_SESSION", "DEPLOY_KEY", "git_askpass"} {
		dir := isolate(t)
		must(t, "init")
		writeHookSettings(t, dir, fmt.Sprintf("context_env = [%q]\n", name))
		out, err := run(t, "", "validate")
		if err == nil {
			t.Errorf("validate accepts context_env %s:\n%s", name, out)
			continue
		}
		for _, want := range []string{"[hook] context_env", name} {
			if !strings.Contains(err.Error()+out, want) {
				t.Errorf("validate refusing %s does not name %q: %v\n%s", name, want, err, out)
			}
		}
	}
}
