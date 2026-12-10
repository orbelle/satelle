package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkspaceTableIsRefused(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SATELLE_HOME", home)
	path := filepath.Join(home, GlobalConfigName)
	for _, body := range []string{
		"[workspace]\nrepos = [\"/a\", \"/b\"]\n",
		"[projects]\npaths = [\"/new\"]\n[workspace]\nrepos = [\"/old\"]\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		gc, err := LoadGlobal()
		if err == nil || !strings.Contains(err.Error(), "[workspace]") || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "[projects] paths") {
			t.Fatalf("%q: want a refusal naming [workspace], %s and [projects] paths; got %v", body, path, err)
		}
		if len(gc.Projects.Paths) != 0 {
			t.Fatalf("%q: refused config still yields projects %v", body, gc.Projects.Paths)
		}
	}
}

func TestProjectsTableLoads(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SATELLE_HOME", home)
	if err := os.WriteFile(filepath.Join(home, GlobalConfigName), []byte("[projects]\npaths = [\"/a\", \"/b\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gc, err := LoadGlobal()
	if err != nil || strings.Join(gc.Projects.Paths, ",") != "/a,/b" {
		t.Fatalf("loaded projects %v (%v)", gc.Projects.Paths, err)
	}
}

func TestUpgradeStartClean(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SATELLE_HOME", home)
	gc, err := LoadGlobal()
	if err != nil || len(gc.Upgrade.StartClean) != 0 {
		t.Fatalf("default start_clean %v (%v)", gc.Upgrade.StartClean, err)
	}
	if err := SaveGlobal(gc); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(home, GlobalConfigName))
	if !strings.Contains(string(b), "[upgrade]") || !strings.Contains(string(b), "start_clean = []") {
		t.Fatalf("a zero config renders:\n%s", b)
	}
	repo := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	gc.Upgrade.StartClean = []string{repo}
	if err := SaveGlobal(gc); err != nil {
		t.Fatal(err)
	}
	if err := SaveGlobalHostedServer("https://example.com"); err != nil {
		t.Fatal(err)
	}
	gc, _ = LoadGlobal()
	if len(gc.Upgrade.StartClean) != 1 || gc.Upgrade.StartClean[0] != repo {
		t.Fatalf("after the saves, start_clean = %v", gc.Upgrade.StartClean)
	}
	if clean, setting := gc.StartCleanFor(link); !clean || !strings.Contains(setting, "[upgrade] start_clean in ") {
		t.Errorf("a symlinked root: %v %q", clean, setting)
	}
	if clean, _ := gc.StartCleanFor(t.TempDir()); clean {
		t.Error("an unlisted root is start-clean")
	}
}

func TestSaveGlobalHerdrOnlyWhenSet(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SATELLE_HOME", home)
	if err := SaveGlobal(GlobalConfig{}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(home, GlobalConfigName))
	if strings.Contains(string(b), "herdr") {
		t.Fatalf("an unset herdr home renders:\n%s", b)
	}
	if err := SaveGlobal(GlobalConfig{Herdr: HerdrConfig{Home: "/srv/herdr"}}); err != nil {
		t.Fatal(err)
	}
	gc, err := LoadGlobal()
	if err != nil || gc.Herdr.Home != "/srv/herdr" {
		t.Fatalf("herdr home round trip = %q (%v)", gc.Herdr.Home, err)
	}
}

func TestWakeQueuesMatchesRepoRoot(t *testing.T) {
	repo := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	if got := (GlobalConfig{}).WakeQueues(repo); len(got) != 0 {
		t.Fatalf("no [[wake]] wakes %v", got)
	}
	gc := GlobalConfig{Wake: []WakeConfig{
		{Project: repo, Queue: "release"},
		{Project: t.TempDir(), Queue: "other"},
		{Project: link, Queue: "release"},
		{Project: link, Queue: "drift"},
	}}
	if got := gc.WakeQueues(link); strings.Join(got, ",") != "release,drift" {
		t.Fatalf("a symlinked root wakes %v, want release,drift", got)
	}
	if got := gc.WakeQueues(t.TempDir()); len(got) != 0 {
		t.Fatalf("another root wakes %v", got)
	}
}

func TestSaveGlobalKeepsCapacity(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SATELLE_HOME", home)
	if err := SaveGlobal(GlobalConfig{}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(home, GlobalConfigName))
	if !strings.Contains(string(b), "# workers = 4") || strings.Contains(string(b), "\nworkers =") {
		t.Fatalf("an unset ceiling renders more than the commented example:\n%s", b)
	}
	gc, err := LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := gc.Capacity.Ceiling(); ok {
		t.Fatalf("an unset ceiling reads as %d", n)
	}
	if err := SaveGlobal(GlobalConfig{Capacity: CapacityConfig{Workers: 3}}); err != nil {
		t.Fatal(err)
	}
	if gc, err = LoadGlobal(); err != nil {
		t.Fatal(err)
	}
	if err := SaveGlobal(gc); err != nil {
		t.Fatal(err)
	}
	if gc, err = LoadGlobal(); err != nil {
		t.Fatal(err)
	}
	if n, ok := gc.Capacity.Ceiling(); !ok || n != 3 {
		t.Fatalf("after load and save, ceiling %d %t, want 3", n, ok)
	}
	gc.Capacity.Workers = 0
	if err := SaveGlobal(gc); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(home, GlobalConfigName))
	if !strings.Contains(string(b), "# workers = 4") || strings.Contains(string(b), "\nworkers =") {
		t.Fatalf("a cleared ceiling left a live workers line:\n%s", b)
	}
	if gc, err = LoadGlobal(); err != nil {
		t.Fatal(err)
	}
	if n, ok := gc.Capacity.Ceiling(); ok {
		t.Fatalf("a cleared ceiling reads as %d", n)
	}
}

func TestCapacityWorkersBelowOneIsRefused(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SATELLE_HOME", home)
	path := filepath.Join(home, GlobalConfigName)
	for _, bad := range []string{"0", "-1"} {
		if err := os.WriteFile(path, []byte("[capacity]\nworkers = "+bad+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := LoadGlobal()
		if err == nil {
			t.Fatalf("[capacity] workers = %s loaded", bad)
		}
		for _, want := range []string{path, "[capacity] workers = " + bad} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("workers = %s: error %q does not name %q", bad, err, want)
			}
		}
	}
	if err := os.WriteFile(path, []byte("[capacity]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gc, err := LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := gc.Capacity.Ceiling(); ok {
		t.Fatalf("[capacity] with no workers key reads as ceiling %d", n)
	}
}

func TestSaveGlobalKeepsWake(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SATELLE_HOME", home)
	if err := SaveGlobal(GlobalConfig{}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(home, GlobalConfigName))
	if strings.Contains(string(b), "\n[[wake]]") || !strings.Contains(string(b), "# [[wake]]") {
		t.Fatalf("an empty wake list renders more than the commented example:\n%s", b)
	}
	repo := t.TempDir()
	want := []WakeConfig{{Project: repo, Queue: "release"}}
	if err := SaveGlobal(GlobalConfig{Wake: want, Herdr: HerdrConfig{Home: "/h"}}); err != nil {
		t.Fatal(err)
	}
	gc, err := LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveGlobal(gc); err != nil {
		t.Fatal(err)
	}
	gc, err = LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if len(gc.Wake) != 1 || gc.Wake[0] != want[0] || gc.Herdr.Home != "/h" {
		t.Fatalf("after load and save, wake %+v herdr %q", gc.Wake, gc.Herdr.Home)
	}
}

func TestLoadGlobalJudgeCooldown(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SATELLE_HOME", home)
	path := filepath.Join(home, GlobalConfigName)

	gc, err := LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if d, ok := gc.Judge.Cooldown(); ok {
		t.Fatalf("no [judge] reads as cooldown %v", d)
	}

	if err := os.WriteFile(path, []byte("[judge]\ncapacity_cooldown = \"25m\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if gc, err = LoadGlobal(); err != nil {
		t.Fatal(err)
	}
	if d, ok := gc.Judge.Cooldown(); !ok || d != 25*time.Minute {
		t.Fatalf("cooldown %v %t, want 25m", d, ok)
	}
	if err := SaveGlobal(gc); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "[judge]\ncapacity_cooldown = \"25m\"") {
		t.Fatalf("saved config lacks the cooldown:\n%s", b)
	}
	if gc, err = LoadGlobal(); err != nil {
		t.Fatal(err)
	}
	if d, ok := gc.Judge.Cooldown(); !ok || d != 25*time.Minute {
		t.Fatalf("after save, cooldown %v %t, want 25m", d, ok)
	}

	gc.Judge.CapacityCooldown = ""
	if err := SaveGlobal(gc); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if !strings.Contains(string(b), "# capacity_cooldown = \"10m\"") || strings.Contains(string(b), "\ncapacity_cooldown =") {
		t.Fatalf("an unset cooldown renders more than the commented example:\n%s", b)
	}

	for _, bad := range []string{"0s", "-1m", "soon"} {
		if err := os.WriteFile(path, []byte("[judge]\ncapacity_cooldown = \""+bad+"\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := LoadGlobal()
		if err == nil {
			t.Fatalf("capacity_cooldown = %s loaded", bad)
		}
		for _, want := range []string{path, "[judge] capacity_cooldown", bad} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("capacity_cooldown = %s: error %q does not name %q", bad, err, want)
			}
		}
	}
}

func TestConfigLockDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SATELLE_HOME", home)
	if dir, ok := ConfigLockDir(); !ok || dir != filepath.Join(home, "configlock") {
		t.Fatalf("ConfigLockDir() = %q, %v", dir, ok)
	}
	t.Setenv("SATELLE_HOME", "")
	if dir, ok := ConfigLockDir(); ok || dir != "" {
		t.Fatalf("ConfigLockDir() without SATELLE_HOME = %q, %v", dir, ok)
	}
}

func TestServiceSupervisor(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SATELLE_HOME", home)
	path := filepath.Join(home, GlobalConfigName)
	if err := os.WriteFile(path, []byte("[service]\nsupervisor = \"docker\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadGlobal()
	if err == nil {
		t.Fatal(`supervisor = "docker" loaded`)
	}
	for _, want := range []string{path, `[service] supervisor = "docker"`, "satelle settings set service.supervisor external"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
	for _, v := range []string{SupervisorSystemd, SupervisorLaunchd, SupervisorExternal} {
		if err := os.WriteFile(path, []byte("[service]\nsupervisor = \""+v+"\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gc, err := LoadGlobal()
		if err != nil {
			t.Fatalf("supervisor = %q: %v", v, err)
		}
		if gc.Service.External() != (v == SupervisorExternal) {
			t.Errorf("supervisor = %q: External() = %t", v, gc.Service.External())
		}
	}
	if err := os.WriteFile(path, []byte("[service]\nport = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if gc, err := LoadGlobal(); err != nil || gc.Service.Supervisor != "" || gc.Service.External() {
		t.Fatalf("absent supervisor: %+v %v", gc.Service, err)
	}
	if err := SaveGlobal(GlobalConfig{}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "# supervisor = \"external\"\n") || strings.Contains(string(b), "\nsupervisor =") {
		t.Fatalf("an unset supervisor renders more than the commented example:\n%s", b)
	}
	if err := SaveGlobal(GlobalConfig{Service: ServiceConfig{Supervisor: SupervisorExternal}}); err != nil {
		t.Fatal(err)
	}
	gc, err := LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveGlobal(gc); err != nil {
		t.Fatal(err)
	}
	if gc, err = LoadGlobal(); err != nil || !gc.Service.External() {
		t.Fatalf("external did not round-trip: %+v %v", gc.Service, err)
	}
	b, _ = os.ReadFile(path)
	head, _, _ := strings.Cut(string(b), "[projects]")
	if !strings.Contains(head, "\nsupervisor = \"external\"\n") {
		t.Fatalf("supervisor is not in the [service] table:\n%s", b)
	}
}
