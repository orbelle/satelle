package reporeg

import (
	"fmt"
	"path/filepath"
	"sort"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gitfacts"
)

type Registration struct {
	Factory, Name, URL, Origin string
}

func canonicalDir(p string) (string, bool) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", false
	}
	r, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", false
	}
	return filepath.Clean(r), true
}

func RegisteredOrigins(factories []string, checkout string, env []string) ([]Registration, []error) {
	want, ok := canonicalDir(checkout)
	if !ok {
		return nil, nil
	}
	seen := map[string]bool{}
	var dirs []string
	for _, f := range factories {
		d, ok := canonicalDir(f)
		if !ok || seen[d] || d == want {
			continue
		}
		seen[d] = true
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	var regs []Registration
	var errs []error
	for _, factory := range dirs {
		entries, err := committedEntries(factory, env)
		if err != nil {
			errs = append(errs, fmt.Errorf("factory %s: %w", factory, err))
			continue
		}
		if len(entries) == 0 {
			continue
		}
		local, ok := LoadLocalQuiet(filepath.Join(factory, config.DefaultDataDir))
		if !ok {
			errs = append(errs, fmt.Errorf("factory %s: %s is unreadable", factory, LocalFile))
			continue
		}
		names := make([]string, 0, len(local))
		for name := range local {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if p, ok := canonicalDir(local[name]); !ok || p != want {
				continue
			}
			e, ok := entries[name]
			if !ok || len(CheckEntry(name, e)) > 0 {
				continue
			}
			origin, err := NormaliseOrigin(e.URL)
			if err != nil {
				continue
			}
			regs = append(regs, Registration{Factory: factory, Name: name, URL: e.URL, Origin: origin})
		}
	}
	return regs, errs
}

func committedEntries(factory string, env []string) (map[string]Entry, error) {
	g := gitfacts.Repo{Dir: factory, Env: env}
	oid, ok, err := g.HeadCommit()
	if err != nil || !ok {
		return nil, nil
	}
	path := config.DefaultDataDir + "/" + TrackedFile
	tree, err := g.Tree(oid, path)
	if err != nil {
		return nil, fmt.Errorf("%s at HEAD: %w", path, err)
	}
	for _, e := range tree {
		if e.Path != path {
			continue
		}
		if e.Type != "blob" || (e.Mode != "100644" && e.Mode != "100755") {
			return nil, fmt.Errorf("%s at HEAD is not a regular file", path)
		}
		blobs, err := g.Blobs(e.OID)
		if err != nil {
			return nil, fmt.Errorf("%s at HEAD: %w", path, err)
		}
		return DecodeTracked(blobs[e.OID])
	}
	return nil, nil
}
