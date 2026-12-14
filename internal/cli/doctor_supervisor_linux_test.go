//go:build linux

package cli

import (
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/buildinfo"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/syncstate"
)

var supervised = buildinfo.Info{Name: "satelled", Version: "1.0.300", Commit: "aaaaaaaaaaaa", BuildTime: "t"}

func externalSupervisor(t *testing.T, port int) {
	t.Helper()
	if err := config.SaveGlobal(config.GlobalConfig{Service: config.ServiceConfig{Port: port, Supervisor: config.SupervisorExternal}}); err != nil {
		t.Fatal(err)
	}
}

func liveHealthz(t *testing.T, info buildinfo.Info) int {
	t.Helper()
	u, err := url.Parse(healthz(t, serving(info)))
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func deadPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return port
}

func recordDaemon(t *testing.T, g *goldenEnv, line string) {
	t.Helper()
	g.putDaemon(t)
	if err := buildinfo.Record(config.GlobalDir(), g.sat, line); err != nil {
		t.Fatal(err)
	}
}

func checked(rep doctorReport, check string) []doctorIssue {
	var out []doctorIssue
	for _, is := range rep.Issues {
		if is.Check == check {
			out = append(out, is)
		}
	}
	return out
}

func noTimerNote(t *testing.T, notes []string) {
	t.Helper()
	for _, n := range notes {
		if strings.HasPrefix(n, "versions: ") || strings.Contains(n, "satelle manages the sync timer") {
			t.Errorf("note %q under an external supervisor", n)
		}
	}
}

func namesNoManager(t *testing.T, is doctorIssue, words ...string) {
	t.Helper()
	for _, w := range words {
		if strings.Contains(is.Problem, w) || strings.Contains(is.Fix, w) {
			t.Errorf("%s issue names %q: %+v", is.Check, w, is)
		}
	}
}

func noSystemctl(t *testing.T, log string) {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(b) > 0 {
		t.Errorf("systemctl ran under an external supervisor:\n%s", b)
	}
}

func externalProject(t *testing.T, port int) (repo, string, string) {
	t.Helper()
	newMachine(t)
	stripSatelled(t)
	log := fakeSystemctl(t, "")
	externalSupervisor(t, port)
	r, root := thisRepoRoot(t)
	return r, root, log
}

func leftBySupervisor(t *testing.T, rep resolveReport, problem string) {
	t.Helper()
	for _, a := range rep.Actions {
		if a.Problem == problem {
			t.Errorf("acted on %q: %+v", problem, a)
		}
	}
	if !slices.ContainsFunc(rep.Left, func(l resolveLeft) bool { return l.Problem == problem && l.Why == leftSupervisor }) {
		t.Errorf("left %+v lacks %q with why %q", rep.Left, problem, leftSupervisor)
	}
}

func TestDoctorExternalSupervisorHealthy(t *testing.T) {
	t.Run("versions, satelled on disk", func(t *testing.T) {
		g := newGoldenEnv(t)
		externalSupervisor(t, liveHealthz(t, supervised))
		recordDaemon(t, g, supervised.String())
		rep, calls := goldenDoctor(t, g)
		if got := append(checked(rep, "versions"), checked(rep, "sync")...); len(got) != 0 {
			t.Errorf("issues %+v", got)
		}
		noTimerNote(t, rep.Notes)
		goldenCalls(t, "doctor", calls)
	})
	t.Run("versions, no satelled on this host", func(t *testing.T) {
		g := newGoldenEnv(t)
		externalSupervisor(t, liveHealthz(t, supervised))
		rep, calls := goldenDoctor(t, g)
		if got := append(checked(rep, "versions"), checked(rep, "sync")...); len(got) != 0 {
			t.Errorf("issues %+v", got)
		}
		noTimerNote(t, rep.Notes)
		goldenCalls(t, "doctor", calls)
	})
	t.Run("sync", func(t *testing.T) {
		r, root, log := externalProject(t, liveHealthz(t, supervised))
		if err := syncstate.RecordPass(config.GlobalDir(), root, syncstate.Pass{Store: "satelle.dev project p"}, time.Now()); err != nil {
			t.Fatal(err)
		}
		issues, notes := checkSync(t.Context(), &doctorInput{r: r})
		if len(issues) != 0 {
			t.Errorf("issues %+v", issues)
		}
		noTimerNote(t, notes)
		noSystemctl(t, log)
	})
	t.Run("sync, newer of the two", func(t *testing.T) {
		r, root, log := externalProject(t, liveHealthz(t, supervised))
		now := time.Now()
		if err := syncstate.RecordPass(config.GlobalDir(), root, syncstate.Pass{Store: "satelle.dev project p"}, now.Add(-5*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if err := syncstate.RecordTimerPass(config.GlobalDir(), root, "", now); err != nil {
			t.Fatal(err)
		}
		if issues, _ := checkSync(t.Context(), &doctorInput{r: r}); len(issues) != 0 {
			t.Errorf("issues %+v", issues)
		}
		noSystemctl(t, log)
	})
}

func TestDoctorExternalSupervisorSatelledDown(t *testing.T) {
	t.Run("not answering", func(t *testing.T) {
		g := newGoldenEnv(t)
		port := deadPort(t)
		externalSupervisor(t, port)
		recordDaemon(t, g, supervised.String())
		rep, calls := goldenDoctor(t, g)
		got := checked(rep, "versions")
		if len(got) != 1 {
			t.Fatalf("versions issues %+v, want one", got)
		}
		is := got[0]
		ep := "http://127.0.0.1:" + strconv.Itoa(port) + "/healthz"
		if !strings.Contains(is.Problem, "not answering at "+ep) || !strings.Contains(is.Problem, "supervisor") {
			t.Errorf("problem %q", is.Problem)
		}
		namesNoManager(t, is, "satelle.service", "dev.satelle", "launch agent", "unit", "satelle service")
		if is.Resolve != resolveSupervisor {
			t.Errorf("resolve %q, want %q", is.Resolve, resolveSupervisor)
		}
		goldenCalls(t, "doctor", calls)

		g.reset(t)
		res, _, _ := resolveJSON(t)
		calls = g.calls(t)
		leftBySupervisor(t, res, is.Problem)
		goldenCalls(t, "doctor --resolve", calls)

		g.reset(t)
		un := unattendedMachine(t.Context())
		if len(un.Actions) != 0 {
			t.Errorf("unattended acted: %+v", un.Actions)
		}
		leftBySupervisor(t, un, is.Problem)
		goldenCalls(t, "unattended", g.calls(t))
	})
	t.Run("build skew", func(t *testing.T) {
		g := newGoldenEnv(t)
		externalSupervisor(t, liveHealthz(t, supervised))
		recordDaemon(t, g, "satelled 1.0.299 (commit aaaaaaaaaaaa, built t)")
		rep, calls := goldenDoctor(t, g)
		got := checked(rep, "versions")
		if len(got) != 1 || !strings.HasPrefix(got[0].Problem, "the running satelled") || got[0].Fix != buildinfo.RestartSupervisor || got[0].Resolve != resolveSupervisor {
			t.Fatalf("versions issues %+v", got)
		}
		goldenCalls(t, "doctor", calls)

		g.reset(t)
		res, _, _ := resolveJSON(t)
		calls = g.calls(t)
		leftBySupervisor(t, res, got[0].Problem)
		goldenCalls(t, "doctor --resolve", calls)

		g.reset(t)
		un := unattendedMachine(t.Context())
		if len(un.Actions) != 0 {
			t.Errorf("unattended restarted: %+v", un.Actions)
		}
		leftBySupervisor(t, un, got[0].Problem)
		goldenCalls(t, "unattended", g.calls(t))
	})
}

func TestDoctorExternalSupervisorSyncStale(t *testing.T) {
	stale := func(t *testing.T, issues []doctorIssue, want ...string) {
		t.Helper()
		if len(issues) != 1 {
			t.Fatalf("sync issues %+v, want one", issues)
		}
		is := issues[0]
		for _, w := range append([]string{"the sync is not running"}, want...) {
			if !strings.Contains(is.Problem, w) {
				t.Errorf("problem %q lacks %q", is.Problem, w)
			}
		}
		namesNoManager(t, is, "satelle-sync", "timer", "satelle.service", "dev.satelle", "launch agent")
		if is.Resolve != resolveSupervisor {
			t.Errorf("resolve %q, want %q", is.Resolve, resolveSupervisor)
		}
	}
	t.Run("none recorded", func(t *testing.T) {
		r, _, log := externalProject(t, liveHealthz(t, supervised))
		if issues, _ := checkVersions(t.Context(), nil); len(issues) != 0 {
			t.Fatalf("satelled does not answer: %+v", issues)
		}
		issues, _ := checkSync(t.Context(), &doctorInput{r: r})
		stale(t, issues, "no automatic sync pass is recorded")
		noSystemctl(t, log)
	})
	t.Run("older than 2 minutes", func(t *testing.T) {
		r, root, log := externalProject(t, liveHealthz(t, supervised))
		at := time.Now().Add(-3 * time.Minute)
		if err := syncstate.RecordPass(config.GlobalDir(), root, syncstate.Pass{Store: "satelle.dev project p"}, at); err != nil {
			t.Fatal(err)
		}
		issues, _ := checkSync(t.Context(), &doctorInput{r: r})
		stale(t, issues, at.Local().Format("2006-01-02 15:04:05"))
		noSystemctl(t, log)
	})
	t.Run("within 2 minutes", func(t *testing.T) {
		r, root, log := externalProject(t, liveHealthz(t, supervised))
		if err := syncstate.RecordPass(config.GlobalDir(), root, syncstate.Pass{Store: "satelle.dev project p"}, time.Now().Add(-90*time.Second)); err != nil {
			t.Fatal(err)
		}
		if issues, _ := checkSync(t.Context(), &doctorInput{r: r}); len(issues) != 0 {
			t.Errorf("issues %+v", issues)
		}
		noSystemctl(t, log)
	})
	t.Run("exactly SyncFresh old", func(t *testing.T) {
		r, root, _ := externalProject(t, liveHealthz(t, supervised))
		now := time.Now()
		if err := syncstate.RecordPass(config.GlobalDir(), root, syncstate.Pass{Store: "satelle.dev project p"}, now.Add(-mirror.SyncFresh)); err != nil {
			t.Fatal(err)
		}
		if issues, _ := externalSync(&doctorInput{r: r}, now); len(issues) != 0 {
			t.Errorf("a pass exactly %s old is stale: %+v", mirror.SyncFresh, issues)
		}
	})
	t.Run("outside a project", func(t *testing.T) {
		g := newGoldenEnv(t)
		externalSupervisor(t, liveHealthz(t, supervised))
		issues, notes := checkSyncTimerOnly(t.Context(), nil)
		if issues != nil || notes != nil {
			t.Errorf("issues %+v notes %q", issues, notes)
		}
		goldenCalls(t, "sync", g.calls(t))
	})
}

func TestDoctorNoSupervisorChecksUnits(t *testing.T) {
	want := []doctorIssue{
		{Check: "versions", Problem: "satelled is installed but not answering at http://127.0.0.1:1/healthz", Fix: "satelle service restart", Resolve: resolveRestartService, Kind: kindVersionsDaemonNotAnswering, Repos: []string{}},
		{Check: "sync", Problem: "satelle-sync.timer is unknown", Fix: "satelle service install", Resolve: resolveInstallService, Kind: kindSyncTimerInactive, Repos: []string{}},
	}
	live := regexp.MustCompile(`(?m)^supervisor\s*=`)
	t.Run("absent", func(t *testing.T) {
		g := newGoldenEnv(t)
		g.install(t)
		gc, err := config.LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(config.GlobalConfigPath())
		if err != nil {
			t.Fatal(err)
		}
		if gc.Service.Supervisor != "" || live.Match(b) {
			t.Fatalf("install wrote a supervisor:\n%s", b)
		}
		rep, calls := goldenDoctor(t, g)
		if got := serviceIssues(rep); !sameIssues(got, want) {
			t.Errorf("issues %+v, want %+v", got, want)
		}
		goldenCalls(t, "doctor", calls, []string{"--user is-active satelle-sync.timer"})
	})
	t.Run("systemd", func(t *testing.T) {
		g := newGoldenEnv(t)
		g.install(t)
		gc, err := config.LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		gc.Service.Supervisor = config.SupervisorSystemd
		if err := config.SaveGlobal(gc); err != nil {
			t.Fatal(err)
		}
		rep, calls := goldenDoctor(t, g)
		if got := serviceIssues(rep); !sameIssues(got, want) {
			t.Errorf("issues %+v, want %+v", got, want)
		}
		goldenCalls(t, "doctor", calls, []string{"--user is-active satelle-sync.timer"})
	})
}

func TestDoctorHelpNamesExternalSupervisor(t *testing.T) {
	long := doctorCmd().Long
	for _, want := range []string{"checks that satelled answers on /healthz", "checks the age of the project's last automatic sync pass", "it installs and restarts nothing"} {
		if !strings.Contains(long, want) {
			t.Errorf("doctor help lacks %q", want)
		}
	}
}
