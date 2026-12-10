//go:build !windows

package scripts_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const fakeReleaseGh = `#!/usr/bin/env bash
d=$FAKE_DIR
printf '%s\n' "$*" >>"$d/gh.log"
case "$1 $2" in
"release view")
  for f in "$d"/assets/*; do
    [ -f "$f" ] || continue
    printf '%s\t%s\n' "$(basename "$f")" "$(wc -c <"$f" | tr -d ' ')"
  done
  ;;
"release download")
  shift 3
  pattern= dir=
  while [ $# -gt 0 ]; do
    case "$1" in
    --pattern) pattern=$2; shift 2 ;;
    --dir) dir=$2; shift 2 ;;
    *) shift ;;
    esac
  done
  cp "$d/assets/$pattern" "$dir/$pattern"
  ;;
"release upload")
  file=$4
  name=$(basename "$file")
  modes="$d/mode-$name"
  mode=ok
  if [ -s "$modes" ]; then
    mode=$(head -n 1 "$modes")
    tail -n +2 "$modes" >"$modes.next" && mv "$modes.next" "$modes"
  fi
  case "$mode" in
  ok) cp "$file" "$d/assets/$name" ;;
  store-504) cp "$file" "$d/assets/$name"; echo "HTTP 504: Gateway Timeout" >&2; exit 1 ;;
  store-422) cp "$file" "$d/assets/$name"; echo "HTTP 422: Validation Failed (ReleaseAsset.name already exists)" >&2; exit 1 ;;
  short-504) head -c 3 "$file" >"$d/assets/$name"; echo "HTTP 504: Gateway Timeout" >&2; exit 1 ;;
  fail-504) echo "HTTP 504: Gateway Timeout" >&2; exit 1 ;;
  esac
  ;;
*)
  echo "fake gh: unexpected $*" >&2
  exit 3
  ;;
esac
`

const uploadTag = "v1.0.303"

type uploadSandbox struct {
	t     *testing.T
	fake  string
	files []string
	path  string
}

func newUploadSandbox(t *testing.T, names ...string) *uploadSandbox {
	t.Helper()
	root := t.TempDir()
	s := &uploadSandbox{t: t, fake: filepath.Join(root, "fake")}
	bin := filepath.Join(root, "bin")
	art := filepath.Join(root, "artifacts")
	for _, d := range []string{bin, art, filepath.Join(s.fake, "assets")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fakeReleaseGh), 0o755); err != nil {
		t.Fatal(err)
	}
	s.path = bin + string(os.PathListSeparator) + os.Getenv("PATH")
	for _, n := range names {
		p := filepath.Join(art, n)
		if err := os.WriteFile(p, []byte("built bytes of "+n+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		s.files = append(s.files, p)
	}
	return s
}

func (s *uploadSandbox) modes(name string, modes ...string) {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.fake, "mode-"+name), []byte(strings.Join(modes, "\n")+"\n"), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *uploadSandbox) seed(name, body string) {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.fake, "assets", name), []byte(body), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *uploadSandbox) run(env ...string) (string, string, int) {
	s.t.Helper()
	cmd := exec.Command("bash", append([]string{"release-upload.sh", uploadTag}, s.files...)...)
	cmd.Env = append(os.Environ(), append([]string{"PATH=" + s.path, "FAKE_DIR=" + s.fake, "RELEASE_UPLOAD_DELAY=0"}, env...)...)
	var out, errb strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			s.t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return out.String(), errb.String(), code
}

func (s *uploadSandbox) log() []string {
	s.t.Helper()
	b, err := os.ReadFile(filepath.Join(s.fake, "gh.log"))
	if err != nil {
		s.t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (s *uploadSandbox) uploads(name string) int {
	s.t.Helper()
	n := 0
	for _, l := range s.log() {
		if strings.HasPrefix(l, "release upload ") && filepath.Base(strings.Fields(l)[3]) == name {
			n++
		}
	}
	return n
}

func (s *uploadSandbox) stored(name string) []byte {
	s.t.Helper()
	b, err := os.ReadFile(filepath.Join(s.fake, "assets", name))
	if err != nil {
		s.t.Fatalf("%s is not on the fake release: %v", name, err)
	}
	return b
}

func (s *uploadSandbox) noClobber() {
	s.t.Helper()
	for _, l := range s.log() {
		if strings.HasPrefix(l, "release upload ") && strings.Contains(l, "--clobber") {
			s.t.Errorf("an upload passed --clobber: %s", l)
		}
	}
}

func fileSum(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return bytesSum(b)
}

func bytesSum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

const arm = "satelle-v1.0.303-linux-arm64"

var uploadAssets = []string{"satelle-v1.0.303-linux-amd64", arm, "install.sh"}

func (s *uploadSandbox) allStored() {
	s.t.Helper()
	for _, f := range s.files {
		name := filepath.Base(f)
		if got, want := bytesSum(s.stored(name)), fileSum(s.t, f); got != want {
			s.t.Errorf("%s on the release has sha256 %s, built %s", name, got, want)
		}
		if s.uploads(name) == 0 {
			s.t.Errorf("no upload logged for %s", name)
		}
	}
}

func countsStoredAsset(t *testing.T, mode string) {
	s := newUploadSandbox(t, uploadAssets...)
	s.modes(arm, mode)
	out, errb, code := s.run()
	if code != 0 {
		t.Fatalf("exit %d, want 0\nstdout:\n%s\nstderr:\n%s", code, out, errb)
	}
	want := arm + " is already on " + uploadTag + " with size "
	sum := fileSum(t, s.files[1])
	if !strings.Contains(out, want) || !strings.Contains(out, "sha256 "+sum+"; counted uploaded") {
		t.Errorf("stdout does not count %s uploaded with sha256 %s:\n%s", arm, sum, out)
	}
	if n := s.uploads(arm); n != 1 {
		t.Errorf("%d uploads of %s, want 1:\n%s", n, arm, strings.Join(s.log(), "\n"))
	}
	s.allStored()
	s.noClobber()
}

func TestReleaseUploadCountsAnAssetStoredBehindA5xx(t *testing.T) {
	countsStoredAsset(t, "store-504")
}

func TestReleaseUploadCountsAnAssetAfterGhRetryAnswers422(t *testing.T) {
	countsStoredAsset(t, "store-422")
}

func TestReleaseUploadRetriesA5xxThatStoredNothing(t *testing.T) {
	s := newUploadSandbox(t, uploadAssets...)
	s.modes(arm, "fail-504", "ok")
	out, errb, code := s.run()
	if code != 0 {
		t.Fatalf("exit %d, want 0\nstdout:\n%s\nstderr:\n%s", code, out, errb)
	}
	if n := s.uploads(arm); n != 2 {
		t.Errorf("%d uploads of %s, want 2", n, arm)
	}
	if !strings.Contains(out, "uploaded "+arm+" to "+uploadTag) {
		t.Errorf("stdout does not report the upload of %s:\n%s", arm, out)
	}
	s.allStored()
}

func TestReleaseUploadFailsAfterItsAttempts(t *testing.T) {
	s := newUploadSandbox(t, arm)
	s.modes(arm, "fail-504", "fail-504", "fail-504")
	out, errb, code := s.run("RELEASE_UPLOAD_ATTEMPTS=2")
	if code != 1 {
		t.Fatalf("exit %d, want 1\nstdout:\n%s\nstderr:\n%s", code, out, errb)
	}
	if !strings.Contains(errb, arm+" did not upload to "+uploadTag+" after 2 attempts") {
		t.Errorf("stderr does not name the attempts:\n%s", errb)
	}
	if n := s.uploads(arm); n != 2 {
		t.Errorf("%d uploads of %s, want 2", n, arm)
	}
}

func TestReleaseUploadFailsOnAnExistingAssetWithADifferentChecksum(t *testing.T) {
	s := newUploadSandbox(t, arm)
	seeded := "bytes some other build uploaded\n"
	s.seed(arm, seeded)
	out, errb, code := s.run()
	if code != 1 {
		t.Fatalf("exit %d, want 1\nstdout:\n%s\nstderr:\n%s", code, out, errb)
	}
	for _, want := range []string{"release asset sha256 " + bytesSum([]byte(seeded)), "built sha256 " + fileSum(t, s.files[0])} {
		if !strings.Contains(errb, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errb)
		}
	}
	if n := s.uploads(arm); n != 0 {
		t.Errorf("%d uploads of %s over a mismatched asset, want 0", n, arm)
	}
	if got := string(s.stored(arm)); got != seeded {
		t.Errorf("the seeded asset changed to %q", got)
	}
	s.noClobber()
}

func TestReleaseUploadFailsWhenA5xxStoredOtherBytes(t *testing.T) {
	s := newUploadSandbox(t, arm)
	s.modes(arm, "short-504", "ok")
	out, errb, code := s.run()
	if code != 1 {
		t.Fatalf("exit %d, want 1\nstdout:\n%s\nstderr:\n%s", code, out, errb)
	}
	stored := s.stored(arm)
	for _, want := range []string{"release asset sha256 " + bytesSum(stored), "built sha256 " + fileSum(t, s.files[0])} {
		if !strings.Contains(errb, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errb)
		}
	}
	if n := s.uploads(arm); n != 1 {
		t.Errorf("%d uploads of %s, want 1", n, arm)
	}
	s.noClobber()
}

func TestReleaseUploadRejectsBadUsage(t *testing.T) {
	for _, args := range [][]string{{}, {uploadTag}, {uploadTag, filepath.Join(t.TempDir(), "missing")}} {
		if _, _, code := runBashScript(t, "release-upload.sh", "", args...); code != 2 {
			t.Errorf("release-upload.sh %v exits %d, want 2", args, code)
		}
	}
}

func releaseJob(t *testing.T, lines []string, job string) []string {
	t.Helper()
	start := -1
	for i, l := range lines {
		if l == "  "+job+":" {
			start = i
			continue
		}
		if start >= 0 && strings.HasPrefix(l, "  ") && !strings.HasPrefix(l, "   ") && strings.HasSuffix(l, ":") {
			return lines[start:i]
		}
	}
	if start < 0 {
		t.Fatalf("release.yml has no %s job", job)
	}
	return lines[start:]
}

func TestReleaseWorkflowUploadsThroughReleaseUpload(t *testing.T) {
	text := readText(t, "../.github/workflows/release.yml")
	const upload = `scripts/release-upload.sh "$TAG" artifacts/*`
	if n := strings.Count(text, upload); n != 2 {
		t.Errorf("release.yml has %d %s lines, want 2", n, upload)
	}
	lines := strings.Split(text, "\n")
	for _, job := range []string{"release-cli", "release-serve"} {
		body := releaseJob(t, lines, job)
		create, up := -1, -1
		for i := 0; i < len(body); i++ {
			trimmed := strings.TrimSpace(body[i])
			if strings.HasPrefix(trimmed, "gh release create ") {
				create = i
				call := body[i]
				for strings.HasSuffix(body[i], "\\") && i+1 < len(body) {
					i++
					call += "\n" + body[i]
				}
				if strings.Contains(call, "artifacts/") {
					t.Errorf("%s's gh release create still names artifacts:\n%s", job, call)
				}
				continue
			}
			if trimmed == upload {
				up = i
			}
		}
		if create < 0 || up < 0 || up < create {
			t.Errorf("%s does not call %s after gh release create (create line %d, upload line %d)", job, upload, create, up)
		}
	}
}
