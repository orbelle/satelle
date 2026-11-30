package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/seatlife"
)

func recordedWorkTree(p string) (bool, error) {
	fi, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("stat %s: %w", p, err)
	case !fi.IsDir():
		return false, fmt.Errorf("%s is not a directory", p)
	}
	canon, err := config.CanonicalPath(p)
	if err != nil {
		return false, err
	}
	_, dotErr := os.Lstat(filepath.Join(p, ".git"))
	if dotErr != nil && !errors.Is(dotErr, fs.ErrNotExist) {
		return false, fmt.Errorf("%s/.git cannot be read: %w", p, dotErr)
	}
	top, err := provisionReader(p).TopLevel()
	if err == nil && top == "" {
		err = errors.New("git reports no top level")
	}
	ctop := ""
	if err == nil {
		ctop, err = config.CanonicalPath(top)
	}
	switch {
	case err == nil && ctop == canon:
		return true, nil
	case dotErr != nil:
		return false, nil
	case err != nil:
		return false, fmt.Errorf("git cannot read the work tree at %s: %w", p, err)
	}
	return false, fmt.Errorf("git reports the top level of %s as %s", p, top)
}

type vacated struct {
	session, path string
	err           error
}

func releaseVacatedSeats(k *kernel.Kernel, id, session, actor string) (released, kept []vacated, err error) {
	seats, err := k.Cache.Seats("", id)
	if err != nil {
		return nil, nil, err
	}
	home := config.GlobalDir()
	here, _ := config.ReadMachineID(home)
	for _, s := range seats {
		if s.Session == session {
			continue
		}
		if st, _ := seatlife.StandingOf(home, here, s); st != seatlife.Gone {
			continue
		}
		p, ok := strings.CutPrefix(s.Location, kernel.LocationLocal)
		if !ok {
			continue
		}
		present, werr := recordedWorkTree(p)
		switch {
		case werr != nil:
			kept = append(kept, vacated{s.Session, p, werr})
			continue
		case present:
			continue
		}
		if err := k.Release(id, s.Session, actor); err != nil {
			return released, kept, fmt.Errorf("releasing the gone seat of session %s failed (satelle doctor --resolve releases it): %w", s.Session, err)
		}
		released = append(released, vacated{session: s.Session, path: p})
	}
	return released, kept, nil
}
