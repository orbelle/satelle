//go:build linux

package cli

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/config"
)

func TestJudgeCapacityCooldownSetting(t *testing.T) {
	isolate(t)
	must(t, "init")

	cooldown := func() time.Duration {
		t.Helper()
		k, _, err := openKernel()
		if err != nil {
			t.Fatal(err)
		}
		defer k.Close()
		return k.CapacityCooldown
	}
	if d := cooldown(); d != 0 {
		t.Fatalf("no config: kernel cooldown %v, want 0 (the 10m default)", d)
	}

	must(t, "settings", "set", "judge.capacity_cooldown", "25m")
	b, _ := os.ReadFile(config.GlobalConfigPath())
	if !strings.Contains(string(b), "[judge]\ncapacity_cooldown = \"25m\"") {
		t.Fatalf("config.toml lacks the cooldown:\n%s", b)
	}
	if out := must(t, "settings"); !regexp.MustCompile(`judge\.capacity_cooldown\s+"25m"`).MatchString(out) {
		t.Errorf("settings does not show the cooldown:\n%s", out)
	}
	if d := cooldown(); d != 25*time.Minute {
		t.Fatalf("kernel cooldown %v, want 25m", d)
	}

	must(t, "settings", "set", "judge.capacity_cooldown", "")
	if out := must(t, "settings"); !strings.Contains(out, `judge.capacity_cooldown ""  (in effect: 10m0s)`) {
		t.Errorf("a cleared cooldown does not show the default in effect:\n%s", out)
	}
	if b, _ := os.ReadFile(config.GlobalConfigPath()); regexp.MustCompile(`(?m)^capacity_cooldown =`).Match(b) {
		t.Errorf("a cleared cooldown left a live line:\n%s", b)
	}
	if d := cooldown(); d != 0 {
		t.Fatalf("cleared: kernel cooldown %v, want 0", d)
	}

	for _, bad := range []string{"-5m", "0s", "nope"} {
		out, err := run(t, "", "settings", "set", "judge.capacity_cooldown", "--", bad)
		if err == nil || !strings.Contains(err.Error(), strconv.Quote(bad)) {
			t.Errorf("settings set judge.capacity_cooldown %s: err %v, want a refusal naming the value\n%s", bad, err, out)
		}
	}
}
