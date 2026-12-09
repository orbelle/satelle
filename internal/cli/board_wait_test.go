package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/ledger"
)

func waitRuntime(t *testing.T) (*ledger.Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := ledger.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("sto_00000001", "item.created", "tester", map[string]any{"title": "one"}); err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func TestWaitLedgerReturnsOnAWrite(t *testing.T) {
	_, dir := waitRuntime(t)
	since := ledgerMark(dir)
	if since == "" {
		t.Fatal("no mark for a runtime with a ledger")
	}
	idle, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if got, err := waitLedger(idle, dir, since); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waitLedger with no write returned %q, %v; want the context's deadline", got, err)
	}
	type result struct {
		mark string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		m, err := waitLedger(context.Background(), dir, since)
		done <- result{m, err}
	}()
	time.Sleep(100 * time.Millisecond)
	start := time.Now()
	if err := appendRaw(filepath.Join(dir, "ledger", "sto_00000001.jsonl")); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.err != nil || r.mark == "" || r.mark == since {
			t.Fatalf("waitLedger after a write = %q, %v; want a new mark", r.mark, r.err)
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("waitLedger took %s after the write; want under 2s", took)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waitLedger did not return within 2s of a write")
	}
}

func burstPrints(t *testing.T) (prints int, span time.Duration) {
	t.Helper()
	_, dir := waitRuntime(t)
	since := ledgerMark(dir)
	item := filepath.Join(dir, "ledger", "sto_00000001.jsonl")
	type burst struct {
		span time.Duration
		err  error
	}
	wrote := make(chan burst, 1)
	go func() {
		var first time.Time
		for i := range 10 {
			if err := appendRaw(item); err != nil {
				wrote <- burst{err: err}
				return
			}
			if i == 0 {
				first = time.Now()
			}
			if i < 9 {
				time.Sleep(50 * time.Millisecond)
			}
		}
		wrote <- burst{span: time.Since(first)}
	}()
	writing := true
	for prints <= 10 {
		if writing {
			select {
			case b := <-wrote:
				if b.err != nil {
					t.Fatal(b.err)
				}
				writing, span = false, b.span
			default:
			}
		}
		after := !writing
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		next, err := waitLedger(ctx, dir, since)
		cancel()
		switch {
		case errors.Is(err, context.DeadlineExceeded) && after:
			if since != ledgerMark(dir) {
				t.Error("the last printed mark is not the ledger's mark after the burst")
			}
			return prints, span
		case errors.Is(err, context.DeadlineExceeded):
		case err != nil:
			t.Fatal(err)
		default:
			prints++
			since = next
		}
	}
	t.Fatalf("ten writes printed more than ten times")
	return prints, span
}

func appendRaw(path string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	if _, err := f.WriteString("{}\n"); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func TestWaitLedgerCoalescesABurst(t *testing.T) {
	const tries = 5
	for range tries {
		prints, span := burstPrints(t)
		if span >= time.Second {
			t.Logf("the ten writes took %s, not within one second; writing them again", span)
			continue
		}
		if prints < 1 || prints > 2 {
			t.Fatalf("ten writes within %s printed %d times; want once or twice", span, prints)
		}
		return
	}
	t.Fatalf("could not append ten events within one second in %d tries", tries)
}
