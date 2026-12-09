//go:build windows

package agent

type configLockSnapshot struct{}

func snapshotConfigLocks(string) (*configLockSnapshot, error) { return nil, nil }

func (*configLockSnapshot) clear() (removed, left []string, errs []error) { return nil, nil, nil }
