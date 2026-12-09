//go:build !windows

package agent

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/bobmcallan/satelle/internal/config"
)

const (
	lockGuardName  = "guard"
	lockAbsentName = "absent"
	lockLivePrefix = "live-"
)

type lockDir struct {
	fd      int
	path    string
	reg     string
	live    *os.File
	noClean bool
}

type configLockSnapshot struct {
	dirs []*lockDir
}

func snapshotConfigLocks(worktree string) (*configLockSnapshot, error) {
	root, ok := config.ConfigLockDir()
	if !ok {
		return nil, errNoRegistry
	}
	paths, err := configLockDirs(worktree)
	if err != nil {
		return nil, err
	}
	s := &configLockSnapshot{}
	var seen []unix.Stat_t
	for _, p := range paths {
		d, st, err := pinGitDir(p)
		if err != nil {
			s.release()
			return nil, err
		}
		dup := false
		for _, o := range seen {
			dup = dup || (o.Dev == st.Dev && o.Ino == st.Ino)
		}
		if dup {
			unix.Close(d.fd)
			continue
		}
		seen = append(seen, st)
		d.reg = filepath.Join(root, fmt.Sprintf("%x-%x", st.Dev, st.Ino))
		s.dirs = append(s.dirs, d)
		if err := d.register(); err != nil {
			s.release()
			return nil, &registryError{err}
		}
	}
	return s, nil
}

func pinGitDir(path string) (*lockDir, unix.Stat_t, error) {
	var st unix.Stat_t
	d := &lockDir{fd: -1, path: path}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if fi, lerr := os.Lstat(path); err != nil && lerr == nil && fi.Mode()&fs.ModeSymlink != 0 {
		d.noClean = true
		fd, err = unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	}
	if err != nil {
		return nil, st, fmt.Errorf("open git dir %s: %w", path, err)
	}
	d.fd = fd
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, st, fmt.Errorf("stat git dir %s: %w", path, err)
	}
	return d, st, nil
}

func (d *lockDir) guard() (*os.File, error) {
	if err := os.MkdirAll(d.reg, 0o700); err != nil {
		return nil, err
	}
	g, err := os.OpenFile(filepath.Join(d.reg, lockGuardName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(g.Fd()), unix.LOCK_EX); err != nil {
		g.Close()
		return nil, err
	}
	return g, nil
}

func (d *lockDir) register() error {
	g, err := d.guard()
	if err != nil {
		return err
	}
	defer g.Close()
	live, err := othersLive(d.reg)
	if err != nil {
		return err
	}
	absent := filepath.Join(d.reg, lockAbsentName)
	if !live {
		if err := os.Remove(absent); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	var st unix.Stat_t
	if err := unix.Fstatat(d.fd, configLockName, &st, unix.AT_SYMLINK_NOFOLLOW); errors.Is(err, unix.ENOENT) {
		if err := os.WriteFile(absent, nil, 0o600); err != nil {
			return err
		}
	}
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(d.reg, fmt.Sprintf("%s%d-%s", lockLivePrefix, os.Getpid(), hex.EncodeToString(id[:]))), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		os.Remove(f.Name())
		f.Close()
		return err
	}
	d.live = f
	return nil
}

func othersLive(reg string) (bool, error) {
	entries, err := os.ReadDir(reg)
	if err != nil {
		return false, err
	}
	live := false
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), lockLivePrefix) {
			continue
		}
		p := filepath.Join(reg, e.Name())
		f, err := os.Open(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return true, err
		}
		switch err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); {
		case errors.Is(err, unix.EWOULDBLOCK):
			live = true
		case err != nil:
			f.Close()
			return true, err
		default:
			os.Remove(p)
		}
		f.Close()
	}
	return live, nil
}

func (d *lockDir) dropLive() {
	if d.live != nil {
		os.Remove(d.live.Name())
		d.live.Close()
		d.live = nil
	}
}

func (d *lockDir) closeDir() {
	if d.fd >= 0 {
		unix.Close(d.fd)
		d.fd = -1
	}
}

func (s *configLockSnapshot) release() {
	if s == nil {
		return
	}
	for _, d := range s.dirs {
		d.dropLive()
		d.closeDir()
	}
}

func (s *configLockSnapshot) clear() (removed, left []string, errs []error) {
	if s == nil {
		return nil, nil, nil
	}
	for _, d := range s.dirs {
		if d.fd < 0 {
			continue
		}
		r, l, err := d.clear()
		if r {
			removed = append(removed, filepath.Join(d.path, configLockName))
		}
		if l {
			left = append(left, filepath.Join(d.path, configLockName))
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return removed, left, errs
}

func (d *lockDir) clear() (removed, left bool, err error) {
	defer d.closeDir()
	g, err := d.guard()
	if err != nil {
		d.dropLive()
		return false, false, fmt.Errorf("%s: registry: %w", d.path, err)
	}
	defer g.Close()
	d.dropLive()
	live, err := othersLive(d.reg)
	if err != nil {
		return false, false, fmt.Errorf("%s: registry: %w", d.path, err)
	}
	if live {
		return false, true, nil
	}
	absent := filepath.Join(d.reg, lockAbsentName)
	if _, err := os.Lstat(absent); err != nil {
		return false, false, nil
	}
	defer os.Remove(absent)
	if d.noClean {
		return false, false, fmt.Errorf("%s is reached through a symlink; its config.lock is left in place", d.path)
	}
	var st unix.Stat_t
	if err := unix.Fstatat(d.fd, configLockName, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return false, false, nil
		}
		return false, false, fmt.Errorf("%s: %w", filepath.Join(d.path, configLockName), err)
	}
	if uint32(st.Mode)&unix.S_IFMT != unix.S_IFREG || st.Size != 0 || uint32(st.Mode)&0o222 != 0 {
		return false, false, nil
	}
	if err := unix.Unlinkat(d.fd, configLockName, 0); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return false, false, nil
		}
		return false, false, fmt.Errorf("%s: %w", filepath.Join(d.path, configLockName), err)
	}
	return true, false, nil
}
