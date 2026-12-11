package hook

import (
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

type InstalledFile struct {
	What, Command string
}

func HookFileOf(tree, abs string) (string, bool) {
	if strings.TrimSpace(tree) == "" {
		return "", false
	}
	tree, abs = filepath.Clean(tree), filepath.Clean(abs)
	if abs == tree || !within(tree, abs) {
		return "", false
	}
	for _, h := range Harnesses {
		rel, err := File(h)
		if err != nil || rel == "" {
			continue
		}
		if within(abs, filepath.Join(tree, filepath.FromSlash(rel))) {
			return h, true
		}
	}
	return "", false
}

func (g Gate) installedVerdict(abs, tree string) (Verdict, bool) {
	if g.Installed == nil {
		return Verdict{}, false
	}
	f, ok := g.Installed(abs, tree)
	if !ok {
		return Verdict{}, false
	}
	return Verdict{Path: abs, Keep: true, Reason: "satelle: " + abs + " is " + f.What + ", which satelle installs; no agent session may edit, move, link or remove it, " +
		"whatever its seat or [gate] edit_exempt_paths. Such a change is a satelle story: change satelle's source, and satelle writes it (" + f.Command + "). " +
		"See satelle help edit-gate --session <session>."}, true
}

func (g Gate) outsideVerdict(abs string) Verdict {
	if g.Seated == nil {
		return allow
	}
	seats, seated := g.Seated()
	if !seated || g.outsideTreeAllowed(abs) {
		return allow
	}
	return Verdict{Path: abs, Keep: true, Reason: "satelle: edit to " + abs + " blocked by the edit gate's seated-session rule: this session holds a seat (" + seats +
		"), and a seated session writes only in a work tree the gate judges and the system temp directories (" + strings.Join(g.outsideTreeRoots(), ", ") +
		"); " + abs + " is in neither. Draft scratch files under a temp directory. See satelle help edit-gate --session <session>."}
}

const varTmp = "/var/tmp"

func (g Gate) outsideTreeRoots() []string {
	roots := g.TempRoots
	if roots == nil {
		roots = TempRoots()
		if runtime.GOOS != "windows" {
			roots = append(roots, varTmp)
		}
	}
	return roots
}

func (g Gate) outsideTreeAllowed(abs string) bool {
	if UnderTemp(g.TempRoots, abs) {
		return true
	}
	if runtime.GOOS == "windows" {
		return false
	}
	if g.TempRoots == nil && UnderTemp([]string{varTmp}, abs) {
		return true
	}
	return StreamDevice(abs)
}

var streamDevices = map[string]bool{
	"/dev/null": true, "/dev/zero": true, "/dev/full": true, "/dev/tty": true,
	"/dev/stdin": true, "/dev/stdout": true, "/dev/stderr": true,
}

func StreamDevice(p string) bool {
	p = filepath.ToSlash(filepath.Clean(p))
	if streamDevices[p] {
		return true
	}
	for _, pre := range []string{"/dev/fd/", "/dev/pts/", "/proc/self/fd/"} {
		if n, ok := strings.CutPrefix(p, pre); ok {
			return fdEntry(n)
		}
	}
	rest, ok := strings.CutPrefix(p, "/proc/")
	if !ok {
		return false
	}
	pid, fd, ok := strings.Cut(rest, "/fd/")
	return ok && digits(pid) && fdEntry(fd)
}

var fdTarget = regexp.MustCompile(`^[a-z_]+:(\[[0-9]+\]|[^/]*)$`)

func fdEntry(s string) bool {
	return digits(s) || fdTarget.MatchString(s)
}

func digits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func (g Gate) installedRaw(raw string) (Verdict, bool) {
	if g.Installed == nil {
		return Verdict{}, false
	}
	root := filepath.Clean(g.Root)
	for _, p := range pathForms(raw) {
		abs := canonicalTreePrefix(p)
		tree := gitRootOf(abs)
		if tree == "" && within(root, abs) {
			tree = root
		}
		if v, ok := g.installedVerdict(abs, tree); ok {
			return v, true
		}
	}
	return Verdict{}, false
}
