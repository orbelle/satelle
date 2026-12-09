package cli

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/bobmcallan/satelle/internal/ledger"
)

const boardWaitMax = time.Second

var errWaitOrphaned = errors.New("story board --wait: the process that started it has gone")

func ledgerMark(runtime string) string {
	s, err := ledger.OpenExisting(runtime)
	if err != nil {
		return ""
	}
	m, err := s.Marks()
	if err != nil {
		return ""
	}
	return marksDigest(m)
}

func waitLedger(ctx context.Context, runtime, since string) (string, error) {
	parent := os.Getppid()
	sleep := func(d time.Duration) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
		}
		if os.Getppid() != parent {
			return errWaitOrphaned
		}
		return nil
	}
	now := ledgerMark(runtime)
	for now == since {
		if err := sleep(followPoll); err != nil {
			return "", err
		}
		now = ledgerMark(runtime)
	}
	deadline := time.Now().Add(boardWaitMax)
	for time.Now().Before(deadline) {
		if err := sleep(followSettle); err != nil {
			return "", err
		}
		next := ledgerMark(runtime)
		if next == now {
			break
		}
		now = next
	}
	return now, nil
}
