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

	"github.com/bobmcallan/satelle/internal/config"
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
	Source     string    `toml:"source,omitempty"`
	PinnedAt   time.Time `toml:"pinned_at,omitempty"`
}

const pinFromPerson = "person"

const PinFromDeclaration = "[repo] origin on main"

const factoryMain = "main"

type PinCandidate struct {
	Pin     OriginPin
	Problem string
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
	pin = OriginPin{Origin: origin, URL: url, Repository: repository, Source: pinFromPerson, PinnedAt: now.UTC()}
	if err := writeOriginPin(path, pin); err != nil {
		return old, OriginPin{}, err
	}
	return old, pin, nil
}

type RepoOrigin struct {
	Origin string `toml:"origin"`
}

func (d RepoOrigin) problems() []error {
	if p := declaredOriginProblem(d.Origin); p != "" {
		return []error{fmt.Errorf("%s [repo] origin: %s", config.ConfigName, p)}
	}
	return nil
}

func declaredOriginProblem(raw string) string {
	if raw == "" || localOrigin(raw) || reporeg.CheckOrigin("origin", raw) == nil {
		return ""
	}
	return displayOrigin(raw) + " is not a plain ssh, scp-style or http(s) repository URL"
}

func (k *Kernel) declaredOrigin(g gitfacts.Repo, top string) (decl, mainOID string, present bool, problem string, err error) {
	oid, ok, err := g.BranchCommit(factoryMain)
	if err != nil || !ok {
		return "", "", false, "", err
	}
	tt, err := OpenCommitTree(top, oid, governedDir)
	if err != nil {
		return "", oid, false, "", err
	}
	b, ok, err := tt.Read(governedDir + "/" + config.ConfigName)
	if err != nil || !ok {
		return "", oid, false, "", err
	}
	var s struct {
		Repo struct {
			Origin string `toml:"origin"`
		} `toml:"repo"`
	}
	if _, err := toml.Decode(string(b), &s); err != nil {
		return "", oid, true, config.ConfigName + " is not valid TOML", nil
	}
	if s.Repo.Origin == "" {
		return "", oid, false, "", nil
	}
	return s.Repo.Origin, oid, true, declaredOriginProblem(s.Repo.Origin), nil
}

func (k *Kernel) OriginPins(g gitfacts.Repo, top string) (cands []PinCandidate, chosen int, err error) {
	chosen = -1
	person, ok, err := ReadOriginPin(k.OriginPinFile)
	if err != nil {
		return nil, -1, err
	}
	if ok {
		if person.Source == "" {
			person.Source = pinFromPerson
		}
		cands = append(cands, PinCandidate{Pin: person})
		chosen = 0
	}
	decl, oid, present, problem, err := k.declaredOrigin(g, top)
	if err != nil {
		return cands, chosen, &GoverningBaseError{Reason: GovernNoGit, Message: fmt.Sprintf("the factory's main branch in %s could not be read for its declared origin: %v", top, err)}
	}
	if !present {
		return cands, chosen, nil
	}
	c := PinCandidate{Pin: OriginPin{Source: PinFromDeclaration}}
	if problem == "" {
		origin, url, perr := pinnableOrigin(decl, top)
		if perr != nil {
			problem = perr.Error()
		}
		c.Pin.Origin, c.Pin.URL = origin, url
	}
	if problem != "" {
		c.Problem = fmt.Sprintf("%s/%s on main %s [repo] origin: %s", governedDir, config.ConfigName, shortOID(oid), problem)
	}
	cands = append(cands, c)
	if chosen < 0 && c.Problem == "" {
		chosen = len(cands) - 1
	}
	return cands, chosen, nil
}

func (k *Kernel) GoverningPin(g gitfacts.Repo, top string) (OriginPin, bool, error) {
	return k.originPin(g, top)
}

func (k *Kernel) originPin(g gitfacts.Repo, top string) (OriginPin, bool, error) {
	if k.OriginPinFile != "" && !outsideTree(k.OriginPinFile, top) {
		return OriginPin{}, false, &GoverningBaseError{Reason: GovernPinInTree, Message: fmt.Sprintf("the origin pin %s lies in the work tree under judgement; open satelle with its runtime outside the repository", k.OriginPinFile)}
	}
	cands, chosen, err := k.OriginPins(g, top)
	if err != nil {
		return OriginPin{}, false, err
	}
	if chosen < 0 {
		for _, c := range cands {
			if c.Problem != "" {
				return OriginPin{}, false, &GoverningBaseError{Reason: GovernBadDeclaration, Message: c.Problem + "; fix it on main, or a person overrides with satelle project pin-origin"}
			}
		}
		return OriginPin{}, false, nil
	}
	pin := cands[chosen].Pin
	declared := pin.Source == PinFromDeclaration
	live, lerr := g.RemoteURL("origin")
	if lerr != nil {
		return pin, false, &GoverningBaseError{Reason: GovernOriginChanged, Message: fmt.Sprintf("remote.origin.url is unset or unreadable; %s; restore it with git remote set-url origin %s, then present again", governingNamed(pin, declared), displayOrigin(pin.URL))}
	}
	if origin, _, err := pinnableOrigin(live, top); err != nil || origin != pin.Origin {
		if declared {
			return pin, false, &GoverningBaseError{Reason: GovernOriginChanged, Message: fmt.Sprintf("remote.origin.url %s is not the origin %s declared in %s/%s [repo] origin on main; restore it with git remote set-url origin %s, or a person overrides the declaration with satelle project pin-origin", displayOrigin(live), displayOrigin(pin.URL), governedDir, config.ConfigName, displayOrigin(pin.URL))}
		}
		return pin, false, &GoverningBaseError{Reason: GovernOriginChanged, Message: fmt.Sprintf("remote.origin.url %s is not the origin %s a person pinned; restore it with git remote set-url origin %s, or a person re-pins with satelle project pin-origin --replace", displayOrigin(live), displayOrigin(pin.URL), displayOrigin(pin.URL))}
	}
	return pin, true, nil
}

func governingNamed(pin OriginPin, declared bool) string {
	if declared {
		return fmt.Sprintf("the origin declared in %s/%s [repo] origin on main is %s", governedDir, config.ConfigName, displayOrigin(pin.URL))
	}
	return fmt.Sprintf("the origin a person pinned is %s; a person re-pins with satelle project pin-origin --replace", displayOrigin(pin.URL))
}
