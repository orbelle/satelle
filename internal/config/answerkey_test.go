package config

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
	"testing"
)

func TestAnswerKey(t *testing.T) {
	home := t.TempDir()
	if got := AnswerKeyPath(home); got != filepath.Join(home, AnswerKeyFile) {
		t.Fatalf("AnswerKeyPath = %q", got)
	}
	if _, ok := ReadAnswerKey(home); ok {
		t.Fatal("ReadAnswerKey found a key before one was created")
	}
	k1, err := AnswerKey(home)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(k1) {
		t.Fatalf("key %q is not 64 hex characters", k1)
	}
	if k2, err := AnswerKey(home); err != nil || k2 != k1 {
		t.Fatalf("second AnswerKey = %q, %v; want %q", k2, err, k1)
	}
	if k, ok := ReadAnswerKey(home); !ok || k != k1 {
		t.Fatalf("ReadAnswerKey = %q, %v; want %q", k, ok, k1)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(AnswerKeyPath(home))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("key file mode %v, want 0600", fi.Mode().Perm())
		}
	}
	if _, err := AnswerKey(" "); err == nil {
		t.Fatal("AnswerKey with an empty home succeeded")
	}

	fresh := t.TempDir()
	keys := make([]string, 8)
	var wg sync.WaitGroup
	for i := range keys {
		wg.Add(1)
		go func() {
			defer wg.Done()
			k, err := AnswerKey(fresh)
			if err != nil {
				t.Error(err)
			}
			keys[i] = k
		}()
	}
	wg.Wait()
	for _, k := range keys {
		if k != keys[0] {
			t.Fatalf("concurrent first callers disagree: %v", keys)
		}
	}
}
