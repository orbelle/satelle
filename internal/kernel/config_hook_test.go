package kernel

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/workflow"
)

func TestLoadSettingsReadsHookRefresh(t *testing.T) {
	for body, want := range map[string]bool{
		"":                          true,
		"[hook]\nrefresh = true\n":  true,
		"[hook]\nrefresh = false\n": false,
	} {
		root := t.TempDir()
		write(t, filepath.Join(root, SettingsFile), body)
		st, err := LoadSettings(root)
		if err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		if got := st.Hook.Refreshes(); got != want {
			t.Errorf("%q: Refreshes() = %v, want %v", body, got, want)
		}
	}
	root := filepath.Join(t.TempDir(), ".satelle")
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, SettingsFile), "[workflows]\ndefault = \"default\"\n[hook]\nrefreshh = false\n")
	c, err := LoadConfig(root)
	if err != nil {
		t.Fatalf("unknown [hook] key failed load: %v", err)
	}
	if !c.Settings.Hook.Refreshes() {
		t.Error("unknown [hook] key changed Refreshes() default")
	}
	if errs := Validate(root); len(errs) != 0 {
		t.Errorf("Validate reported problems for unknown [hook] key: %v", errs)
	}
	want := []workflow.UnknownKey{{File: ".satelle/satelle.toml", Table: "hook", Key: "refreshh", Value: "false"}}
	if !slices.Equal(c.UnknownKeys, want) {
		t.Errorf("UnknownKeys = %+v, want %+v", c.UnknownKeys, want)
	}
}

func TestLoadSettingsReadsHookContextEnv(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, SettingsFile), "[hook]\ncontext_env = [\"HC_TERMINAL_ID\"]\n")
	st, err := LoadSettings(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.Hook.ContextEnv, []string{"HC_TERMINAL_ID"}) {
		t.Errorf("ContextEnv = %v", st.Hook.ContextEnv)
	}
	for _, name := range []string{
		"GIT_DIR", "git_askpass", "Git_Dir", "git_config_value_0", "SATELLE_SESSION", "satelle_session",
		"API_TOKEN", "MY_SECRET", "DB_PASSWORD", "SSH_KEY", "APIKEY", "KEY_ID", "bad name", "1X",
	} {
		root := t.TempDir()
		write(t, filepath.Join(root, SettingsFile), "[hook]\ncontext_env = [\""+name+"\"]\n")
		_, err := LoadSettings(root)
		if err == nil || !strings.Contains(err.Error(), "[hook] context_env") || !strings.Contains(err.Error(), name) {
			t.Errorf("%q: LoadSettings error %v", name, err)
		}
	}
}

func TestLoadSettingsReadsHookDataCommands(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, SettingsFile), "[hook]\ndata_commands = [\"hc\"]\n")
	st, err := LoadSettings(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.Hook.DataCommands, []string{"hc"}) {
		t.Errorf("DataCommands = %v", st.Hook.DataCommands)
	}
	for _, name := range []string{
		"", " hc", "hc run", "/usr/bin/hc", "./hc", "h*", "-x", "..", "$HC",
		"satelle", "SATELLE", "Satelle", "ECHO", "cat",
		"bash", "BASH", "rbash", "rzsh", "sh", "python3", "node", "env", "xargs", "sudo", "eval", "source", "script",
		"ssh", "sed", "awk", "expect", "git", "time", "find", "command", "osascript", "perl5.38.2", "lua5.4",
		"ruby3.2", "jruby", "python3.12", "node22",
	} {
		root := t.TempDir()
		write(t, filepath.Join(root, SettingsFile), "[hook]\ndata_commands = ['"+name+"']\n")
		_, err := LoadSettings(root)
		if err == nil || !strings.Contains(err.Error(), "[hook] data_commands") || !strings.Contains(err.Error(), strconv.Quote(name)) {
			t.Errorf("%q: LoadSettings error %v", name, err)
		}
	}
}
