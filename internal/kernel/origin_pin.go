package kernel

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

const originPinName = "origin-pin.toml"

const pinProofWait = 15 * time.Second

var pinnedRemoteHead = gitfacts.PinnedRemoteHead

func OriginPinPath(runtime string) string { return filepath.Join(runtime, originPinName) }

type OriginPin struct {
	Origin     string    `toml:"origin"`
	URL        string    `toml:"url"`
	Repository string    `toml:"repository,omitempty"`
	PinnedAt   time.Time `toml:"pinned_at"`
}

type OriginPinError struct{ Message string }

func (e *OriginPinError) Error() string { return e.Message }

func ReadOriginPin(path string) (OriginPin, bool, error) {
	if path == "" {
		return OriginPin{}, false, nil
	}
	b, err := reporeg.ReadRegular(path)
	if errors.Is(err, os.ErrNotExist) {
		return OriginPin{}, false, nil
	}
	if err != nil {
		return OriginPin{}, false, fmt.Errorf("origin pin %s: %w", path, err)
	}
	var pin OriginPin
	if _, err := toml.Decode(string(b), &pin); err != nil {
		return OriginPin{}, false, fmt.Errorf("origin pin %s: not valid TOML", path)
	}
	if pin.Origin == "" || pin.URL == "" {
		return OriginPin{}, false, fmt.Errorf("origin pin %s: names no origin", path)
	}
	return pin, true, nil
}

func writeOriginPin(path string, pin OriginPin) error {
	var b bytes.Buffer
	if err := toml.NewEncoder(&b).Encode(pin); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), originPinName+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(b.Bytes())
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp, 0o600)
	}
	if werr == nil {
		werr = os.Rename(tmp, path)
	}
	if werr != nil {
		_ = os.Remove(tmp)
	}
	return werr
}

func localOrigin(raw string) bool {
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../") || strings.HasPrefix(raw, "file://") {
		return true
	}
	return !strings.Contains(raw, "://") && !strings.Contains(raw, ":")
}

func pinnableOrigin(raw, top string) (origin, url string, err error) {
	if raw != "" && localOrigin(raw) {
		p := strings.TrimPrefix(raw, "file://")
		if !filepath.IsAbs(p) {
			p = filepath.Join(top, p)
		}
		if p, err = filepath.Abs(p); err == nil {
			p, err = filepath.EvalSymlinks(p)
		}
		if err == nil {
			var fi os.FileInfo
			if fi, err = os.Stat(p); err == nil && !fi.IsDir() {
				err = errors.New("not a directory")
			}
		}
		if err != nil {
			return "", "", &OriginPinError{Message: fmt.Sprintf("origin %s is not a local repository directory", displayOrigin(raw))}
		}
		return "file:" + p, p, nil
	}
	if raw == "" || reporeg.CheckOrigin("origin", raw) != nil {
		return "", "", &OriginPinError{Message: fmt.Sprintf("origin %s is not a plain ssh, scp-style or http(s) repository URL (a URL with credentials, a query or a fragment is never pinned)", displayOrigin(raw))}
	}
	norm, err := reporeg.NormaliseOrigin(raw)
	if err != nil {
		return "", "", &OriginPinError{Message: fmt.Sprintf("origin %s cannot be read", displayOrigin(raw))}
	}
	return norm, raw, nil
}

func displayOrigin(raw string) string {
	if raw != "" && localOrigin(raw) {
		return strings.TrimPrefix(raw, "file://")
	}
	return reporeg.DisplayOrigin(raw)
}

func OriginPinSession(session string) error {
	if session != "" {
		return fmt.Errorf("pinning the governing origin is a person's verb: an agent session (%s) may not; run satelle project pin-origin from your own terminal with no session named (SATELLE_SESSION unset, no --session)", session)
	}
	return nil
}

func outsideTree(p, top string) bool {
	t, err := filepath.Abs(top)
	if err != nil {
		return false
	}
	if r, err := filepath.EvalSymlinks(t); err == nil {
		t = r
	}
	dir, err := filepath.Abs(filepath.Dir(p))
	if err != nil {
		return false
	}
	for probe := dir; ; probe = filepath.Dir(probe) {
		if r, err := filepath.EvalSymlinks(probe); err == nil {
			rest, _ := filepath.Rel(probe, dir)
			dir = filepath.Join(r, rest)
			break
		}
		if probe == filepath.Dir(probe) {
			break
		}
	}
	rel, err := filepath.Rel(t, filepath.Join(dir, filepath.Base(p)))
	return err == nil && (rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

type PinRequest struct {
	Runtime, Top, Session string
	Replace               bool
	Allowed               func(origin string) (repository string, err error)
	Now                   time.Time
}

func PinOrigin(req PinRequest) (old, pin OriginPin, err error) {
	if err := OriginPinSession(req.Session); err != nil {
		return old, pin, err
	}
	path := OriginPinPath(req.Runtime)
	if !outsideTree(path, req.Top) {
		return old, pin, &GoverningBaseError{Reason: GovernPinInTree, Message: fmt.Sprintf("the origin pin %s lies in the work tree under judgement; open satelle with its runtime outside the repository", path)}
	}
	live, err := gitfacts.Repo{Dir: req.Top, Env: ruleGitEnv(os.Environ())}.RemoteURL("origin")
	if err != nil {
		return old, pin, &OriginPinError{Message: "this repository has no readable origin remote to pin; add it with git remote add origin <url>"}
	}
	origin, url, err := pinnableOrigin(live, req.Top)
	if err != nil {
		return old, pin, err
	}
	var repository string
	if req.Allowed != nil {
		if repository, err = req.Allowed(origin); err != nil {
			return old, pin, err
		}
	}
	if _, err := pinnedRemoteHead(url, "refs/heads/main", pinProofWait); err != nil {
		return old, pin, &OriginPinError{Message: fmt.Sprintf("origin %s: its main could not be read (%v)", displayOrigin(live), err)}
	}
	old, had, err := ReadOriginPin(path)
	if err != nil {
		return old, pin, err
	}
	if had && old.Origin != origin && !req.Replace {
		return old, pin, &OriginPinError{Message: fmt.Sprintf("the governing origin is pinned to %s, not %s; a person replaces it with satelle project pin-origin --replace", old.Origin, origin)}
	}
	now := req.Now
	if now.IsZero() {
		now = time.Now()
	}
	pin = OriginPin{Origin: origin, URL: url, Repository: repository, PinnedAt: now.UTC()}
	if err := writeOriginPin(path, pin); err != nil {
		return old, OriginPin{}, err
	}
	return old, pin, nil
}

func (k *Kernel) originPin(g gitfacts.Repo, top string) (OriginPin, bool, error) {
	if k.OriginPinFile != "" && !outsideTree(k.OriginPinFile, top) {
		return OriginPin{}, false, &GoverningBaseError{Reason: GovernPinInTree, Message: fmt.Sprintf("the origin pin %s lies in the work tree under judgement; open satelle with its runtime outside the repository", k.OriginPinFile)}
	}
	pin, ok, err := ReadOriginPin(k.OriginPinFile)
	if err != nil || !ok {
		return pin, ok, err
	}
	live, lerr := g.RemoteURL("origin")
	if lerr != nil {
		return pin, false, &GoverningBaseError{Reason: GovernOriginChanged, Message: fmt.Sprintf("remote.origin.url is unset or unreadable; the pinned origin is %s; restore it, then present again", pin.Origin)}
	}
	if origin, _, err := pinnableOrigin(live, top); err != nil || origin != pin.Origin {
		return pin, false, &GoverningBaseError{Reason: GovernOriginChanged, Message: fmt.Sprintf("remote.origin.url %s is not the pinned origin %s; restore it with git remote set-url origin %s, or a person re-pins it with satelle project pin-origin --replace", displayOrigin(live), pin.Origin, displayOrigin(pin.URL))}
	}
	return pin, true, nil
}
