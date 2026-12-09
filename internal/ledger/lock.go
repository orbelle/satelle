package ledger

import (
	"errors"
	"fmt"
	"os"
)

var errLockHeld = errors.New("lock held")

func TryLock(path string) (unlock func(), ok bool, err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, false, fmt.Errorf("ledger: lock: %w", err)
	}
	if err := tryLockFile(f); err != nil {
		f.Close()
		if errors.Is(err, errLockHeld) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("ledger: lock: %w", err)
	}
	return func() {
		_ = unlockFile(f)
		f.Close()
	}, true, nil
}
