package kernel

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

const partsRegistry = "[repos.web]\norigin = \"https://github.com/o/web\"\n" +
	"[repos.api]\norigin = \"https://github.com/o/api\"\n" +
	"[repos.self]\norigin = \"https://github.com/o/self\"\n" +
	"[repos.\"Bad Name\"]\norigin = \"https://github.com/o/bad\"\n"

func TestRegisteredParts(t *testing.T) {
	if got, err := RegisteredParts(nil); err != nil || got != nil {
		t.Errorf("nil body: %v %v", got, err)
	}
	got, err := RegisteredParts([]byte(partsRegistry))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"api", "web"}; !slices.Equal(got, want) {
		t.Errorf("RegisteredParts = %v, want %v", got, want)
	}
	if _, err := RegisteredParts([]byte("[repos.web]\nbogus = 1\n")); err == nil {
		t.Error("unknown key accepted")
	}
}

func writePartFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCommittedPartFiles(t *testing.T) {
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	data := filepath.Join(dir, ".satelle")
	const ref = "refs/remotes/origin/main"
	const name = "agy-permissions.json"
	writePartFile(t, filepath.Join(data, "README"), "x\n")
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "init")
	gittest.Git(t, dir, "update-ref", ref, "HEAD")
	if got, err := CommittedPartFiles(dir, ref, name); err != nil || got != nil {
		t.Errorf("no repos.toml: %v %v", got, err)
	}
	if got, err := PartFiles(data, name); err != nil || got != nil {
		t.Errorf("no working repos.toml: %v %v", got, err)
	}

	writePartFile(t, filepath.Join(data, reporeg.TrackedFile), partsRegistry)
	writePartFile(t, filepath.Join(data, PartsDir, "web", name), "web\n")
	writePartFile(t, filepath.Join(data, PartsDir, "ghost", name), "ghost\n")
	writePartFile(t, filepath.Join(data, PartsDir, "self", name), "self\n")
	writePartFile(t, filepath.Join(data, PartsDir, "api", "other.json"), "api\n")
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "parts")
	gittest.Git(t, dir, "update-ref", ref, "HEAD")
	writePartFile(t, filepath.Join(data, PartsDir, "api", name), "api working\n")

	want := []PartCopy{{Rel: ".satelle/repos/web/" + name, Body: []byte("web\n")}}
	got, err := CommittedPartFiles(dir, ref, name)
	if err != nil || len(got) != 1 || got[0].Rel != want[0].Rel || string(got[0].Body) != string(want[0].Body) {
		t.Errorf("CommittedPartFiles = %+v %v, want %+v", got, err, want)
	}
	got, err = PartFiles(data, name)
	if err != nil || len(got) != 2 || got[0].Rel != ".satelle/repos/api/"+name || string(got[0].Body) != "api working\n" || got[1].Rel != want[0].Rel {
		t.Errorf("PartFiles = %+v %v", got, err)
	}
}
