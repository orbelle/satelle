package cli

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
)

func TestSettingsPrintAndSet(t *testing.T) {
	isolate(t)
	t.Setenv(config.EnvServerEndpoint, "")
	out := must(t, "settings")
	if !strings.Contains(out, `service.port      ""  (in effect: 8787)`) {
		t.Errorf("settings:\n%s", out)
	}
	must(t, "settings", "set", "server", "https://example.test/")
	must(t, "settings", "set", "service.port", "9911")
	must(t, "settings", "set", "service.addr", "127.0.0.1")
	must(t, "settings", "set", "service.endpoint", "http://127.0.0.1:9911")
	g, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if g.Hosted.Server != "https://example.test" || g.Service.Port != 9911 || g.Service.Addr != "127.0.0.1" || g.Service.Endpoint != "http://127.0.0.1:9911" {
		t.Errorf("saved %+v", g)
	}
	out = must(t, "settings")
	if !strings.Contains(out, `service.port      "9911"`) || !strings.Contains(out, `server            "https://example.test"`) {
		t.Errorf("settings after set:\n%s", out)
	}
	must(t, "settings", "set", "service.port", "")
	if g, _ := config.LoadGlobal(); g.Service.ResolvePort() != config.DefaultWebPort {
		t.Errorf("an empty value left port %d", g.Service.Port)
	}
	for _, args := range [][]string{{"nope", "x"}, {"service.port", "99999"}, {"server", "not a url"}} {
		if _, err := run(t, "", append([]string{"settings", "set"}, args...)...); err == nil {
			t.Errorf("settings set %v was accepted", args)
		}
	}
}

func TestSettingsServiceSupervisor(t *testing.T) {
	isolate(t)
	if out := must(t, "settings"); !strings.Contains(out, "service.supervisor") {
		t.Errorf("settings does not list service.supervisor:\n%s", out)
	}
	must(t, "settings", "set", "service.supervisor", "external")
	g, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if !g.Service.External() {
		t.Fatalf("service.supervisor external saved %+v", g.Service)
	}
	before, err := os.ReadFile(config.GlobalConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	_, err = run(t, "", "settings", "set", "service.supervisor", "bogus")
	if err == nil || !strings.Contains(err.Error(), "systemd, launchd, external") {
		t.Fatalf("settings set service.supervisor bogus: %v", err)
	}
	if after, _ := os.ReadFile(config.GlobalConfigPath()); string(after) != string(before) {
		t.Errorf("a refused value rewrote config.toml:\n%s", after)
	}
	must(t, "settings", "set", "service.supervisor", "")
	b, err := os.ReadFile(config.GlobalConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`(?m)^supervisor\s*=`).Match(b) || !strings.Contains(string(b), `# supervisor = "external"`) {
		t.Errorf("a cleared supervisor left a live line:\n%s", b)
	}
}
