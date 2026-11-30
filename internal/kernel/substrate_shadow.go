package kernel

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/workflow"
)

const (
	ShadowIdentical = "identical"
	ShadowDrifted   = "drifted"
)

type SubstrateShadow struct {
	Mark    string `json:"mark"`
	Shared  string `json:"shared"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
}

func (c *Config) SubstrateShadows(files []SubstrateFile) error {
	shared := map[string]SubstrateFile{}
	for _, f := range files {
		if f.Part == "" {
			shared[f.Kind+"/"+f.Name] = f
		}
	}
	for i := range files {
		f := &files[i]
		s, ok := shared[f.Kind+"/"+f.Name]
		if f.Part == "" || !ok {
			continue
		}
		sharedSet, partSet, err := c.shadowSets(f.Kind, f.Part, f.Name)
		if err != nil {
			return err
		}
		sh := compareSets(sharedSet, partSet)
		if sh.Mark == ShadowIdentical && s.Dir != f.Dir {
			sh.Mark = ShadowDrifted
		}
		sh.Shared = s.Path
		f.Shadow = &sh
	}
	return nil
}

func (c *Config) shadowSets(kind, part, name string) (map[string][]byte, map[string][]byte, error) {
	p := c.Parts[part]
	if kind == SubstratePrinciple {
		return map[string][]byte{"": c.RuleFiles.Principles[name].Body},
			map[string][]byte{"": p.RuleFiles.Principles[name].Body}, nil
	}
	a, err := skillContents(c.Skills[name])
	if err != nil {
		return nil, nil, err
	}
	b, err := skillContents(p.Skills[name])
	if err != nil {
		return nil, nil, err
	}
	return a, b, nil
}

func skillContents(s workflow.Skill) (map[string][]byte, error) {
	files, err := skillFiles(s)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, f := range files {
		key := workflow.SkillFile
		if s.IsDir() {
			rel, err := filepath.Rel(s.Dir, f.path)
			if err != nil {
				return nil, fmt.Errorf("skill %s: %w", reporeg.Literal(s.Name), err)
			}
			key = filepath.ToSlash(rel)
		}
		b, err := os.ReadFile(f.path)
		if err != nil {
			return nil, fmt.Errorf("skill %s: %w", reporeg.Literal(s.Name), err)
		}
		out[key] = b
	}
	return out, nil
}

func compareSets(shared, part map[string][]byte) SubstrateShadow {
	sh := SubstrateShadow{Mark: ShadowIdentical}
	for k, a := range shared {
		b, ok := part[k]
		if !ok {
			sh.Mark = ShadowDrifted
			sh.Removed += len(splitLines(a))
			continue
		}
		if !bytes.Equal(a, b) {
			sh.Mark = ShadowDrifted
			added, removed := lineChanges(a, b)
			sh.Added += added
			sh.Removed += removed
		}
	}
	for k, b := range part {
		if _, ok := shared[k]; !ok {
			sh.Mark = ShadowDrifted
			sh.Added += len(splitLines(b))
		}
	}
	return sh
}

func splitLines(b []byte) []string {
	var out []string
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			out = append(out, string(b))
			break
		}
		out = append(out, string(b[:i+1]))
		b = b[i+1:]
	}
	return out
}

func lineChanges(a, b []byte) (added, removed int) {
	x, y := splitLines(a), splitLines(b)
	for len(x) > 0 && len(y) > 0 && x[0] == y[0] {
		x, y = x[1:], y[1:]
	}
	for len(x) > 0 && len(y) > 0 && x[len(x)-1] == y[len(y)-1] {
		x, y = x[:len(x)-1], y[:len(y)-1]
	}
	n, m := len(x), len(y)
	common := (n + m - editDistance(x, y)) / 2
	return m - common, n - common
}

func editDistance(a, b []string) int {
	n, m := len(a), len(b)
	limit := n + m
	if n == 0 || m == 0 {
		return limit
	}
	v := make([]int, 2*limit+2)
	off := limit + 1
	for d := 0; d <= limit; d++ {
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1]
			} else {
				x = v[off+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[off+k] = x
			if x >= n && y >= m {
				return d
			}
		}
	}
	return limit
}
