package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

const waitForms = "attachment:<name>, status:<state>, request:<request-id> or event"

type waitTarget struct {
	kind, value string
}

func parseWaitFor(spec string) (waitTarget, error) {
	spec = strings.TrimSpace(spec)
	if spec == "event" {
		return waitTarget{kind: "event"}, nil
	}
	kind, value, ok := strings.Cut(spec, ":")
	value = strings.TrimSpace(value)
	if ok && value != "" && (kind == "attachment" || kind == "status" || kind == "request") {
		return waitTarget{kind: kind, value: value}, nil
	}
	if spec == "" {
		return waitTarget{}, fmt.Errorf("--for is required: %s", waitForms)
	}
	return waitTarget{}, fmt.Errorf("--for %q: want %s", spec, waitForms)
}

func (w waitTarget) match(e ledger.Event) bool {
	switch w.kind {
	case "event":
		return true
	case "attachment":
		var a item.Attachment
		return e.Kind == item.KindAttachmentAdd && e.Decode(&a) == nil && a.Name == w.value
	case "status":
		var m item.Move
		return e.Kind == item.KindTransitioned && e.Decode(&m) == nil && m.To == w.value
	case "request":
		p, ok := requestOutcome(e)
		return ok && p.Request == w.value
	}
	return false
}

type requestEvent struct {
	Request string `json:"request"`
	Option  string `json:"option"`
}

func requestOutcome(e ledger.Event) (requestEvent, bool) {
	var p requestEvent
	switch e.Kind {
	case item.KindRequestAnswered, item.KindRequestWithdrawn, item.KindRequestNoted:
		return p, e.Decode(&p) == nil && p.Request != ""
	}
	return p, false
}

func requestOpenedOn(events []ledger.Event, id string) bool {
	for _, e := range events {
		var p requestEvent
		if e.Kind == item.KindRequestOpened && e.Decode(&p) == nil && p.Request == id {
			return true
		}
	}
	return false
}

func (w waitTarget) detail(e ledger.Event) string {
	switch {
	case w.kind == "attachment":
		return "attachment=" + w.value
	case w.kind == "request":
		p, _ := requestOutcome(e)
		switch e.Kind {
		case item.KindRequestAnswered:
			if p.Option != "" {
				return "request=" + p.Request + " answered=" + p.Option
			}
			return "request=" + p.Request + " answered"
		case item.KindRequestWithdrawn:
			return "request=" + p.Request + " withdrawn"
		}
		return "request=" + p.Request + " noted"
	case w.kind == "status" || e.Kind == item.KindTransitioned:
		var m item.Move
		if e.Decode(&m) == nil && m.To != "" {
			return "status=" + m.To
		}
	case e.Kind == item.KindAttachmentAdd:
		var a item.Attachment
		if e.Decode(&a) == nil && a.Name != "" {
			return "attachment=" + a.Name
		}
	}
	return ""
}

type waitCursor struct {
	ID string
	At time.Time
}

func (c waitCursor) after(events []ledger.Event) []ledger.Event {
	if c.ID != "" {
		for i, e := range events {
			if e.ID == c.ID {
				return events[i+1:]
			}
		}
	}
	for i, e := range events {
		if e.At.After(c.At) {
			return events[i:]
		}
	}
	return nil
}

func resolveSince(events []ledger.Event, since string) (waitCursor, error) {
	if since == "" {
		head := events[len(events)-1]
		return waitCursor{ID: head.ID, At: head.At}, nil
	}
	if t, err := time.Parse(time.RFC3339, since); err == nil {
		return waitCursor{At: t}, nil
	}
	for _, e := range events {
		if e.ID == since {
			return waitCursor{ID: e.ID, At: e.At}, nil
		}
	}
	return waitCursor{}, fmt.Errorf("--since %q is neither an RFC3339 time nor an event on this item's chain", since)
}

func waitPoll() time.Duration { return followPoll }

func waitForEvent(ctx context.Context, s *ledger.Store, id string, match func(ledger.Event) bool, cur waitCursor, poll time.Duration) (ledger.Event, error) {
	scan := func() (ledger.Event, bool, error) {
		events, err := s.Read(id)
		if err != nil {
			return ledger.Event{}, false, err
		}
		for _, e := range cur.after(events) {
			if match(e) {
				return e, true, nil
			}
		}
		return ledger.Event{}, false, nil
	}
	mark := func() ledger.Mark {
		m, err := s.Marks()
		if err != nil {
			return ledger.Mark{}
		}
		return m[id]
	}
	last := mark()
	if e, ok, err := scan(); err != nil || ok {
		return e, err
	}
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ledger.Event{}, ctx.Err()
		case <-tick.C:
		}
		now := mark()
		if now == last {
			continue
		}
		last = now
		if e, ok, err := scan(); err != nil || ok {
			return e, err
		}
	}
}

func waitCmd(kind string) *cobra.Command {
	var forSpec, since string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "wait <id>",
		Short: fmt.Sprintf("Block until a %s's ledger shows an awaited attachment, state or event", kind),
		Long: fmt.Sprintf(`Block until the %[1]s's chain in this machine's runtime ledger holds an event
after --since that --for names, print it and exit 0:

  --for attachment:<name>     an attachment of that name is added
  --for status:<state>        the %[1]s moves to that state
  --for request:<request-id>  that request is answered, withdrawn or noted
  --for event                 any event lands

--since is an event id on the chain or an RFC3339 time; by default it is the
chain head when the wait begins, so only what lands from then on counts. For
--for request:<request-id>, the request's opened_event (satelle request list
--json) is the --since anchor that counts every outcome since it opened. The
line names the request and its outcome: request=<id> answered=<option>,
request=<id> withdrawn or request=<id> noted.

satelle %[1]s wait reads only the local runtime ledger: it polls the item's
mark at the ledger-follow cadence (about 500ms), with no folder watch and no
faster poll. Events from another machine arrive through the sync pass
(satelle-follow, or satelle-sync.timer about every 30 seconds).

Exit codes: 0 on a match (the event printed), 3 when --timeout passes with
nothing matching, 1 on an error or an interrupt. With no --timeout it waits
until interrupted.

A session parked on a person runs it as a background command its harness holds
(a Claude Code background command, for example), so the session resumes when
it returns. satelle sends no message to any agent or session: the answer is on
the ledger, and the wait only reads it.`, kind),
		Example: fmt.Sprintf("  satelle %[1]s wait <id> --for attachment:decision-answer --session <session>\n  satelle %[1]s wait <id> --for status:done --timeout 30m --session <session>\n  satelle %[1]s wait <id> --for request:<request-id> --session <session>", kind),
		Args:    cobra.ExactArgs(1),
	}
	asJSON := jsonFlag(cmd)
	cmd.Flags().StringVar(&forSpec, "for", "", "what to wait for: "+waitForms)
	cmd.Flags().StringVar(&since, "since", "", "count events after this event id or RFC3339 time (default the chain head when the wait begins)")
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "exit 3 when nothing matching lands within this duration (default wait until interrupted)")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		id := args[0]
		target, err := parseWaitFor(forSpec)
		if err != nil {
			return &exitError{code: ExitError, msg: kind + " wait: " + err.Error()}
		}
		r, err := findRepo("")
		if err != nil {
			return refuseAtTarget(err)
		}
		s, err := ledger.OpenExisting(r.Runtime)
		if err != nil {
			return fmt.Errorf("%s wait: %w", kind, err)
		}
		events, err := s.Read(id)
		if err != nil {
			return err
		}
		if len(events) == 0 {
			return fmt.Errorf("item %s is not in the local runtime ledger", id)
		}
		it, err := item.Fold(events)
		if err != nil {
			return err
		}
		if it.Kind != kind {
			return fmt.Errorf("%s is a %s, not a %s", id, it.Kind, kind)
		}
		cur, err := resolveSince(events, since)
		if err != nil {
			return &exitError{code: ExitError, msg: kind + " wait: " + err.Error()}
		}
		if target.kind == "request" && !requestOpenedOn(events, target.value) {
			return &exitError{code: ExitError, msg: fmt.Sprintf("%s wait: request %s is not on %s's chain", kind, target.value, id)}
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		e, err := waitForEvent(ctx, s, id, target.match, cur, waitPoll())
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return &exitError{code: ExitTimeout, msg: fmt.Sprintf("%s wait: nothing matching --for %s landed on %s within %s (timeout)", kind, forSpec, id, timeout)}
		case errors.Is(err, context.Canceled):
			return &exitError{code: ExitError, msg: kind + " wait: interrupted"}
		case err != nil:
			return err
		}
		if *asJSON {
			return writeJSON(cmd.OutOrStdout(), e)
		}
		line := fmt.Sprintf("%s %s %s", e.ID, e.Item, e.Kind)
		if d := target.detail(e); d != "" {
			line += " " + d
		}
		fmt.Fprintln(cmd.OutOrStdout(), line)
		return nil
	}
	return cmd
}
