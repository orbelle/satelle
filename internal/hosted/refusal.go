package hosted

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const RefusalTries = 4

const RefusalWaitMax = 60 * time.Second

const retryAfterKey = "retry-after"

func Jitter(d time.Duration) time.Duration {
	if d < 2 {
		return 0
	}
	return time.Duration(rand.Int64N(int64(d / 2)))
}

var (
	refusalJitter = Jitter
	refusalSleep  = func(ctx context.Context, d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	}
)

type RefusedError struct {
	Method     string
	Attempts   int
	RetryAfter time.Duration
	Status     *status.Status
}

func (e *RefusedError) Error() string {
	times := "times"
	if e.Attempts == 1 {
		times = "time"
	}
	return fmt.Sprintf("satelle.dev refused %s %d %s (%s; Retry-After %s); giving up", e.Method, e.Attempts, times, e.Status.Message(), e.RetryAfter)
}

func (e *RefusedError) GRPCStatus() *status.Status { return e.Status }

func (e *RefusedError) Unwrap() error { return e.Status.Err() }

func RetryAfter(err error) (time.Duration, bool) {
	var re *RefusedError
	if errors.As(err, &re) {
		return re.RetryAfter, true
	}
	st, ok := status.FromError(err)
	if !ok || st == nil {
		return 0, false
	}
	return retryInfoOf(st)
}

func retryInfoOf(st *status.Status) (time.Duration, bool) {
	for _, d := range st.Details() {
		if ri, ok := d.(*errdetails.RetryInfo); ok && ri.GetRetryDelay() != nil {
			if v := ri.GetRetryDelay().AsDuration(); v >= 0 {
				return v, true
			}
		}
	}
	return 0, false
}

func retryAfterOf(st *status.Status, mds ...metadata.MD) (time.Duration, bool) {
	if d, ok := retryInfoOf(st); ok {
		return d, true
	}
	for _, md := range mds {
		for _, v := range md.Get(retryAfterKey) {
			if d, ok := parseRetryAfter(v, time.Now()); ok {
				return d, true
			}
		}
	}
	return 0, false
}

func parseRetryAfter(v string, now time.Time) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if n < 0 {
			return 0, false
		}
		return time.Duration(n) * time.Second, true
	}
	t, err := http.ParseTime(v)
	if err != nil {
		return 0, false
	}
	return max(t.Sub(now), 0), true
}

func refusable(code codes.Code) bool {
	return code == codes.ResourceExhausted || code == codes.Unavailable
}

func refusalWait(ra time.Duration, k int) time.Duration {
	return max(ra, min(ra<<(k-1), RefusalWaitMax))
}

func retryRefused(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	var ra time.Duration
	for attempt := 1; ; attempt++ {
		var hdr, trl metadata.MD
		err := invoker(ctx, method, req, reply, cc, append(opts, grpc.Header(&hdr), grpc.Trailer(&trl))...)
		st, ok := status.FromError(err)
		if err == nil || !ok || !refusable(st.Code()) {
			return err
		}
		next, has := retryAfterOf(st, trl, hdr)
		if !has && attempt == 1 {
			return err
		}
		if has {
			ra = next
		}
		refused := &RefusedError{Method: method, Attempts: attempt, RetryAfter: ra, Status: st}
		if !has || attempt >= RefusalTries {
			return refused
		}
		w := refusalWait(ra, attempt)
		sleep := w + refusalJitter(w)
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < sleep {
			return refused
		}
		if err := refusalSleep(ctx, sleep); err != nil {
			return errors.Join(refused, err)
		}
	}
}
