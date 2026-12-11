package hosted

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bobmcallan/satelle/internal/wire/chainpb"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

type sleeps struct {
	mu sync.Mutex
	d  []time.Duration
}

func (s *sleeps) got() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.d...)
}

func recordSleeps(t *testing.T, zeroJitter bool) *sleeps {
	t.Helper()
	rec := &sleeps{}
	sl, jt := refusalSleep, refusalJitter
	refusalSleep = func(_ context.Context, d time.Duration) error {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		rec.d = append(rec.d, d)
		return nil
	}
	if zeroJitter {
		refusalJitter = func(time.Duration) time.Duration { return 0 }
	}
	t.Cleanup(func() { refusalSleep, refusalJitter = sl, jt })
	return rec
}

func refusalClient(t *testing.T) (*fakeserver.Server, *Client) {
	t.Helper()
	isolateHome(t)
	t.Setenv(SessionTokenEnv, "")
	srv := fakeserver.Start(t, "access-1")
	return srv, dialT(t, srv.URL, (&memStore{}).with(Credential{ServerURL: srv.URL, AccessToken: "access-1"}))
}

func getMe(c *Client) error {
	_, err := c.Account.GetMe(context.Background(), &satellepb.GetMeRequest{})
	return err
}

func TestRefusedCallWaitsRetryAfterPlusJitter(t *testing.T) {
	rec := recordSleeps(t, false)
	srv, c := refusalClient(t)
	srv.RefuseBusy("GetMe", 1, 5*time.Second, true)
	if err := getMe(c); err != nil {
		t.Fatalf("GetMe after one refusal = %v", err)
	}
	if n := len(srv.Calls()); n != 2 {
		t.Errorf("server saw %d call(s), want 2", n)
	}
	got := rec.got()
	if len(got) != 1 || got[0] < 5*time.Second || got[0] >= 7500*time.Millisecond {
		t.Errorf("sleeps %v, want one in [5s, 7.5s)", got)
	}
}

func TestRefusedCallReadsRetryAfterTrailer(t *testing.T) {
	rec := recordSleeps(t, false)
	srv, c := refusalClient(t)
	srv.RefuseBusy("GetMe", 1, 5*time.Second, false)
	if err := getMe(c); err != nil {
		t.Fatalf("GetMe after one refusal = %v", err)
	}
	got := rec.got()
	if len(got) != 1 || got[0] < 5*time.Second || got[0] >= 7500*time.Millisecond {
		t.Errorf("sleeps %v, want one in [5s, 7.5s) from the retry-after trailer", got)
	}
}

func TestRefusedCallRealClockSpacing(t *testing.T) {
	jt := refusalJitter
	refusalJitter = func(time.Duration) time.Duration { return 0 }
	t.Cleanup(func() { refusalJitter = jt })
	srv, c := refusalClient(t)
	srv.RefuseBusy("GetMe", 1, 200*time.Millisecond, true)
	start := time.Now()
	if err := getMe(c); err != nil {
		t.Fatalf("GetMe after one refusal = %v", err)
	}
	if n := len(srv.Calls()); n != 2 {
		t.Fatalf("server saw %d call(s), want 2", n)
	}
	if took := time.Since(start); took < 200*time.Millisecond || took > 2*time.Second {
		t.Errorf("the retried call took %s, want at least the 200ms Retry-After and well under 2s", took)
	}
}

func TestJitterBoundedAndRandom(t *testing.T) {
	seen := map[time.Duration]bool{}
	for range 200 {
		j := Jitter(5 * time.Second)
		if j < 0 || j >= 2500*time.Millisecond {
			t.Fatalf("jitter %s outside [0, 2.5s)", j)
		}
		seen[j] = true
	}
	if len(seen) < 2 {
		t.Errorf("200 jitter samples were all %v", seen)
	}
	if Jitter(1) != 0 || Jitter(0) != 0 {
		t.Error("jitter of a duration under 2ns is not 0")
	}
}

func TestRefusalWithoutRetryAfterNotRetried(t *testing.T) {
	rec := recordSleeps(t, true)
	srv, c := refusalClient(t)
	srv.FailMethods("GetMe")
	err := getMe(c)
	if status.Code(err) != codes.Unavailable || !strings.Contains(status.Convert(err).Message(), "failing") {
		t.Errorf("GetMe = %v, want the server's Unavailable as it came", err)
	}
	var re *RefusedError
	if errors.As(err, &re) {
		t.Errorf("a refusal without Retry-After became %v", re)
	}
	if n := len(srv.Calls()); n != 1 || len(rec.got()) != 0 {
		t.Errorf("%d call(s) and sleeps %v, want 1 call and no sleep", n, rec.got())
	}
}

func TestRefusalPastDeadlineReturnsAtOnce(t *testing.T) {
	srv, c := refusalClient(t)
	srv.RefuseBusy("GetMe", -1, 5*time.Second, true)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	_, err := c.Account.GetMe(ctx, &satellepb.GetMeRequest{})
	if took := time.Since(start); took >= time.Second {
		t.Errorf("the refused call took %s, want it back before its 1s deadline", took)
	}
	var re *RefusedError
	if !errors.As(err, &re) || re.Attempts != 1 || re.RetryAfter != 5*time.Second {
		t.Fatalf("GetMe = %v, want a RefusedError after 1 attempt with Retry-After 5s", err)
	}
	if status.Code(err) != codes.ResourceExhausted {
		t.Errorf("status.Code = %s, want ResourceExhausted", status.Code(err))
	}
	if ra, ok := RetryAfter(err); !ok || ra != 5*time.Second {
		t.Errorf("RetryAfter = %s, %v, want 5s", ra, ok)
	}
}

func headsRefusal(t *testing.T, times int, after time.Duration) (*fakeserver.Server, []time.Duration, error) {
	t.Helper()
	rec := recordSleeps(t, true)
	srv, c := refusalClient(t)
	srv.RefuseBusy("Heads", times, after, true)
	_, err := c.Chain.Heads(context.Background(), &chainpb.HeadsRequest{Project: "p", PageSize: 1})
	return srv, rec.got(), err
}

func TestRepeatedRefusalsGrowAndGiveUp(t *testing.T) {
	srv, got, err := headsRefusal(t, -1, 5*time.Second)
	if want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("sleeps %v, want %v", got, want)
	}
	if n := len(srv.Calls()); n != RefusalTries {
		t.Errorf("server saw %d call(s), want %d", n, RefusalTries)
	}
	var re *RefusedError
	if !errors.As(err, &re) || re.Attempts != RefusalTries {
		t.Fatalf("Heads = %v, want a RefusedError after %d attempts", err, RefusalTries)
	}
	for _, want := range []string{chainpb.Chain_Heads_FullMethodName, "4 times", "database busy", "giving up"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
	if status.Code(err) != codes.ResourceExhausted {
		t.Errorf("status.Code = %s, want ResourceExhausted", status.Code(err))
	}
}

func TestRefusalWaitCapped(t *testing.T) {
	_, got, err := headsRefusal(t, -1, 40*time.Second)
	if want := []time.Duration{40 * time.Second, RefusalWaitMax, RefusalWaitMax}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("sleeps %v, want %v", got, want)
	}
	if status.Code(err) != codes.ResourceExhausted {
		t.Errorf("Heads = %v, want ResourceExhausted", err)
	}
}

func TestRefusalsThenSuccess(t *testing.T) {
	srv, got, err := headsRefusal(t, 2, 5*time.Second)
	if status.Code(err) == codes.ResourceExhausted {
		t.Fatalf("Heads = %v, want the third try answered", err)
	}
	if n := len(srv.Calls()); n != 3 {
		t.Errorf("server saw %d call(s), want 3", n)
	}
	if want := []time.Duration{5 * time.Second, 10 * time.Second}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("sleeps %v, want %v", got, want)
	}
}

func TestDescribeNamesRefusal(t *testing.T) {
	_, _, err := headsRefusal(t, -1, 5*time.Second)
	got := Describe("heads", err).Error()
	for _, want := range []string{"heads: ", chainpb.Chain_Heads_FullMethodName, "giving up"} {
		if !strings.Contains(got, want) {
			t.Errorf("Describe = %q, does not contain %q", got, want)
		}
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 11, 2, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		in   string
		want time.Duration
		ok   bool
	}{
		{"5", 5 * time.Second, true},
		{" 0 ", 0, true},
		{"-3", 0, false},
		{"soon", 0, false},
		{now.Add(30 * time.Second).Format(http.TimeFormat), 30 * time.Second, true},
		{now.Add(-time.Minute).Format(http.TimeFormat), 0, true},
	} {
		if got, ok := parseRetryAfter(c.in, now); got != c.want || ok != c.ok {
			t.Errorf("parseRetryAfter(%q) = %s, %v, want %s, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}
