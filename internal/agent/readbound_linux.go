//go:build linux

package agent

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

var (
	bwrapPath = func() (string, error) { return exec.LookPath("bwrap") }
	homeRoots = []string{"/home", "/root"}
)

const maxLinkHops = 40

func readBound(a Adapter, req Request, argv0 string) ([]string, string) {
	if len(req.Launch) > 0 {
		return nil, "not applied: the run already has a launch prefix"
	}
	p, err := planReadBound(a.Confinement(), req, argv0)
	if err == nil {
		err = gitGuardProbe(p.launch)
	}
	if err != nil {
		return nil, "not applied: " + err.Error()
	}
	return p.launch, p.note()
}

type readPlan struct {
	hidden, visible, readOnly []string
	launch                    []string
}

func (p readPlan) note() string {
	n := fmt.Sprintf("applied: hid %s; visible %s", strings.Join(p.hidden, ", "), strings.Join(p.visible, ", "))
	if len(p.readOnly) > 0 {
		n += "; visible read-only " + strings.Join(p.readOnly, ", ")
	}
	return n
}

type bind struct {
	path string
	ro   bool
}

func planReadBound(c common.Confinement, req Request, argv0 string) (readPlan, error) {
	home, _ := os.UserHomeDir()
	home = resolvedDir(home)
	var candidates []string
	for _, r := range append([]string{home}, homeRoots...) {
		if r = resolvedDir(r); r != "" && r != "/" && !slices.Contains(candidates, r) {
			candidates = append(candidates, r)
		}
	}
	for _, d := range slices.Concat(req.ReadBound, req.ReadOnly) {
		v := resolvedPath(d)
		for _, r := range candidates {
			if v != "" && under(r, v) {
				return readPlan{}, fmt.Errorf("visible folder %s holds the home folder %s", v, r)
			}
		}
	}
	var p readPlan
	for _, r := range candidates {
		if !slices.ContainsFunc(candidates, func(o string) bool { return o != r && under(r, o) }) {
			p.hidden = append(p.hidden, r)
		}
	}
	if len(p.hidden) == 0 {
		return readPlan{}, errors.New("no home folder to hide")
	}
	bwrap, err := bwrapPath()
	if err != nil {
		return readPlan{}, errors.New("bwrap is missing")
	}
	hiddenUnder := func(path string) string {
		for _, r := range p.hidden {
			if under(path, r) {
				return r
			}
		}
		return ""
	}
	if tmp := resolvedPath(os.TempDir()); tmp != "" {
		if r := hiddenUnder(tmp); r != "" {
			return readPlan{}, fmt.Errorf("temp folder %s lies under the hidden folder %s", tmp, r)
		}
	}
	var binds []bind
	add := func(path string, ro bool) {
		if path == "" || hiddenUnder(path) == "" {
			return
		}
		if i := slices.IndexFunc(binds, func(b bind) bool { return b.path == path }); i >= 0 {
			binds[i].ro = binds[i].ro || ro
			return
		}
		binds = append(binds, bind{path, ro})
	}
	for _, d := range req.ReadBound {
		add(resolvedPath(d), false)
	}
	for _, d := range req.ReadOnly {
		add(resolvedPath(d), true)
	}
	if home != "" {
		for _, rel := range c.HomeDirs {
			add(filepath.Join(home, filepath.FromSlash(rel)), false)
		}
	}
	env := common.Environ(req)
	for _, name := range c.AuthEnv {
		if v := envValue(env, name); filepath.IsAbs(v) && resolvedDir(v) != "" {
			add(resolvedDir(v), false)
		}
	}
	for _, b := range execBinds(argv0, envValue(env, "PATH"), home, hiddenUnder) {
		add(b, false)
	}
	for _, b := range binds {
		for _, r := range candidates {
			if under(r, b.path) {
				return readPlan{}, fmt.Errorf("visible folder %s would expose the home folder %s", b.path, r)
			}
		}
	}
	slices.SortStableFunc(binds, func(a, b bind) int { return len(a.path) - len(b.path) })
	launch := []string{bwrap, "--die-with-parent", "--unshare-pid", "--dev-bind", "/", "/", "--proc", "/proc"}
	for _, r := range p.hidden {
		launch = append(launch, "--tmpfs", r)
	}
	var mounted []bind
	for _, b := range binds {
		if slices.ContainsFunc(mounted, func(o bind) bool { return under(b.path, o.path) && (o.ro || !b.ro) }) {
			continue
		}
		mounted = append(mounted, b)
		if b.ro {
			p.readOnly = append(p.readOnly, b.path)
			launch = append(launch, "--ro-bind-try", b.path, b.path)
			continue
		}
		p.visible = append(p.visible, b.path)
		launch = append(launch, "--bind-try", b.path, b.path)
	}
	if home != "" {
		for _, rel := range c.FreshDirs {
			launch = append(launch, "--tmpfs", filepath.Join(home, filepath.FromSlash(rel)))
		}
	}
	if req.Dir != "" {
		dir := resolvedPath(req.Dir)
		if dir == "" {
			dir = req.Dir
		}
		launch = append(launch, "--chdir", dir)
	}
	p.launch = append(launch, "--")
	return p, nil
}

func execBinds(argv0, path, home string, hiddenUnder func(string) string) []string {
	p0, err := exec.LookPath(argv0)
	if err != nil {
		return nil
	}
	if p0, err = filepath.Abs(p0); err != nil {
		return nil
	}
	starts := []string{p0}
	if interp := shebang(p0); len(interp) > 0 {
		starts = append(starts, interp[0])
		if filepath.Base(interp[0]) == "env" {
			if x := envTarget(interp[1:], path); x != "" {
				starts = append(starts, x)
			}
		}
	}
	var out []string
	for _, s := range starts {
		chain := linkChain(s)
		if len(chain) == 0 {
			continue
		}
		if r, err := filepath.EvalSymlinks(chain[len(chain)-1]); err == nil && r != chain[len(chain)-1] {
			chain = append(chain, r)
		}
		for _, c := range chain {
			if hiddenUnder(c) != "" {
				out = append(out, filepath.Dir(c))
			}
		}
		final := chain[len(chain)-1]
		base := hiddenUnder(final)
		if base == "" {
			continue
		}
		if home != "" && under(final, home) {
			base = home
		}
		rel, err := filepath.Rel(base, filepath.Dir(final))
		if err != nil || rel == "." {
			continue
		}
		parts := strings.Split(rel, string(filepath.Separator))
		out = append(out, filepath.Join(base, filepath.Join(parts[:min(3, len(parts))]...)))
	}
	return out
}

func linkChain(p string) []string {
	chain := []string{filepath.Clean(p)}
	for range maxLinkHops {
		cur := chain[len(chain)-1]
		fi, err := os.Lstat(cur)
		if err != nil {
			return nil
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			return chain
		}
		next, err := os.Readlink(cur)
		if err != nil {
			return nil
		}
		if !filepath.IsAbs(next) {
			next = filepath.Join(filepath.Dir(cur), next)
		}
		chain = append(chain, filepath.Clean(next))
	}
	return nil
}

func shebang(p string) []string {
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	line, _ := bufio.NewReader(f).ReadString('\n')
	rest, ok := strings.CutPrefix(line, "#!")
	if !ok {
		return nil
	}
	return strings.Fields(rest)
}

func envTarget(args []string, path string) string {
	for _, a := range args {
		if strings.HasPrefix(a, "-") || strings.Contains(a, "=") {
			continue
		}
		if strings.Contains(a, "/") {
			return a
		}
		for _, dir := range filepath.SplitList(path) {
			if dir == "" {
				dir = "."
			}
			c := filepath.Join(dir, a)
			if fi, err := os.Stat(c); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
				if abs, err := filepath.Abs(c); err == nil {
					return abs
				}
			}
		}
		return ""
	}
	return ""
}

func envValue(env []string, name string) string {
	v := ""
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == name {
			v = val
		}
	}
	return v
}

func resolvedPath(p string) string {
	if p == "" {
		return ""
	}
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return ""
	}
	if r, err = filepath.Abs(r); err != nil {
		return ""
	}
	return r
}

func resolvedDir(p string) string {
	r := resolvedPath(p)
	if r == "" {
		return ""
	}
	if fi, err := os.Stat(r); err != nil || !fi.IsDir() {
		return ""
	}
	return r
}

func under(p, root string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
