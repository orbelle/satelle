package kernel

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

type PartCopy struct {
	Rel  string
	Body []byte
}

func RegisteredParts(reposTOML []byte) ([]string, error) {
	if reposTOML == nil {
		return nil, nil
	}
	tracked, err := reporeg.DecodeTracked(reposTOML)
	if err != nil {
		return nil, err
	}
	reg := reporeg.Registry{Tracked: tracked}
	var out []string
	for x := range tracked {
		if partSkip(reg, x) == "" {
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out, nil
}

func partRel(x, name string) string {
	return path.Join(config.DefaultDataDir, PartsDir, x, name)
}

func CommittedPartFiles(dir, ref, name string) ([]PartCopy, error) {
	reposTOML, found, err := CommittedFile(dir, ref, path.Join(config.DefaultDataDir, ReposFile))
	if err != nil || !found {
		return nil, err
	}
	parts, err := RegisteredParts(reposTOML)
	if err != nil {
		return nil, err
	}
	var out []PartCopy
	for _, x := range parts {
		rel := partRel(x, name)
		body, found, err := CommittedFile(dir, ref, rel)
		if err != nil {
			return nil, err
		}
		if found {
			out = append(out, PartCopy{Rel: rel, Body: body})
		}
	}
	return out, nil
}

func PartFiles(dataDir, name string) ([]PartCopy, error) {
	reposTOML, err := reporeg.ReadRegular(filepath.Join(dataDir, ReposFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s/%s: %w", config.DefaultDataDir, ReposFile, err)
	}
	parts, err := RegisteredParts(reposTOML)
	if err != nil {
		return nil, err
	}
	var out []PartCopy
	for _, x := range parts {
		rel := partRel(x, name)
		body, err := reporeg.ReadRegular(filepath.Join(dataDir, PartsDir, x, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", rel, err)
		}
		out = append(out, PartCopy{Rel: rel, Body: body})
	}
	return out, nil
}
