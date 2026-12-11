package procgroup

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	helperEnv  = "PROCGROUP_TEST_HELPER"
	pidFileEnv = "PROCGROUP_TEST_PIDFILE"
)

func TestKillHelperProcess(t *testing.T) {
	switch os.Getenv(helperEnv) {
	case "sleeper":
		ownGroup()
		path := os.Getenv(pidFileEnv)
		if err := os.WriteFile(path+".tmp", []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			os.Exit(2)
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			os.Exit(2)
		}
		time.Sleep(60 * time.Second)
		os.Exit(0)
	case "parent":
		path := filepath.Join(os.Getenv(pidFileEnv), "sleeper")
		cmd := helperCommand("sleeper", path)
		if err := cmd.Start(); err != nil {
			os.Exit(2)
		}
		pid, err := waitPidFile(path, 5*time.Second)
		if err != nil {
			os.Exit(2)
		}
		fmt.Println(pid)
		time.Sleep(60 * time.Second)
		os.Exit(0)
	}
}

func helperCommand(role, pidFile string) *exec.Cmd {
	exe, err := os.Executable()
	if err != nil {
		exe = os.Args[0]
	}
	cmd := exec.Command(exe, "-test.run=^TestKillHelperProcess$")
	cmd.Env = append(os.Environ(), helperEnv+"="+role, pidFileEnv+"="+pidFile)
	return cmd
}

func waitPidFile(path string, within time.Duration) (int, error) {
	deadline := time.Now().Add(within)
	for {
		if b, err := os.ReadFile(path); err == nil {
			return strconv.Atoi(strings.TrimSpace(string(b)))
		}
		if time.Now().After(deadline) {
			return 0, fmt.Errorf("no pid in %s after %v", path, within)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestKillReachesDescendantsInTheirOwnGroup(t *testing.T) {
	cmd := helperCommand("parent", t.TempDir())
	Set(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("reading the sleeper pid: %v", err)
	}
	sleeper, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("sleeper pid %q: %v", line, err)
	}
	assertSeparateGroup(t, cmd.Process.Pid, sleeper)

	if err := Kill(cmd); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if l, _ := ProbeIdentity(sleeper); l == Gone {
			return
		}
		if time.Now().After(deadline) {
			if p, err := os.FindProcess(sleeper); err == nil {
				_ = p.Kill()
			}
			t.Fatalf("descendant %d in its own process group survived Kill", sleeper)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
