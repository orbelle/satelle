package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

type onboarding struct {
	root  string
	local map[string]string
	ok    bool
}

func onboardings(env []string) []onboarding {
	gc, err := config.LoadGlobal()
	if err != nil {
		return nil
	}
	var out []onboarding
	for _, p := range gc.Projects.Paths {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		root := canonical(config.CanonicalRepoRootEnv(p, env))
		local, ok := reporeg.LoadLocalQuiet(filepath.Join(root, config.DefaultDataDir))
		out = append(out, onboarding{root: root, local: local, ok: ok})
	}
	return out
}

type controlMatch struct{ root, name string }

func controlFor(start string, env []string) (root, name, tree string, err error) {
	g := gitfacts.Repo{Dir: start, Env: env}
	top, terr := g.TopLevel()
	common, cerr := g.CommonDir()
	if terr != nil || cerr != nil || top == "" || common == "" {
		return "", "", "", errNotInitialised
	}
	tree, common = canonical(top), canonical(common)
	var found []controlMatch
	for _, o := range onboardings(env) {
		if !o.ok {
			continue
		}
		for n, p := range o.local {
			m := controlMatch{root: o.root, name: n}
			if slices.Contains(found, m) || !sameCheckout(canonical(p), tree, common, env) {
				continue
			}
			reg, lerr := reporeg.Load(filepath.Join(o.root, config.DefaultDataDir))
			if lerr != nil || !reg.EntryOK(n) || checkoutOf(reg, n, env).state != repoOK {
				continue
			}
			found = append(found, m)
		}
	}
	switch len(found) {
	case 0:
		return "", "", "", errNotInitialised
	case 1:
		return found[0].root, found[0].name, tree, nil
	}
	return "", "", "", fmt.Errorf("%s is onboarded by two control repositories: %s (as %s) and %s (as %s); a checkout is onboarded by one control repository: remove its entry from one .satelle/%s",
		show(tree), show(found[0].root), show(found[0].name), show(found[1].root), show(found[1].name), kernel.ReposLocalFile)
}

func sameCheckout(mapped, tree, common string, env []string) bool {
	if mapped == tree {
		return true
	}
	c, err := gitfacts.Repo{Dir: mapped, Env: env}.CommonDir()
	return err == nil && c != "" && canonical(c) == common
}

type targetView struct {
	control repo
	Tree    string
	Target  string
}

func resolveTarget(start string, nodeAware bool) (targetView, error) {
	environ := os.Environ()
	r, err := resolveRepo(start, environ, nodeAware)
	nodeRun := envValue(environ, config.NodeRunEnv) != ""
	if err == nil {
		self := targetView{control: r, Tree: r.Tree, Target: reporeg.Self}
		if r.Node != "" || nodeRun || hasSettings(r.DataDir) {
			return self, nil
		}
		v, ok, merr := mappedView(start, environ)
		if merr != nil {
			return targetView{}, merr
		}
		if !ok {
			return self, nil
		}
		return v, nil
	}
	if !errors.Is(err, errNotInitialised) || nodeRun {
		return targetView{}, err
	}
	v, ok, merr := mappedView(start, environ)
	if merr != nil {
		return targetView{}, merr
	}
	if !ok {
		return targetView{}, err
	}
	return v, nil
}

func hasSettings(dataDir string) bool {
	fi, err := os.Stat(filepath.Join(dataDir, config.ConfigName))
	return err == nil && !fi.IsDir()
}

func mappedView(start string, environ []string) (targetView, bool, error) {
	gitEnv := config.GitLookupEnv(environ, config.WithheldNames(environ))
	root, name, tree, cerr := controlFor(canonical(startDir(start)), gitEnv)
	if cerr != nil {
		if errors.Is(cerr, errNotInitialised) {
			return targetView{}, false, nil
		}
		return targetView{}, false, cerr
	}
	ctl, rerr := resolveRepo(root, environ, false)
	if rerr != nil {
		return targetView{}, false, rerr
	}
	if canonical(ctl.DataDir) != filepath.Join(root, config.DefaultDataDir) {
		return targetView{}, false, nil
	}
	return targetView{control: ctl, Tree: tree, Target: name}, true, nil
}

func (v targetView) mapped() bool { return v.Target != reporeg.Self }

const readOnlyAtTarget = "a mapped target work tree: satelle reads the control repository here, it does not write it"

func (v targetView) open() (*kernel.Kernel, error) {
	k, err := kernel.Open(kernel.Options{Root: v.control.DataDir, Runtime: v.control.Runtime, Dir: v.control.Tree, Target: v.Target, ReadOnly: readOnlyAtTarget})
	if err != nil {
		return nil, fmt.Errorf("%w\nrun `satelle -C %s validate` for every problem", err, v.control.Tree)
	}
	return k, nil
}

func openReadKernel() (*kernel.Kernel, error) {
	k, _, err := openReadRepo()
	return k, err
}

func openReadRepo() (*kernel.Kernel, repo, error) {
	v, err := resolveTarget("", true)
	if err != nil {
		return nil, repo{}, err
	}
	k, err := v.openRead()
	return k, v.control, err
}

func (v targetView) openRead() (*kernel.Kernel, error) {
	if v.mapped() {
		return v.open()
	}
	return v.control.open()
}

const targetReads = "items (list, get, attachments, attachment)"

type targetWriteError struct{ View targetView }

func (e *targetWriteError) Error() string {
	v := e.View
	ctl := show(v.control.Tree)
	return fmt.Sprintf("this work tree (%s) is target %s of the control repository %s; this command runs only from the control repository %s: here satelle reads %s; run satelle -C %s <command>",
		show(v.Tree), show(v.Target), ctl, ctl, targetReads, ctl)
}

func refuseAtTarget(err error) error {
	if !errors.Is(err, errNotInitialised) {
		return err
	}
	v, terr := resolveTarget("", true)
	if terr != nil {
		return terr
	}
	if v.mapped() {
		return &targetWriteError{View: v}
	}
	return err
}

func (r repo) control() string {
	return filepath.Join(canonical(config.CanonicalRepoRootEnv(filepath.Dir(r.DataDir), r.gitEnv)), config.DefaultDataDir)
}

func targetLine(v targetView) string {
	var b strings.Builder
	fmt.Fprintf(&b, "satelle: this work tree (%s) is target %s of the control repository %s; ", show(v.Tree), show(v.Target), show(v.control.Tree))
	fmt.Fprintf(&b, "here satelle reads status, session context, doctor, runtime path and %s only, and gates no edit: run every other satelle command from the control repository (satelle -C %s <command>).\n", targetReads, show(v.control.Tree))
	return b.String()
}
